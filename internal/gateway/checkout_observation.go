package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

func (g *Gateway) checkoutSession(ctx context.Context, incarnation api.StoreIncarnation, target api.LiveTarget) (sessions.Session, error) {
	if g.lifecycle == nil || !target.Valid() || incarnation != g.lifecycle.Incarnation() {
		return sessions.Session{}, checkout.ErrChanged
	}
	host := g.lifecycle.Capabilities()
	if target.Address.Host != host.Host || target.Address.Enrollment != host.Enrollment {
		return sessions.Session{}, checkout.ErrChanged
	}
	current, err := g.lifecycle.Target(ctx, target.Address.Instance)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, lifecycle.ErrEnded) || errors.Is(err, lifecycle.ErrBinding) {
		return sessions.Session{}, checkout.ErrChanged
	}
	if errors.Is(err, lifecycle.ErrPendingBinding) {
		return sessions.Session{}, sessions.ErrTerminalUnavailable
	}
	if err != nil {
		return sessions.Session{}, err
	}
	if current != target {
		return sessions.Session{}, checkout.ErrChanged
	}
	binding, managed := target.Binding.(api.ManagedBinding)
	if !managed {
		return g.sessions.CheckoutTerminal(ctx, target)
	}
	c, err := g.lifecycle.Writer(ctx, target.Address.Instance)
	if err != nil {
		return sessions.Session{}, err
	}
	if c.Thread != binding.Conversation || c.Account != binding.Account.Scope() {
		return sessions.Session{}, checkout.ErrChanged
	}
	session, err := g.sessions.ResolveLifecycleManaged(ctx, c)
	if err != nil {
		return sessions.Session{}, sessions.ErrTerminalUnavailable
	}
	agent := session.Agent
	if agent == nil {
		return sessions.Session{}, sessions.ErrTerminalUnavailable
	}
	hello, err := managedworker.BoundSessionHandshake(ctx, agent.WorkerSocket, agent.PID, agent.StartIdentity)
	if err != nil || hello.Protocol != api.ManagedSessionProtocol || hello.ExecutionBackend != managedworker.ExecutionBackend {
		return sessions.Session{}, sessions.ErrTerminalUnavailable
	}
	if hello.Thread != binding.Conversation || hello.Epoch != binding.Epoch || !filepath.IsAbs(hello.Workspace) {
		return sessions.Session{}, checkout.ErrChanged
	}
	session.CWD = hello.Workspace
	return session, nil
}

func (g *Gateway) readCheckoutObservation(w http.ResponseWriter, r *http.Request) {
	if g.lifecycle == nil {
		writeError(w, errorLifecycleVersion)
		return
	}
	in, ok := decodeJSON[api.CheckoutEnvelope](w, r)
	if !ok {
		return
	}
	var tag struct{ Kind string }
	if json.Unmarshal(in.Request, &tag) == nil && tag.Kind == "run" {
		g.readCheckoutRun(w, r, in)
		return
	}
	var req api.CheckoutReadRequest
	if r.PathValue("instance") != string(in.Target.Address.Instance) || !api.ValidUUID(string(in.Incarnation)) || strictjson.Decode(in.Request, &req) != nil || !req.Valid() {
		writeError(w, errorInvalidRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	session, err := g.checkoutSession(ctx, in.Incarnation, in.Target)
	if err != nil {
		writeError(w, checkoutFailure(err))
		return
	}
	result := checkout.Observation{Incarnation: in.Incarnation, Target: in.Target, Part: req.Kind, Key: req.Key, ObservedAt: time.Now().UTC()}
	profile := g.checkoutProfile(session)
	var report checkout.Report
	if req.Kind == "detail" {
		report, err = g.checkout.Detail(ctx, session.CWD)
	} else {
		report, err = g.checkout.Core(ctx, session.CWD)
	}
	if err != nil {
		result.State, result.Reason = "unavailable", checkoutFailure(err).Message
		writeJSON(w, http.StatusOK, result, nil)
		return
	}
	key := report.Key()
	if req.Key != nil && key != *req.Key {
		writeError(w, checkoutFailure(checkout.ErrChanged))
		return
	}
	result.ObservedAt = report.ObservedAt
	switch req.Kind {
	case "core":
		result.State, result.Report, result.SelectedFolder = "outside_git", &report, session.CWD
		if report.Repository != nil {
			report.Repository.Files = nil // detailed paths belong to the detail read
			result.State, result.Key = "repository", &key
		}
	case "detail":
		result.SelectedFolder = session.CWD
		result.State, result.Report, result.History = "ready", &report, g.checkout.HistorySubject(ctx, report)
		report.ApplyActionOffers(profile, session.Connection != nil || session.ActiveProcessFailed())
	case "sharing":
		result.State = "complete"
		candidates, incomplete, err := g.lifecycle.CheckoutLocations(ctx, in.Target)
		result.ObservedAt = time.Now().UTC() // the location snapshot used for this section
		if err != nil {
			incomplete = true
		} else {
			result.Rows, incomplete = g.checkout.Sharing(ctx, key.Worktree, candidates, incomplete)
		}
		if incomplete {
			result.State, result.Reason = "incomplete", "sharing incomplete"
		}
	case "review":
		ready, err := g.checkout.Review(ctx, &report, profile)
		if session.Connection != nil || session.ActiveProcessFailed() {
			report.ReviewCommand = nil
		}
		if report.Run != nil && report.Run.Target != in.Target {
			report.Run = nil
		}
		result.State, result.Report, result.History = "ready", &report, report.ReviewSubject()
		if !ready || err != nil {
			result.State, result.Reason = "unavailable", "pull request status unavailable"
		}
	}
	// Independent reads can finish after a shell changes directory or a
	// worktree switches branches. Never publish those facts under the old key.
	after, err := g.checkoutSession(ctx, in.Incarnation, in.Target)
	if err != nil {
		writeError(w, checkoutFailure(err))
		return
	}
	if after.CWD != session.CWD {
		writeError(w, checkoutFailure(checkout.ErrChanged))
		return
	}
	if req.Key != nil {
		fresh, err := g.checkout.Core(ctx, after.CWD)
		if err != nil {
			writeError(w, checkoutFailure(err))
			return
		}
		if fresh.Key() != key {
			writeError(w, checkoutFailure(checkout.ErrChanged))
			return
		}
	}
	writeJSON(w, http.StatusOK, result, nil)
}
