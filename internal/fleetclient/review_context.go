package fleetclient

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// AsideRoute pins the two enrolled stores selected for one sealed question.
type AsideRoute struct {
	Home, Destination           api.HostIdentity
	HomeRoute, DestinationRoute string
}

type asideReview func(context.Context, string, string, string, any, any) error

func (client *Client) asideRoutes(route AsideRoute, place api.ChildAdmission) (asideReview, error) {
	if route.Home.Host == route.Destination.Host && (route.Home != route.Destination || route.HomeRoute != route.DestinationRoute) ||
		route.Home.Host != place.Parent.Address.Host || route.Home.Enrollment != place.Parent.Address.Enrollment ||
		route.Home.StoreIncarnation != place.ParentIncarnation || route.Destination.Host != place.DestinationHost ||
		route.Destination.Enrollment != place.DestinationEnrollment || route.Destination.StoreIncarnation != place.Launch.Incarnation {
		return nil, Failed("ReviewStale", "not_sent").Error
	}
	home, failure := client.enrolledRoute(route.Home, route.HomeRoute)
	if failure != nil {
		return nil, failure
	}
	dest, failure := client.enrolledRoute(route.Destination, route.DestinationRoute)
	if failure != nil {
		return nil, failure
	}
	return func(ctx context.Context, machine, method, path string, in, out any) error {
		switch machine {
		case route.Home.Host:
			return client.reviewAt(ctx, home, method, path, in, out)
		case route.Destination.Host:
			return client.reviewAt(ctx, dest, method, path, in, out)
		default:
			return Failed("ReviewStale", "not_sent").Error
		}
	}, nil
}

func (client *Client) PrepareAsideContext(ctx context.Context, route AsideRoute, req api.ReviewContextPrepare, action string) (api.ReviewContextManifest, error) {
	var manifest api.ReviewContextManifest
	if !api.ValidUUID(action) || req.Source.Machine != route.Home.Host || req.Destination.Machine != route.Destination.Host {
		return manifest, Failed("InvalidRequest", "not_sent").Error
	}
	review, err := client.asideRoutes(route, req.Destination.Placement)
	if err != nil {
		return manifest, err
	}
	if err := checkAsideStores(ctx, review, route); err != nil {
		return manifest, err
	}
	req.SessionProtocol = api.ManagedSessionProtocol
	err = review(ctx, req.Source.Machine, http.MethodPut, "/v1/review-context/"+action, req, &manifest)
	if err == nil && (manifest.ActionID != action || manifest.Source != req.Source ||
		manifest.Destination != req.Destination || !reflect.DeepEqual(manifest.Range, req.Range) || !slices.Equal(manifest.Files, req.Files) ||
		manifest.Length <= 0 || !api.ValidSHA256(manifest.SHA256)) {
		err = Failed("protocol_error", "not_sent").Error
	}
	return manifest, err
}

func (client *Client) ReadAsideContext(ctx context.Context, route AsideRoute, manifest api.ReviewContextManifest, offset int) (api.ReviewContextPage, error) {
	review, err := client.asideRoutes(route, manifest.Destination.Placement)
	if err != nil {
		return api.ReviewContextPage{}, err
	}
	return readAsideContext(ctx, review, manifest, offset)
}

func readAsideContext(ctx context.Context, review asideReview, manifest api.ReviewContextManifest, offset int) (api.ReviewContextPage, error) {
	var page api.ReviewContextPage
	if !api.ValidUUID(manifest.ActionID) || offset < 0 || offset >= manifest.Length || offset%api.ReviewPageSize != 0 {
		return page, Failed("InvalidRequest", "not_sent").Error
	}
	err := review(ctx, manifest.Source.Machine, http.MethodGet,
		"/v1/review-context/"+manifest.ActionID+"?offset="+strconv.Itoa(offset), nil, &page)
	if err != nil {
		return page, err
	}
	data, decodeErr := base64.StdEncoding.Strict().DecodeString(page.Page)
	if decodeErr != nil || !reflect.DeepEqual(page.Manifest, manifest) || page.Offset != offset ||
		len(data) != min(api.ReviewPageSize, manifest.Length-offset) ||
		(page.CitationManifest != nil) != (offset == 0 && manifest.CitationSHA256 != "") {
		return page, Failed("protocol_error", "not_sent").Error
	}
	page.Data = data
	return page, nil
}

func (client *Client) CancelAsideContext(ctx context.Context, route AsideRoute, manifest api.ReviewContextManifest) error {
	if !api.ValidUUID(manifest.ActionID) {
		return Failed("InvalidRequest", "not_sent").Error
	}
	review, err := client.asideRoutes(route, manifest.Destination.Placement)
	if err != nil {
		return err
	}
	body := api.ReviewContextCancel{SessionProtocol: api.ManagedSessionProtocol}
	return review(ctx, manifest.Source.Machine, http.MethodDelete, "/v1/review-context/"+manifest.ActionID, body, nil)
}

func (client *Client) OpenPreparedAside(ctx context.Context, route AsideRoute, manifest api.ReviewContextManifest, aside string, attempt AsideContinuation, openFile func(int) (*ReviewAttachmentFile, error)) (api.ReviewAsideTurn, error) {
	var turn api.ReviewAsideTurn
	switch attempt {
	case AsideInitial, AsideBeforeHome, AsideBeforeBirth, AsideBeforeInput:
	default:
		return turn, Failed("InvalidRequest", "not_sent").Error
	}
	if !api.ValidUUID(aside) || !api.ValidUUID(manifest.ActionID) || !api.ValidSHA256(manifest.SHA256) {
		return turn, Failed("InvalidRequest", "not_sent").Error
	}
	review, err := client.asideRoutes(route, manifest.Destination.Placement)
	if err != nil {
		return turn, err
	}
	if err := checkAsideStores(ctx, review, route); err != nil {
		return turn, err
	}
	parent := manifest.Destination.Supervisor
	path := asideTurnPath(parent.Handle(), aside, manifest.ActionID)
	intent := &asideIntent{route: route, manifest: manifest, perform: attempt}
	if attempt == AsideBeforeBirth || attempt == AsideBeforeInput {
		return client.reconcileAside(ctx, review, parent.Machine, parent.Handle(), aside, manifest.ActionID, intent)
	}
	if attempt == AsideBeforeHome {
		err := review(ctx, parent.Machine, http.MethodGet, path, nil, &turn)
		if err == nil {
			if turn.AsideID != aside || turn.ActionID != manifest.ActionID || !intent.matches(turn) {
				return turn, Failed("ReviewStale", "not_sent").Error
			}
			// The home appeared after its absence was painted. Do not silently
			// turn a missing-home grant into a known-turn continuation.
			intent.perform = AsideObserve
			return client.reconcileAside(ctx, review, parent.Machine, parent.Handle(), aside, manifest.ActionID, intent)
		}
		if !asideFailure(err, "ReviewNotFound") {
			return turn, err
		}
		if len(manifest.Files) != 0 {
			if err := requireAsideAbsent(ctx, review, manifest.Destination.Machine, aside, manifest.ActionID); err != nil {
				return turn, err
			}
		}
	}
	if len(manifest.Files) != 0 {
		if err := stageAsideFiles(ctx, review, manifest, aside, openFile); err != nil {
			return turn, err
		}
	}
	request := api.ReviewAsideTurnRequest{SessionProtocol: api.ManagedSessionProtocol, Context: &manifest, Mode: "direct"}
	if manifest.CitationSHA256 != "" {
		first, err := readAsideContext(ctx, review, manifest, 0)
		if err != nil {
			return turn, err
		}
		request.CitationManifest = first.CitationManifest
	}
	err = review(ctx, parent.Machine, http.MethodPut, path, request, &turn)
	if err != nil {
		return turn, err
	}
	return client.reconcileAside(ctx, review, parent.Machine, parent.Handle(), aside, manifest.ActionID, intent)
}

// AsideStageMissing is evidence from an exact birth PUT that the file transfer
// is gone and the birth was not sent. Observing a receipt cannot create it.
type AsideStageMissing struct {
	route       AsideRoute
	manifest    api.ReviewContextManifest
	aside       string
	birthDigest string
}

func (*AsideStageMissing) Error() string { return "original destination stage missing" }

func (offer *AsideStageMissing) Matches(route AsideRoute, manifest api.ReviewContextManifest, aside string) bool {
	return offer != nil && offer.birthDigest != "" && offer.route == route && offer.aside == aside && reflect.DeepEqual(offer.manifest, manifest)
}

// RestagePreparedAside replaces only the original absent destination spool.
// A retained home turn is never written again.
func (client *Client) RestagePreparedAside(ctx context.Context, offer *AsideStageMissing, openFile func(int) (*ReviewAttachmentFile, error)) (api.ReviewAsideTurn, error) {
	var turn api.ReviewAsideTurn
	if offer == nil || offer.birthDigest == "" {
		return turn, Failed("InvalidRequest", "not_sent").Error
	}
	route, manifest, aside := offer.route, offer.manifest, offer.aside
	review, err := client.asideRoutes(route, manifest.Destination.Placement)
	if err != nil {
		return turn, err
	}
	if err := checkAsideStores(ctx, review, route); err != nil {
		return turn, err
	}
	parent := manifest.Destination.Supervisor
	path := asideTurnPath(parent.Handle(), aside, manifest.ActionID)
	if err := review(ctx, parent.Machine, http.MethodGet, path, nil, &turn); err != nil {
		return turn, err
	}
	intent := &asideIntent{route: route, manifest: manifest, birthDigest: offer.birthDigest, perform: AsideBeforeBirth}
	if turn.AsideID != aside || turn.ActionID != manifest.ActionID || !intent.unadmittedFileBirth(turn, offer.birthDigest) {
		return turn, Failed("ReviewStale", "not_sent").Error
	}
	if err := requireAsideAbsent(ctx, review, manifest.Destination.Machine, aside, manifest.ActionID); err != nil {
		return turn, err
	}
	if err := stageAsideFiles(ctx, review, manifest, aside, openFile); err != nil {
		return turn, err
	}
	return client.reconcileAside(ctx, review, parent.Machine, parent.Handle(), aside, manifest.ActionID, intent)
}

func (intent *asideIntent) unadmittedFileBirth(turn api.ReviewAsideTurn, digest string) bool {
	return api.ValidSHA256(digest) && turn.LaunchDigest == digest && intent.matches(turn) && reflect.DeepEqual(turn.Launch.Context, &intent.manifest) &&
		turn.Child == nil && turn.LaunchReceipt == nil && turn.Input == nil && turn.Receipt == nil && turn.Result == nil
}

func stageAsideFiles(ctx context.Context, review asideReview, manifest api.ReviewContextManifest, aside string, openFile func(int) (*ReviewAttachmentFile, error)) error {
	if openFile == nil {
		return Failed("ReviewStale", "not_sent").Error
	}
	files := make([]*ReviewAttachmentFile, len(manifest.Files))
	for index, expected := range manifest.Files {
		file, err := openFile(index)
		if err != nil {
			return err
		}
		if file == nil {
			return Failed("attachment_changed", "not_sent").Error
		}
		defer file.Close()
		if !file.MatchDraft(expected, true) {
			return Failed("attachment_changed", "not_sent").Error
		}
		files[index] = file
	}
	if err := stageAsideContext(ctx, review, manifest, aside); err != nil {
		return err
	}
	for index, file := range files {
		if err := stageAsideFile(ctx, review, manifest, aside, index, file); err != nil {
			return err
		}
	}
	return nil
}

// The returned offset describes bytes already durable at the destination. Exact
// page retries let a reconnect resume without regenerating the preparation.
func stageAsideContext(ctx context.Context, review asideReview, m api.ReviewContextManifest, aside string) error {
	path := "/v1/review-asides/" + aside + "/input/" + m.ActionID
	for offset := 0; offset < m.Length; {
		page, err := readAsideContext(ctx, review, m, offset)
		if err != nil {
			return err
		}
		var receipt api.ReviewContextProgress
		body := api.ReviewContextStage{SessionProtocol: api.ManagedSessionProtocol, Manifest: m, Page: page.Page}
		err = review(ctx, m.Destination.Machine, http.MethodPut, path+"?offset="+strconv.Itoa(offset), body, &receipt)
		if err != nil {
			return err
		}
		if receipt.NextOffset < offset+len(page.Data) || receipt.NextOffset > m.Length ||
			receipt.Sealed != (receipt.NextOffset == m.Length) || !receipt.Sealed && receipt.NextOffset%api.ReviewPageSize != 0 {
			return Failed("protocol_error", "not_sent").Error
		}
		offset = receipt.NextOffset
	}
	return nil
}

func stageAsideFile(ctx context.Context, review asideReview, manifest api.ReviewContextManifest, aside string, index int, file *ReviewAttachmentFile) error {
	path := "/v1/review-asides/" + aside + "/input/" + manifest.ActionID
	data := make([]byte, api.ReviewPageSize)
	for offset, total := 0, file.Descriptor.Length; offset < total; {
		part := data[:min(len(data), total-offset)]
		n, err := file.file.ReadAt(part, int64(offset))
		if n != len(part) || err != nil && err != io.EOF {
			return Failed("attachment_changed", "not_sent").Error
		}
		var progress api.ReviewContextProgress
		body := api.ReviewContextStage{SessionProtocol: api.ManagedSessionProtocol, Manifest: manifest, FileIndex: &index, Page: base64.StdEncoding.EncodeToString(part)}
		if err := review(ctx, manifest.Destination.Machine, http.MethodPut, path+"?offset="+strconv.Itoa(offset), body, &progress); err != nil {
			return err
		}
		if progress.NextOffset < offset+n || progress.NextOffset > total || progress.Sealed != (progress.NextOffset == total) ||
			!progress.Sealed && progress.NextOffset%api.ReviewPageSize != 0 {
			return Failed("protocol_error", "not_sent").Error
		}
		offset = progress.NextOffset
	}
	return nil
}

// Verify durable store identity before treating an absent receipt as absence
// at the selected store. A replacement gateway can use the same URL.
func checkAsideStores(ctx context.Context, review asideReview, route AsideRoute) error {
	for i, authority := range []api.HostIdentity{route.Home, route.Destination} {
		if i == 1 && authority == route.Home {
			continue
		}
		var host api.HostAdvertisement
		if err := review(ctx, authority.Host, http.MethodGet, "/v2/capabilities", nil, &host); err != nil {
			return err
		}
		if host.HostIdentity != authority || host.CurrentProtocol != api.CurrentProtocol {
			return Failed("ReviewStale", "not_sent").Error
		}
		var support api.PassageSupport
		if err := review(ctx, authority.Host, http.MethodGet, "/v1/passage-protocol", nil, &support); err != nil {
			return err
		}
		if support.Gateway != api.PassageProtocol {
			return Failed("PassageProtocolMismatch", "not_sent").Error
		}
		if authority.Host == route.Destination.Host && support.Worker != api.PassageProtocol {
			return Failed("PassageWorkerMismatch", "not_sent").Error
		}
	}
	return nil
}

func (client *Client) ObservePreparedAside(ctx context.Context, route AsideRoute, manifest api.ReviewContextManifest, aside string) (api.ReviewAsideTurn, AsideContinuation, error) {
	review, err := client.asideRoutes(route, manifest.Destination.Placement)
	if err != nil {
		return api.ReviewAsideTurn{}, AsideObserve, err
	}
	if err = checkAsideStores(ctx, review, route); err != nil {
		return api.ReviewAsideTurn{}, AsideObserve, err
	}
	intent := &asideIntent{manifest: manifest}
	turn, err := client.reconcileAside(ctx, review, manifest.Source.Machine, manifest.Source.Handle(), aside, manifest.ActionID, intent)
	return turn, intent.next, err
}

// AsideModels returns no choices when the selected account has no live catalogue.
// The editor can still use the profile default or an explicit model id.
func (client *Client) AsideModels(ctx context.Context, authority api.HostIdentity, route, profile, account string) ([]string, error) {
	if profile == "" || len(profile) > 32 || strings.ContainsAny(profile, "/?#%") || !api.ValidSHA256(account) {
		return nil, Failed("InvalidRequest", "not_sent").Error
	}
	target, failure := client.enrolledRoute(authority, route)
	if failure != nil {
		return nil, failure
	}
	var out api.ReviewModels
	path := "/v1/review-models/" + profile + "?account=" + account
	if err := client.reviewAt(ctx, target, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	if out.Profile != profile || out.Account != account || out.Models == nil {
		return nil, Failed("protocol_error", "not_sent").Error
	}
	return out.Models, nil
}
