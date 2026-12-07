package fleetclient

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func asideTurnPath(handle, id, action string) string {
	return "/v1/reviews/" + url.PathEscape(handle) + "/asides/" + url.PathEscape(id) + "/turns/" + url.PathEscape(action)
}

// ResumeAside requires the literal SHA-256 saved by the originator, or the
// digest of the frozen home question another paired reader explicitly adopts.
func (client *Client) ResumeAside(ctx context.Context, home, handle, id, action, literalDigest string) (api.ReviewAsideTurn, error) {
	if !api.ValidSHA256(literalDigest) {
		return api.ReviewAsideTurn{}, Failed("ReviewStale", "not_sent").Error
	}
	return client.reconcileAside(ctx, home, handle, id, action, literalDigest)
}

// ReadAside observes the original launch and input, settles their receipts
// and copies available results. Only an explicit resume can create
// a child or dispatch input that its owner has never seen.
func (client *Client) ReadAside(ctx context.Context, home, handle, id, action string) (api.ReviewAsideTurn, error) {
	return client.reconcileAside(ctx, home, handle, id, action, "")
}

func asideFailure(err error, code string) bool {
	var f *Failure
	return errors.As(err, &f) && f.Code == code
}

func (client *Client) reconcileAside(ctx context.Context, home, handle, id, action, literalDigest string) (api.ReviewAsideTurn, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	path := asideTurnPath(handle, id, action)
	var t api.ReviewAsideTurn
	if err := client.Review(ctx, home, http.MethodGet, path, nil, &t); err != nil {
		return t, err
	}
	if t.AsideID != id || t.ActionID != action {
		return t, Failed("ReviewStale", "not_sent").Error
	}
	submit := literalDigest != ""
	host := t.Launch.Setup.Machine
	if t.Input == nil {
		if t.Receipt != nil && t.Receipt.State == "refused" {
			return t, nil
		}
		var err error
		t, err = client.bindAside(ctx, home, path, t, literalDigest)
		if err != nil || t.Input == nil {
			return t, err
		}
	}
	inputPath := "/v1/review-input/" + url.PathEscape(t.ActionID)
	if t.Receipt == nil || t.Receipt.State == "claimed" || t.Receipt.State == "unknown" ||
		t.Receipt.State == "queued" || t.Receipt.State == "accepted" && t.Receipt.AcceptedItem == "" {
		var r api.ReviewReceipt
		err := client.Review(ctx, host, http.MethodGet, inputPath, nil, &r)
		if asideFailure(err, "ReviewNotFound") {
			if !submit || t.Receipt != nil {
				return t, nil
			}
			if t.Context == nil || t.Input.SealedInput == nil || t.Context.SHA256 != literalDigest ||
				t.Input.SealedInput.Manifest.SHA256 != literalDigest {
				return t, Failed("ReviewStale", "not_sent").Error
			}
			if err := client.stageAsideContext(ctx, *t.Context, t.AsideID); err != nil {
				return t, err
			}
			err = client.Review(ctx, host, http.MethodPut, inputPath, *t.Input, &r)
		}
		if err != nil {
			return t, err
		}
		if t.Receipt == nil || r != *t.Receipt {
			var updated api.ReviewAsideTurn
			body := api.ReviewAsideReceiptRequest{SessionProtocol: api.ManagedSessionProtocol, ReviewReceipt: r}
			if err := client.Review(ctx, home, http.MethodPut, path+"/receipt", body, &updated); err != nil {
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
		err := client.Review(ctx, host, http.MethodGet, inputPath+query, nil, &page)
		if asideFailure(err, "JobPending") {
			return t, nil
		}
		if asideFailure(err, "JobAcknowledged") {
			// Another reader may have sealed and acknowledged the same result.
			var current api.ReviewAsideTurn
			if e := client.Review(ctx, home, http.MethodGet, path, nil, &current); e != nil {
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
		if err := client.Review(ctx, home, http.MethodPut, path+query, body, &updated); err != nil {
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
		if err := client.Review(ctx, host, http.MethodDelete, inputPath+"/result", ack, nil); err != nil {
			return t, nil // the verified home answer is readable while execution is offline
		}
		var updated api.ReviewAsideTurn
		b := api.ReviewAsideBinding{SessionProtocol: api.ManagedSessionProtocol, Launch: *t.LaunchReceipt, Acknowledged: t.Result}
		if err := client.Review(ctx, home, http.MethodPut, path+"/binding", b, &updated); err != nil {
			return t, err
		}
		t = updated
	}
	return t, nil
}

func (client *Client) bindAside(ctx context.Context, home, path string, t api.ReviewAsideTurn, literalDigest string) (api.ReviewAsideTurn, error) {
	setup := t.Launch.Setup
	submit := literalDigest != ""
	dest := "/v1/review-asides/" + url.PathEscape(t.AsideID)
	admission := strings.ReplaceAll(t.AsideID, "-", "")
	if r := t.LaunchReceipt; r != nil && r.State == "refused" && !t.AdmissionPending {
		return t, nil
	}
	var child api.ReviewAsideChild
	var err error
	if t.AdmissionPending && t.LaunchReceipt != nil {
		child = *t.LaunchReceipt
	} else {
		err = client.Review(ctx, setup.Machine, http.MethodGet, dest, nil, &child)
	}
	if asideFailure(err, "ReviewNotFound") {
		if !submit || t.LaunchReceipt != nil {
			return t, nil
		}
		if t.Context == nil || t.Context.SHA256 != literalDigest {
			return t, Failed("ReviewStale", "not_sent").Error
		}
		if err := client.stageAsideContext(ctx, *t.Context, t.AsideID); err != nil {
			return t, err
		}
		if failure := client.checkBranchWriter(ctx, setup.Supervisor.Machine); failure != nil {
			return t, failure
		}
		if setup.Machine != setup.Supervisor.Machine {
			if failure := client.checkBranchWriter(ctx, setup.Machine); failure != nil {
				return t, failure
			}
		}
		parent := client.branch(ctx, setup.Supervisor, api.BranchRequest{Action: "reserve", ID: admission, Machine: setup.Machine})
		if !parent.OK {
			return t, parent.Error
		}
		if parent.Value.(api.BranchReservation).Disposition == api.BranchReserved {
			body := api.ReviewAsideLaunchRequest{
				SessionProtocol: api.ManagedSessionProtocol, Context: t.Launch.Context, Setup: setup,
			}
			err = client.Review(ctx, setup.Machine, http.MethodPut, dest, body, &child)
		} else {
			// Another client may have completed the birth after our missing GET.
			err = client.Review(ctx, setup.Machine, http.MethodGet, dest, nil, &child)
		}
	}
	if err != nil {
		return t, err
	}
	pending, cancelPending := context.WithTimeout(ctx, 12*time.Second)
	defer cancelPending()
	for {
		if child.Digest != t.LaunchDigest || child.AsideID != t.AsideID {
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
		if err := client.Review(pending, setup.Machine, http.MethodGet, dest, nil, &child); err != nil {
			if pending.Err() != nil {
				return t, nil
			}
			return t, err
		}
	}

	switch child.State {
	case "refused":
		// If tmux created a child before the worker failed, settle its birth
		// even though no input can reach it.
		if child.Ready != nil {
			return t, Failed("protocol_error", "unknown").Error
		}
		var born *api.SessionRef
		pane := child.Terminal
		if pane == nil {
			pane = child.Child // a confirmed birth can later refuse readiness
		}
		if pane != nil {
			ref := Reference{Machine: setup.Machine, ConversationID: pane.ConversationID, TmuxID: pane.TmuxID, IdentityToken: pane.IdentityToken, PaneID: pane.PaneID}
			if !ref.valid() {
				return t, Failed("protocol_error", "unknown").Error
			}
			born = new(ref.SessionRef())
		}
		if f := client.completeAdmission(ctx, setup.Supervisor, admission, born); f != nil {
			var out api.ReviewAsideTurn
			if e := client.Review(ctx, home, http.MethodPut, path+"/binding", api.ReviewAsideBinding{SessionProtocol: api.ManagedSessionProtocol, Launch: child, AdmissionPending: true}, &out); e != nil {
				return t, e
			}
			return out, f
		}
	case "created":
		if child.Child == nil {
			return t, Failed("protocol_error", "unknown").Error
		}
		ref := api.SessionRef{Machine: setup.Machine, TmuxID: child.Child.TmuxID, IdentityToken: child.Child.IdentityToken}
		if f := client.completeAdmission(ctx, setup.Supervisor, admission, &ref); f != nil {
			return t, f
		}
	default:
		return t, Failed("protocol_error", "unknown").Error
	}
	bind := func() (api.ReviewAsideTurn, error) {
		var out api.ReviewAsideTurn
		b := api.ReviewAsideBinding{SessionProtocol: api.ManagedSessionProtocol, Launch: child, Target: child.Ready}
		if err := client.Review(ctx, home, http.MethodPut, path+"/binding", b, &out); err != nil {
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
		if err := client.Review(ready, setup.Machine, http.MethodGet, dest, nil, &observed); err != nil {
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
