package fleetclient

import (
	"context"
	"encoding/base64"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (client *Client) PrepareAsideContext(ctx context.Context, req api.ReviewContextPrepare, action string) (api.ReviewContextManifest, error) {
	var manifest api.ReviewContextManifest
	if !api.ValidUUID(action) {
		return manifest, Failed("InvalidRequest", "not_sent").Error
	}
	if err := client.checkContextHosts(ctx, req.Source, req.Destination); err != nil {
		return manifest, err
	}
	req.SessionProtocol = api.ManagedSessionProtocol
	err := client.Review(ctx, req.Source.Machine, http.MethodPut, "/v1/review-context/"+action, req, &manifest)
	if err == nil && (manifest.ActionID != action || manifest.Source != req.Source ||
		manifest.Destination != req.Destination || !reflect.DeepEqual(manifest.Range, req.Range) ||
		manifest.Length <= 0 || !api.ValidSHA256(manifest.SHA256)) {
		err = Failed("protocol_error", "not_sent").Error
	}
	return manifest, err
}

func (client *Client) ReadAsideContext(ctx context.Context, manifest api.ReviewContextManifest, offset int) (api.ReviewContextPage, error) {
	var page api.ReviewContextPage
	if !api.ValidUUID(manifest.ActionID) || offset < 0 || offset >= manifest.Length || offset%api.ReviewPageSize != 0 {
		return page, Failed("InvalidRequest", "not_sent").Error
	}
	err := client.Review(ctx, manifest.Source.Machine, http.MethodGet,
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

func (client *Client) CancelAsideContext(ctx context.Context, manifest api.ReviewContextManifest) error {
	if !api.ValidUUID(manifest.ActionID) {
		return Failed("InvalidRequest", "not_sent").Error
	}
	body := api.ReviewContextCancel{SessionProtocol: api.ManagedSessionProtocol}
	return client.Review(ctx, manifest.Source.Machine, http.MethodDelete, "/v1/review-context/"+manifest.ActionID, body, nil)
}

func (client *Client) OpenPreparedAside(ctx context.Context, manifest api.ReviewContextManifest, aside string) (api.ReviewAsideTurn, error) {
	var turn api.ReviewAsideTurn
	if !api.ValidUUID(aside) || !api.ValidUUID(manifest.ActionID) || !api.ValidSHA256(manifest.SHA256) {
		return turn, Failed("InvalidRequest", "not_sent").Error
	}
	if err := client.checkContextHosts(ctx, manifest.Source, manifest.Destination); err != nil {
		return turn, err
	}
	parent := manifest.Destination.Supervisor
	path := asideTurnPath(parent.Handle(), aside, manifest.ActionID)
	request := api.ReviewAsideTurnRequest{SessionProtocol: api.ManagedSessionProtocol, Context: &manifest, Mode: "direct"}
	if manifest.CitationSHA256 != "" {
		first, err := client.ReadAsideContext(ctx, manifest, 0)
		if err != nil {
			return turn, err
		}
		request.CitationManifest = first.CitationManifest
	}
	err := client.Review(ctx, parent.Machine, http.MethodPut, path, request, &turn)
	if err != nil {
		return turn, err
	}
	return client.ResumeAside(ctx, parent.Machine, parent.Handle(), aside, manifest.ActionID, manifest.SHA256)
}

// The returned offset describes bytes already durable at the destination. Exact
// page retries let a reconnect resume without regenerating the preparation.
func (client *Client) stageAsideContext(ctx context.Context, m api.ReviewContextManifest, aside string) error {
	path := "/v1/review-asides/" + aside + "/input/" + m.ActionID
	for offset := 0; offset < m.Length; {
		page, err := client.ReadAsideContext(ctx, m, offset)
		if err != nil {
			return err
		}
		var receipt api.ReviewContextProgress
		body := api.ReviewContextStage{SessionProtocol: api.ManagedSessionProtocol, Manifest: m, Page: page.Page}
		err = client.Review(ctx, m.Destination.Machine, http.MethodPut, path+"?offset="+strconv.Itoa(offset), body, &receipt)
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

func (client *Client) checkContextHosts(ctx context.Context, source api.SessionRef, setup api.ReviewAsideSetup) error {
	hosts := [...]string{source.Machine, setup.Supervisor.Machine, setup.Machine}
	for i, host := range hosts {
		if !slices.Contains(hosts[:i], host) {
			check := client.CheckPassageProtocol
			if host == setup.Machine {
				check = client.CheckManagedPassageProtocol
			}
			if err := check(ctx, host); err != nil {
				return err
			}
		}
	}
	return nil
}

// AsideModels returns no choices when the selected account has no live catalogue.
// The editor can still use the profile default or an explicit model id.
func (client *Client) AsideModels(ctx context.Context, machine, profile, account string) ([]string, error) {
	if profile == "" || len(profile) > 32 || strings.ContainsAny(profile, "/?#%") || !api.ValidSHA256(account) {
		return nil, Failed("InvalidRequest", "not_sent").Error
	}
	var out api.ReviewModels
	path := "/v1/review-models/" + profile + "?account=" + account
	if err := client.Review(ctx, machine, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	if out.Profile != profile || out.Account != account || out.Models == nil {
		return nil, Failed("protocol_error", "not_sent").Error
	}
	return out.Models, nil
}
