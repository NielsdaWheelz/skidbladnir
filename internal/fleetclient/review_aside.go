package fleetclient

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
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

func (client *Client) SubmitAside(ctx context.Context, home, handle, id, action string, req api.ReviewAsideTurnRequest) (t api.ReviewAsideTurn, err error) {
	path := asideTurnPath(handle, id, action)
	if err = client.Review(ctx, home, http.MethodPut, path, req, &t); err != nil {
		return
	}
	return client.driveAside(ctx, home, path, t, true, nil)
}

func (client *Client) ResumeAside(ctx context.Context, home, handle, id, action string) (api.ReviewAsideTurn, error) {
	return client.readAside(ctx, home, asideTurnPath(handle, id, action), true, nil)
}

// ResumeAsideWithDigest binds a fresh input dispatch to the SHA-256 of the
// literal payload the originating device saved before contacting the home.
func (client *Client) ResumeAsideWithDigest(ctx context.Context, home, handle, id, action, payloadDigest string) (api.ReviewAsideTurn, error) {
	return client.readAside(ctx, home, asideTurnPath(handle, id, action), true, &payloadDigest)
}

// ReadAside observes the original launch and input, settles their receipts
// and copies available results. Only explicit submission or resume can create
// a child or dispatch input that its owner has never seen.
func (client *Client) ReadAside(ctx context.Context, home, handle, id, action string) (api.ReviewAsideTurn, error) {
	return client.readAside(ctx, home, asideTurnPath(handle, id, action), false, nil)
}

func (client *Client) readAside(ctx context.Context, home, path string, submit bool, payloadDigest *string) (t api.ReviewAsideTurn, err error) {
	if err = client.Review(ctx, home, http.MethodGet, path, nil, &t); err != nil {
		return
	}
	return client.driveAside(ctx, home, path, t, submit, payloadDigest)
}

func asideFailure(err error, code string) bool {
	var f *Failure
	return errors.As(err, &f) && f.Code == code
}

func (client *Client) driveAside(ctx context.Context, home, path string, t api.ReviewAsideTurn, submit bool, payloadDigest *string) (api.ReviewAsideTurn, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	host := t.Launch.Setup.Machine
	if t.Input == nil {
		if t.Receipt != nil && t.Receipt.State == "refused" {
			return t, nil
		}
		var err error
		t, err = client.bindAside(ctx, home, path, t, submit)
		if err != nil || t.Input == nil {
			return t, err
		}
	}
	inputPath := "/v1/review-input/" + url.PathEscape(t.ActionID)
	if t.Receipt == nil || t.Receipt.State == "claimed" || t.Receipt.State == "queued" {
		var r api.ReviewReceipt
		err := client.Review(ctx, host, http.MethodGet, inputPath, nil, &r)
		if asideFailure(err, "ReviewNotFound") {
			if !submit || t.Receipt != nil {
				return t, nil
			}
			if payloadDigest != nil && fmt.Sprintf("%x", sha256.Sum256([]byte(t.Input.Payload))) != *payloadDigest {
				return t, Failed("ReviewStale", "not_sent").Error
			}
			err = client.Review(ctx, host, http.MethodPut, inputPath, *t.Input, &r)
		}
		if err != nil {
			return t, err
		}
		if t.Receipt == nil || r != *t.Receipt {
			var updated api.ReviewAsideTurn
			if err := client.Review(ctx, home, http.MethodPut, path+"/receipt", r, &updated); err != nil {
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
		var updated api.ReviewAsideTurn
		if err := client.Review(ctx, home, http.MethodPut, path+query, page, &updated); err != nil {
			return t, err
		}
		if updated.Result == nil && updated.NextOffset <= t.NextOffset {
			return t, Failed("protocol_error", "unknown").Error
		}
		t = updated
	}
	if !t.Acknowledged {
		// The home verifies by reopening before publishing Result. A reconnect
		// can finish either half of acknowledgement using that durable seal.
		if err := client.Review(ctx, host, http.MethodDelete, inputPath+"/result", *t.Result, nil); err != nil {
			t.CleanupPending = true
			return t, nil // the verified home answer is readable while execution is offline
		}
		var updated api.ReviewAsideTurn
		b := api.ReviewAsideBinding{Launch: *t.LaunchReceipt, Acknowledged: t.Result}
		if err := client.Review(ctx, home, http.MethodPut, path+"/binding", b, &updated); err != nil {
			return t, err
		}
		t = updated
	}
	return t, nil
}

func (client *Client) bindAside(ctx context.Context, home, path string, t api.ReviewAsideTurn, submit bool) (api.ReviewAsideTurn, error) {
	setup := t.Launch.Setup
	dest := "/v1/review-asides/" + url.PathEscape(t.AsideID)
	admission := strings.ReplaceAll(t.AsideID, "-", "")
	if r := t.LaunchReceipt; r != nil && (r.State == "refused" && !t.AdmissionPending || r.State == "unknown") {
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
		if !submit {
			return t, nil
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
			err = client.Review(ctx, setup.Machine, http.MethodPut, dest, t.Launch, &child)
		} else {
			// Another client may have completed the birth after our missing GET.
			err = client.Review(ctx, setup.Machine, http.MethodGet, dest, nil, &child)
		}
	}
	if err != nil {
		return t, err
	}
	if child.Digest != t.LaunchDigest || child.AsideID != t.AsideID {
		return t, Failed("ReviewStale", "not_sent").Error
	}

	switch child.State {
	case "launching":
		return t, nil
	case "unknown": // Keep the supervisor admission pending for an ambiguous birth.
	case "refused":
		// If tmux created a child before the worker failed, settle its birth
		// even though no input can reach it.
		var born *api.SessionRef
		if child.Child != nil {
			born = &api.SessionRef{Machine: setup.Machine, TmuxID: child.Child.TmuxID, IdentityToken: child.Child.IdentityToken}
		}
		if f := client.completeAdmission(ctx, setup.Supervisor, admission, born); f != nil {
			var out api.ReviewAsideTurn
			if e := client.Review(ctx, home, http.MethodPut, path+"/binding", api.ReviewAsideBinding{Launch: child, AdmissionPending: true}, &out); e != nil {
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
		b := api.ReviewAsideBinding{Launch: child, Target: child.Ready}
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
func (client *Client) StopAside(ctx context.Context, home, handle, id, action, expectedRoot string) (out api.ReviewAsideStopped, err error) {
	req := api.ReviewAsideStop{ExpectedRoot: expectedRoot}
	var receipt api.ReviewReceipt
	err = client.Review(ctx, home, http.MethodPost, asideTurnPath(handle, id, action)+"/stop", req, &receipt)
	if err != nil {
		return
	}
	err = client.Review(ctx, receipt.Target.Session.Machine, http.MethodPost, "/v1/review-input/"+url.PathEscape(action)+"/stop", req, &out)
	return
}
