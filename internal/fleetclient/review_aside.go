package fleetclient

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// AsideContinuation names the admission boundary that the exact original
// stores reported missing. It does not authorize staging for a known turn.
type AsideContinuation uint8

const (
	AsideObserve AsideContinuation = iota
	AsideInitial
	AsideBeforeHome
	AsideBeforeBirth
	AsideBeforeInput
)

type asideIntent struct {
	route       AsideRoute
	manifest    api.ReviewContextManifest
	birthDigest string // set only for explicit restage
	perform     AsideContinuation
	next        AsideContinuation
}

func (i *asideIntent) matches(t api.ReviewAsideTurn) bool {
	return i == nil || reflect.DeepEqual(t.Context, &i.manifest) && t.Launch.Setup == i.manifest.Destination
}

func asideTurnPath(handle, id, action string) string {
	return "/v1/reviews/" + url.PathEscape(handle) + "/asides/" + url.PathEscape(id) + "/turns/" + url.PathEscape(action)
}

// ReadAside observes the original launch and input, settles their receipts
// and copies available results. Only an explicit resume can create
// a child or dispatch input that its owner has never seen.
func (client *Client) ReadAside(ctx context.Context, home, handle, id, action string) (api.ReviewAsideTurn, error) {
	return client.reconcileAside(ctx, client.Review, home, handle, id, action, nil)
}

func asideFailure(err error, code string) bool {
	var f *Failure
	return errors.As(err, &f) && f.Code == code
}

func asideClaimMissing(err error) bool {
	f, ok := errors.AsType[*Failure](err)
	return ok && f.fromGateway && f.HTTPStatus == http.StatusNotFound && f.Code == "ReviewNotFound"
}

// Replacing an absent transfer requires no birth or input claim at the
// original destination.
func requireAsideAbsent(ctx context.Context, review asideReview, host, aside, action string) error {
	var child api.ReviewAsideChild
	var input api.ReviewReceipt
	for _, lookup := range []struct {
		path string
		out  any
	}{
		{"/v2/review-asides/" + url.PathEscape(aside), &child},
		{"/v1/review-input/" + url.PathEscape(action), &input},
	} {
		err := review(ctx, host, http.MethodGet, lookup.path, nil, lookup.out)
		if asideClaimMissing(err) {
			continue
		}
		if err != nil {
			return err
		}
		return Failed("ReviewStale", "not_sent").Error
	}
	return nil
}

func (client *Client) reconcileAside(ctx context.Context, review asideReview, home, handle, id, action string, intent *asideIntent) (api.ReviewAsideTurn, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	path := asideTurnPath(handle, id, action)
	var t api.ReviewAsideTurn
	if err := review(ctx, home, http.MethodGet, path, nil, &t); err != nil {
		if intent != nil && intent.perform == AsideObserve && asideFailure(err, "ReviewNotFound") {
			if len(intent.manifest.Files) != 0 {
				if err := requireAsideAbsent(ctx, review, intent.manifest.Destination.Machine, id, action); err != nil {
					return t, err
				}
			}
			intent.next = AsideBeforeHome
			return t, nil
		}
		return t, err
	}
	if t.AsideID != id || t.ActionID != action || !intent.matches(t) ||
		intent != nil && intent.birthDigest != "" && !intent.unadmittedFileBirth(t, intent.birthDigest) {
		return t, Failed("ReviewStale", "not_sent").Error
	}
	submit := intent != nil && intent.perform != AsideObserve
	host := t.Launch.Setup.Machine
	if t.Input == nil {
		if t.Receipt != nil && t.Receipt.State == "refused" {
			return t, nil
		}
		var err error
		t, err = client.bindAside(ctx, review, home, path, t, intent)
		if err != nil || t.Input == nil {
			return t, err
		}
	}
	if intent != nil && (!intent.matches(t) || t.Input != nil && (t.LaunchReceipt == nil || t.LaunchReceipt.Ready == nil ||
		t.Input.Target != *t.LaunchReceipt.Ready || t.Input.Epoch != t.LaunchReceipt.ReadyEpoch || t.Input.SealedInput == nil ||
		t.Input.SealedInput.AsideID != id || t.Input.SealedInput.EffectiveModel != t.LaunchReceipt.EffectiveModel ||
		!reflect.DeepEqual(t.Input.SealedInput.Manifest, intent.manifest))) {
		return t, Failed("ReviewStale", "not_sent").Error
	}
	inputPath := "/v1/review-input/" + url.PathEscape(t.ActionID)
	if t.Receipt == nil || t.Receipt.State == "claimed" || t.Receipt.State == "unknown" ||
		t.Receipt.State == "queued" || t.Receipt.State == "accepted" && t.Receipt.AcceptedItem == "" {
		var r api.ReviewReceipt
		err := review(ctx, host, http.MethodGet, inputPath, nil, &r)
		if asideFailure(err, "ReviewNotFound") {
			if t.Receipt != nil {
				return t, nil
			}
			if !submit {
				if intent != nil {
					intent.next = AsideBeforeInput
				}
				return t, nil
			}
			if len(t.Context.Files) == 0 {
				if err := stageAsideContext(ctx, review, *t.Context, t.AsideID); err != nil {
					return t, err
				}
			}
			err = review(ctx, host, http.MethodPut, inputPath, *t.Input, &r)
		}
		if err != nil {
			return t, err
		}
		if t.Receipt == nil || r != *t.Receipt {
			var updated api.ReviewAsideTurn
			body := api.ReviewAsideReceiptRequest{SessionProtocol: api.ManagedSessionProtocol, ReviewReceipt: r}
			if err := review(ctx, home, http.MethodPut, path+"/receipt", body, &updated); err != nil {
				return t, err
			}
			t = updated
		}
	}
	// Return admission promptly so the reader can show the child terminal.
	if submit || t.Receipt.ActualRoot == "" {
		return t, nil
	}
	for t.Result == nil {
		query := "/result?offset=" + strconv.Itoa(t.NextOffset)
		var page api.ReviewAsidePage
		err := review(ctx, host, http.MethodGet, inputPath+query, nil, &page)
		if asideFailure(err, "JobPending") {
			return t, nil
		}
		if asideFailure(err, "JobAcknowledged") {
			// Another reader may have sealed and acknowledged the same result.
			var current api.ReviewAsideTurn
			if e := review(ctx, home, http.MethodGet, path, nil, &current); e != nil {
				return t, e
			}
			if current.Result != nil {
				t = current
				break
			}
		}
		if err != nil {
			return t, err
		}
		var updated api.ReviewAsideProgress
		body := api.ReviewAsideResultWrite{SessionProtocol: api.ManagedSessionProtocol, ReviewAsidePage: page}
		if err := review(ctx, home, http.MethodPut, path+query, body, &updated); err != nil {
			return t, err
		}
		if updated.Result == nil && updated.NextOffset <= t.NextOffset {
			return t, Failed("protocol_error", "unknown").Error
		}
		t.Revision, t.NextOffset = updated.Revision, updated.NextOffset
		t.Result, t.Acknowledged = updated.Result, updated.Acknowledged
	}
	if !t.Acknowledged {
		// The home verifies by reopening before publishing Result. A reconnect
		// can finish either half of acknowledgement using that durable seal.
		ack := api.ReviewInputResultAck{SessionProtocol: api.ManagedSessionProtocol, ReviewAsideResult: *t.Result}
		if err := review(ctx, host, http.MethodDelete, inputPath+"/result", ack, nil); err != nil {
			return t, nil // the verified home answer is readable while execution is offline
		}
		var updated api.ReviewAsideTurn
		b := api.ReviewAsideBinding{SessionProtocol: api.ManagedSessionProtocol, Launch: *t.LaunchReceipt, Acknowledged: t.Result}
		if err := review(ctx, home, http.MethodPut, path+"/binding", b, &updated); err != nil {
			return t, err
		}
		t = updated
	}
	return t, nil
}

func (client *Client) bindAside(ctx context.Context, review asideReview, home, path string, t api.ReviewAsideTurn, intent *asideIntent) (api.ReviewAsideTurn, error) {
	setup := t.Launch.Setup
	submit := intent != nil && intent.perform != AsideObserve
	dest := "/v2/review-asides/" + url.PathEscape(t.AsideID)
	if r := t.LaunchReceipt; r != nil && (r.State == "refused" || r.State == "ended") && !t.AdmissionPending {
		return t, nil
	}
	var child api.ReviewAsideChild
	err := review(ctx, setup.Machine, http.MethodGet, dest, nil, &child)
	missing := asideFailure(err, "ReviewNotFound")
	if intent != nil && intent.birthDigest != "" && err == nil {
		return t, Failed("ReviewStale", "not_sent").Error
	}
	if missing || err == nil && child.State == "launching" {
		if t.LaunchReceipt != nil {
			return t, nil
		}
		if !submit {
			if intent != nil && missing && t.Receipt == nil {
				intent.next = AsideBeforeBirth
			}
			return t, nil
		}
		// A child already seen ready cannot be replaced by a missing birth.
		if intent.perform == AsideBeforeInput {
			return t, Failed("ReviewStale", "not_sent").Error
		}
		if !setup.Placement.Launch.Valid() || setup.Placement.Launch.ID != t.AsideID {
			return t, Failed("ReviewStale", "not_sent").Error
		}
		hasFiles := len(t.Context.Files) != 0
		if hasFiles {
			if !asideClaimMissing(err) || !intent.unadmittedFileBirth(t, t.LaunchDigest) {
				return t, Failed("ReviewStale", "not_sent").Error
			}
		} else if err := stageAsideContext(ctx, review, *t.Context, t.AsideID); err != nil {
			return t, err
		}
		body := api.ReviewAsideLaunchRequest{SessionProtocol: api.ManagedSessionProtocol, Context: t.Launch.Context, Setup: setup}
		err = review(ctx, setup.Machine, http.MethodPut, "/v2/review-asides/"+setup.Placement.Launch.String(), body, &child)
		if f, ok := errors.AsType[*Failure](err); hasFiles && ok && f.fromGateway && f.HTTPStatus == http.StatusConflict &&
			f.Code == "ReviewContextStageMissing" && f.Dispatch == "not_sent" {
			return t, &AsideStageMissing{route: intent.route, manifest: intent.manifest, aside: t.AsideID, birthDigest: t.LaunchDigest}
		}
	}
	if err != nil {
		return t, err
	}
	pending, cancelPending := context.WithTimeout(ctx, 12*time.Second)
	defer cancelPending()
	for {
		if child.Digest != t.LaunchDigest || child.AsideID != t.AsideID || child.Operation != setup.Placement.Launch {
			return t, Failed("ReviewStale", "not_sent").Error
		}
		if child.State != "launching" && child.State != "unknown" {
			break
		}
		// A pending birth can carry a pane without proving a writable actor.
		// Leave the home unbound so a later read can find the same birth.
		if !submit {
			return t, nil
		}
		select {
		case <-pending.Done():
			return t, nil
		case <-time.After(350 * time.Millisecond):
		}
		child = api.ReviewAsideChild{}
		if err := review(pending, setup.Machine, http.MethodGet, dest, nil, &child); err != nil {
			if pending.Err() != nil {
				return t, nil
			}
			return t, err
		}
	}

	switch child.State {
	case "refused", "ended":
		if child.Ready != nil {
			return t, Failed("protocol_error", "unknown").Error
		}
	case "created":
		if child.Child == nil {
			return t, Failed("protocol_error", "unknown").Error
		}
		ref := ReferenceFromTarget(setup.Machine, *child.Child)
		if !ref.valid() || ref.ConversationID != "" && ref.ConversationID != t.AsideID {
			return t, Failed("protocol_error", "unknown").Error
		}
	default:
		return t, Failed("protocol_error", "unknown").Error
	}
	bind := func() (api.ReviewAsideTurn, error) {
		var out api.ReviewAsideTurn
		b := api.ReviewAsideBinding{SessionProtocol: api.ManagedSessionProtocol, Launch: child, Target: child.Ready}
		if err := review(ctx, home, http.MethodPut, path+"/binding", b, &out); err != nil {
			return t, err
		}
		return out, nil
	}
	t, err = bind()
	if err != nil || child.State != "created" || child.Ready != nil || !submit {
		return t, err
	}
	// A single explicit submit waits briefly for the exact child socket. A
	// slower launch remains discoverable and admits only an explicit resume.
	ready, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	ticks := time.NewTicker(350 * time.Millisecond)
	defer ticks.Stop()
	for {
		select {
		case <-ready.Done():
			return t, nil
		case <-ticks.C:
		}
		var observed api.ReviewAsideChild
		if err := review(ready, setup.Machine, http.MethodGet, dest, nil, &observed); err != nil {
			return t, err
		}
		if (observed.State != "created" && observed.State != "refused") || observed.Child == nil || *observed.Child != *child.Child || observed.Digest != t.LaunchDigest {
			return t, Failed("ReviewStale", "not_sent").Error
		}
		if observed.Ready != nil || observed.State == "refused" {
			child = observed
			return bind()
		}
	}
}
