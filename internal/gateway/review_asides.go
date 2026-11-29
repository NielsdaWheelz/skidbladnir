package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/jobs"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func asideNumber(r *http.Request, key string) (uint64, error) {
	if r.URL.RawQuery == "" {
		return 0, nil
	}
	raw, ok := strings.CutPrefix(r.URL.RawQuery, key+"=")
	n, err := strconv.ParseUint(raw, 10, 64)
	if !ok || err != nil || strconv.FormatUint(n, 10) != raw {
		return 0, review.ErrInvalid
	}
	if key == "offset" && (n > api.JobAnswerLimit || n%api.JobPageSize != 0) {
		return 0, review.ErrInvalid
	}
	return n, nil
}

func (g *Gateway) asideWait(w http.ResponseWriter, r *http.Request) (context.Context, func(), bool) {
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	live := g.register(ctx.Value(deviceContextKey{}).(string), "", "", cancel)
	if live == nil {
		cancel()
		writeError(w, errorUnauthenticated)
		return nil, nil, false
	}
	return ctx, func() { cancel(); g.unregister(live, nil) }, true
}
func (g *Gateway) reviewAsideTurn(w http.ResponseWriter, r *http.Request) {
	if !reviewPath(w, r, "s", "a") {
		return
	}
	h, id, action := r.PathValue("r"), r.PathValue("s"), r.PathValue("a")
	if r.Method == http.MethodPut {
		req, ok := decodeJSON[api.ReviewAsideTurnRequest](w, r)
		if !ok {
			return
		}
		v, err := g.reviews.ReserveAside(h, id, action, req)
		reviewResult(w, v, err)
		return
	}
	after, err := asideNumber(r, "after")
	if err != nil {
		reviewError(w, err)
		return
	}
	v, err := g.reviews.AsideTurn(h, id, action)
	if err == nil && v.Revision == after {
		ctx, done, ok := g.asideWait(w, r)
		if !ok {
			return
		}
		defer done()
		// Only a held reader samples the private document, until change or its deadline.
		ticks := time.NewTicker(350 * time.Millisecond)
		defer ticks.Stop()
		for err == nil && v.Revision == after && ctx.Err() == nil {
			select {
			case <-ctx.Done():
			case <-ticks.C:
				v, err = g.reviews.AsideTurn(h, id, action)
			}
		}
	}
	reviewResult(w, v, err)
}

func (g *Gateway) reviewAsideBinding(w http.ResponseWriter, r *http.Request) {
	if !reviewPath(w, r, "s", "a") {
		return
	}
	req, ok := decodeJSON[api.ReviewAsideBinding](w, r)
	if !ok {
		return
	}
	v, err := g.reviews.BindAside(r.PathValue("r"), r.PathValue("s"), r.PathValue("a"), req)
	reviewResult(w, v, err)
}
func (g *Gateway) reviewAsideReceipt(w http.ResponseWriter, r *http.Request) {
	if !reviewPath(w, r, "s", "a") {
		return
	}
	req, ok := decodeJSON[api.ReviewReceipt](w, r)
	if !ok {
		return
	}
	v, err := g.reviews.AsideReceipt(r.PathValue("r"), r.PathValue("s"), r.PathValue("a"), req)
	reviewResult(w, v, err)
}

func (g *Gateway) reviewAsideLaunch(w http.ResponseWriter, r *http.Request) {
	if !reviewPath(w, r, "s") {
		return
	}
	id := r.PathValue("s")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	var child api.ReviewAsideChild
	var err error
	if r.Method == http.MethodPut {
		l, ok := decodeJSON[api.ReviewAsideLaunch](w, r)
		if !ok {
			return
		}
		var owns bool
		child, owns, err = g.reviews.ClaimAsideLaunch(id, l)
		if err == nil && owns {
			// Finish this one claimed creation even if the caller disconnects.
			createCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			child, err = g.createReviewAside(createCtx, child, l)
			stop()
			if err != nil {
				w.(*trackedResponseWriter).dispatch = "unknown"
			}
		}
	}
	if err == nil && (r.Method == http.MethodGet || child.State == "launching") {
		var abandoned bool
		child, abandoned, err = g.reviews.AsideChild(id)
		if err == nil && abandoned {
			child, err = g.recoverAsideChild(ctx, child)
		}
	}
	if err == nil && child.Child != nil {
		child, err = g.observeAsideChild(ctx, child)
	}
	reviewResult(w, child, err)
}

// A crash between tmux birth and its receipt is recoverable only when the
// branch admission and its managed socket still identify the same worker.
func (g *Gateway) recoverAsideChild(ctx context.Context, child api.ReviewAsideChild) (api.ReviewAsideChild, error) {
	inventory, err := g.sessions.List(ctx)
	if err != nil {
		return child, err
	}
	socket := managedworker.SocketPath(g.stateDir, asideWorkerKey(child.AsideID))
	admission := strings.ReplaceAll(child.AsideID, "-", "")
	var target *api.Target
	for _, session := range inventory.Sessions {
		if session.Agent == nil || session.Agent.WorkerSocket != socket || session.ParentUnresolved ||
			session.ParentRevision != admission || child.Supervisor == nil || !api.SameParent(session.Parent, child.Supervisor) {
			continue
		}
		node, err := g.sessions.Branch(ctx, session.TmuxID, api.BranchRequest{Protocol: api.BranchProtocol, Action: "inspect", IdentityToken: session.IdentityToken}, nil)
		if err != nil {
			return child, err
		}
		birth := node.(api.BranchNode)
		if birth.BirthAdmission == admission && birth.Target.IdentityToken == session.IdentityToken && birth.Target.PaneID == session.ActivePaneID {
			if target != nil {
				target = nil
				break
			}
			target = &birth.Target
		}
	}
	return g.reviews.RecoverAsideChild(child.AsideID, target)
}

func asideWorkerKey(id string) []byte {
	sum := sha256.Sum256([]byte("review aside " + id))
	return sum[:16]
}
func (g *Gateway) evidencePath(id string) string {
	return filepath.Join(g.stateDir, "review-forks", id)
}
func (g *Gateway) createReviewAside(ctx context.Context, child api.ReviewAsideChild, l api.ReviewAsideLaunch) (api.ReviewAsideChild, error) {
	setup := l.Setup
	input := sessions.CreateInput{
		Kind: sessions.LaunchAgent, Profile: setup.Profile, CWD: setup.CWD,
		Worker: &sessions.WorkerLaunch{Key: asideWorkerKey(child.AsideID)}, OptionalTmuxName: "aside-" + child.AsideID,
		Parent: &setup.Supervisor, Admission: strings.ReplaceAll(child.AsideID, "-", ""),
	}
	launch := func() error {
		if setup.Scope == "through" {
			origin, err := g.reviews.AsideOrigin(l)
			if err != nil {
				return err
			}
			profile, ok := g.sessions.Profile(agentruntime.ProfileKey(setup.Profile))
			if !ok || !profile.Managed || profile.Provider.String() != origin.Target.Foreground.Provider {
				return review.ErrStale
			}
			account, err := agentruntime.AccountScope(profile)
			if err != nil {
				return err
			}
			if account != origin.Target.Account {
				return review.ErrStale
			}
			input.Model, input.Effort = origin.Model, origin.Effort
			last := l.Snapshot.Parts[len(l.Snapshot.Parts)-1].Source
			input.Worker.Fork = &sessions.ReviewFork{
				Thread: last.Thread, Cutoff: last.Cutoff, Evidence: g.evidencePath(child.AsideID), Settings: origin.SettingsDigest,
			}
			b, err := api.EncodeJSON(l.Snapshot)
			if err != nil {
				return err
			}
			if err := privatefile.WriteFile(input.Worker.Fork.Evidence, b); err != nil {
				return err
			}
		}
		observed, err := g.sessions.Create(ctx, input)
		if observed.Session.IdentityToken != "" {
			s := observed.Session
			child.Child = &api.Target{TmuxID: s.TmuxID, IdentityToken: s.IdentityToken, PaneID: s.ActivePaneID}
			child.State = "created"
		}
		return err
	}
	if err := launch(); err != nil && child.Child == nil {
		var sessionErr *sessions.Error
		switch {
		case errors.Is(err, sessions.ErrCreateDispatchUnknown):
			child.State, child.Reason = "unknown", "launch unknown. inspect the supervisor."
		case errors.As(err, &sessionErr):
			child.State, child.Reason = "refused", sessionErr.Message
		case errors.Is(err, review.ErrStale):
			child.State, child.Reason = "refused", "historical source, profile or checkout changed. reopen the passage."
		default:
			child.State, child.Reason = "refused", "child could not be started."
		}
		if input.Worker.Fork != nil && child.State == "refused" {
			if _, e := os.Stat(input.Worker.Fork.Evidence); e == nil {
				if e = privatefile.Remove(input.Worker.Fork.Evidence); e != nil {
					return child, errors.Join(g.reviews.FinishAsideLaunch(child), e)
				}
			} else if !errors.Is(e, os.ErrNotExist) {
				return child, errors.Join(g.reviews.FinishAsideLaunch(child), e)
			}
		}
	}
	return child, g.reviews.FinishAsideLaunch(child)
}

func (g *Gateway) observeAsideChild(ctx context.Context, child api.ReviewAsideChild) (api.ReviewAsideChild, error) {
	socket := managedworker.SocketPath(g.stateDir, asideWorkerKey(child.AsideID))
	marker := filepath.Join(managedworker.ResultDirectory(g.stateDir), "launch-"+filepath.Base(socket)+".failed")
	if child.State == "created" && child.Ready == nil {
		t := child.Child
		var ready *api.ReviewTarget
		var reason string
		if _, err := os.Stat(marker); err == nil {
			reason = "child worker failed before readiness. inspect the child terminal."
		} else if !errors.Is(err, os.ErrNotExist) {
			return child, err
		} else {
			session, target, err := g.reviewActor(ctx, sessions.TerminalTarget{TmuxID: t.TmuxID, IdentityToken: t.IdentityToken, PaneID: t.PaneID})
			var typed *sessions.Error
			switch {
			case errors.As(err, &typed) && (typed.Code == sessions.ErrorSessionNotFound || typed.Code == sessions.ErrorSessionIdentityMismatch):
				reason = "child session closed before worker readiness."
			case err != nil || session.Agent == nil || session.Agent.WorkerSocket != socket:
				return child, nil
			default:
				status, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "review-controls"})
				if err != nil || status.Thread == "" || status.State == "unavailable" {
					return child, nil
				}
				target.Thread = status.Thread
				ready = &target
			}
		}
		var err error
		child, err = g.reviews.SettleAsideStartup(child.AsideID, ready, reason)
		if err != nil {
			return child, err
		}
	}
	// The fork and its visible-item checks precede worker readiness. Reopening
	// completes cleanup after a crash between recording the outcome and unlink.
	for _, path := range []string{g.evidencePath(child.AsideID), marker} {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return child, err
		}
		if err := privatefile.Remove(path); err != nil {
			return child, err
		}
	}
	return child, nil
}

func (g *Gateway) reviewAsideStop(w http.ResponseWriter, r *http.Request) {
	if !reviewPath(w, r, "s", "a") {
		return
	}
	req, ok := decodeJSON[api.ReviewAsideStop](w, r)
	if !ok {
		return
	}
	t, err := g.reviews.AsideTurn(r.PathValue("r"), r.PathValue("s"), r.PathValue("a"))
	if err == nil && (req.ExpectedRoot == "" || t.Receipt == nil || req.ExpectedRoot != t.Receipt.ActualRoot || t.Result != nil) {
		err = review.ErrStale
	}
	reviewResult(w, t.Receipt, err)
}

func (g *Gateway) reviewInputStop(w http.ResponseWriter, r *http.Request) {
	if !reviewPath(w, r, "a") {
		return
	}
	req, ok := decodeJSON[api.ReviewAsideStop](w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	id := r.PathValue("a")
	receipt, err := g.currentReviewInput(ctx, id, false)
	if err != nil {
		reviewError(w, err)
		return
	}
	if req.ExpectedRoot == "" || req.ExpectedRoot != receipt.ActualRoot {
		reviewError(w, review.ErrStale)
		return
	}
	claim, _, err := g.reviews.Input(id, false)
	if err != nil {
		reviewError(w, err)
		return
	}
	t := receipt.Target
	actor, err := process.Observe(process.PID(t.Foreground.PID))
	if err != nil && !errors.Is(err, process.ErrProcessAbsent) {
		reviewError(w, err)
		return
	}
	if claim.Socket == "" || err != nil || string(actor.StartIdentity) != t.Foreground.StartIdentity {
		reviewError(w, review.ErrStale)
		return
	}
	// This action belongs to the accepting worker even if the user has since
	// selected another pane. The worker guards the interrupt against rollover.
	resp, err := managedworker.Call(ctx, claim.Socket, managedworker.Request{Op: "review-stop", ActionID: id, Thread: t.Thread, ObservedRoot: req.ExpectedRoot})
	result := api.ReviewAsideStopped{State: "unknown", Reason: "stop unknown. inspect the child."}
	if err == nil && (resp.State == "stopped" || resp.State == "refused" || resp.State == "unknown") {
		result.State, result.Reason = resp.State, resp.Reason
	}
	reviewResult(w, result, nil)
}

func (g *Gateway) reviewAsideResult(w http.ResponseWriter, r *http.Request) {
	if !reviewPath(w, r, "s", "a") {
		return
	}
	offset, err := asideNumber(r, "offset")
	if err != nil {
		reviewError(w, err)
		return
	}
	h, id, action := r.PathValue("r"), r.PathValue("s"), r.PathValue("a")
	if r.Method == http.MethodPut {
		req, ok := decodeJSON[api.ReviewAsidePage](w, r)
		if !ok {
			return
		}
		if int(offset) != req.Offset {
			reviewError(w, review.ErrInvalid)
			return
		}
		v, err := g.reviews.PutAsidePage(h, id, action, req)
		reviewResult(w, v, err)
		return
	}
	p, err := g.reviews.AsidePage(h, id, action, int(offset))
	reviewResult(w, p, err)
}
func (g *Gateway) reviewInputResult(w http.ResponseWriter, r *http.Request) {
	if !reviewPath(w, r, "a") {
		return
	}
	offset, err := asideNumber(r, "offset")
	if err != nil {
		reviewError(w, err)
		return
	}
	id := r.PathValue("a")
	receipt, err := g.currentReviewInput(r.Context(), id, true)
	if err != nil {
		reviewError(w, err)
		return
	}
	if receipt.ActualRoot == "" {
		reviewError(w, review.ErrStale)
		return
	}
	ack, err := g.reviews.AsideAcknowledged(id)
	if err != nil {
		reviewError(w, err)
		return
	}
	if r.Method == http.MethodDelete {
		m, ok := decodeJSON[api.ReviewAsideResult](w, r)
		if !ok {
			return
		}
		if ack == "" {
			p, err := g.jobs.ReviewResult(receipt, 0)
			if err != nil {
				// Concurrent acknowledgements may have already removed the file.
				if !errors.Is(err, jobs.ErrPending) {
					writeJobError(w, err)
					return
				}
				ack, err = g.reviews.AsideAcknowledged(id)
				if err != nil {
					reviewError(w, err)
					return
				}
				if ack == "" {
					writeJobError(w, jobs.ErrPending)
					return
				}
			} else if m.ActualRoot != receipt.ActualRoot || m.State != p.State || m.Reason != p.Reason || m.SHA256 != p.SHA256 || m.Length != p.Length {
				reviewError(w, review.ErrStale)
				return
			}
		}
		if err := g.reviews.AckAsideResult(id, m); err != nil {
			reviewError(w, err)
			return
		}
		if err := g.jobs.RemoveReviewResult(id); err != nil {
			reviewError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if ack != "" {
		writeJobError(w, jobs.ErrAcknowledged)
		return
	}
	ctx, done, ok := g.asideWait(w, r)
	if !ok {
		return
	}
	defer done()
	// Workers publish a per-action immutable file by rename. Poll only for a
	// held read, without registering a delegated job waiter or touching input.
	ticks := time.NewTicker(350 * time.Millisecond)
	defer ticks.Stop()
	for {
		p, err := g.jobs.ReviewResult(receipt, int(offset))
		if err == nil {
			v := api.ReviewAsidePage{
				JobID: id, ActualRoot: receipt.ActualRoot, State: p.State, Reason: p.Reason,
				Length: p.Length, SHA256: p.SHA256, Offset: p.Offset, Page: base64.StdEncoding.EncodeToString(p.Page),
			}
			reviewResult(w, v, nil)
			return
		}
		if !errors.Is(err, jobs.ErrPending) {
			writeJobError(w, err)
			return
		}
		select {
		case <-ctx.Done():
			writeJobError(w, jobs.ErrPending)
			return
		case <-ticks.C:
		}
	}
}
