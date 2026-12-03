package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

// The provider's tool must be able to finish its call before its own writer is
// released. A gateway restart resumes the same request and continuation ids.
func (g *Gateway) runWorktreeMoves(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		for _, kind := range []string{"worktree-requests", "worktree-continuations"} {
			dir := filepath.Join(managedworker.ResultDirectory(g.stateDir), kind)
			files, err := os.ReadDir(dir)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				g.logger.Warn("Worktree.ReadFailed", "error", err)
			}
			for _, f := range files {
				id, ok := strings.CutSuffix(f.Name(), ".json")
				if f.IsDir() || !ok || !api.ValidUUID(id) {
					continue
				}
				if ctx.Err() != nil {
					return
				}
				if kind == "worktree-requests" {
					err = g.advanceWorktreeRequest(ctx, dir, id)
				} else {
					err = g.sendWorktreeContinuation(ctx, dir, id)
				}
				if err != nil && ctx.Err() == nil {
					g.logger.Warn("Worktree.Pending", "id", id, "error", err)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (g *Gateway) advanceWorktreeRequest(ctx context.Context, dir, id string) error {
	path := filepath.Join(dir, id+".json")
	raw, err := privatefile.Read(path, api.WorktreeContinuationWireLimit)
	if err != nil {
		return err
	}
	dest := filepath.Join(dir, "settled")
	receipt := filepath.Join(dest, id+".receipt")
	// Settlement commits when the receipt is durably written. A restart
	// between that write and archiving the request must keep its decision.
	if _, err := os.Stat(receipt); err == nil {
		return os.Rename(path, filepath.Join(dest, id+".json"))
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var petition struct {
		ID                 string  `json:"id"`
		Thread             string  `json:"thread"`
		Epoch              string  `json:"epoch"`
		Root               string  `json:"root"`
		Socket             string  `json:"socket"`
		Provider           string  `json:"provider"`
		Profile            string  `json:"profile"`
		Account            string  `json:"account"`
		CWD                string  `json:"cwd"`
		Branch             string  `json:"branch"`
		BaseRef            string  `json:"baseRef"`
		RunSetupScript     *bool   `json:"runSetupScript"`
		StartFromOrigin    *bool   `json:"startFromOrigin"`
		ContinuationPrompt *string `json:"continuationPrompt"`
	}
	var result map[string]any
	settle := func(state, reason string) error {
		if result == nil {
			result = map[string]any{}
		}
		result["state"] = state
		if reason != "" {
			result["reason"] = reason
		}
		data, err := json.Marshal(result)
		if err != nil {
			return err
		}
		if err = privatefile.WriteFile(receipt, data); err != nil {
			return err
		}
		return os.Rename(path, filepath.Join(dest, id+".json"))
	}
	if strictjson.Decode(raw, &petition) != nil || petition.ID != id || !api.ValidUUID(petition.Thread) || !api.ValidUUID(petition.Epoch) || !api.ValidSHA256(petition.Account) {
		return settle("refused", "invalid worktree request")
	}
	move := &api.AgentWorktreeMove{Branch: petition.Branch, BaseRef: petition.BaseRef, RunSetupScript: petition.RunSetupScript, StartFromOrigin: petition.StartFromOrigin, ContinuationPrompt: petition.ContinuationPrompt}
	out, err := g.sessions.ObserveSwitch(ctx, id)
	if err == nil && out.Request.Worktree != nil {
		// The host chose this bit on first admission. It is absent from a provider petition.
		move.AllowProjectCommands = out.Request.Worktree.AllowProjectCommands
	}
	if errors.Is(err, os.ErrNotExist) {
		c := api.AgentConversation{Provider: petition.Provider, Account: petition.Account, Thread: petition.Thread}
		pane, ok := g.sessions.RecordedConversationPane(c)
		if !ok {
			return settle("refused", "the source writer has no live claim")
		}
		session, target, err := g.reviewActor(ctx, sessions.TerminalTarget(pane))
		if err != nil {
			return err
		}
		if session.Agent == nil || filepath.Base(session.Agent.WorkerSocket) != petition.Socket ||
			target.Account != c.Account || target.Profile != petition.Profile || target.Foreground.Provider != c.Provider {
			return settle("refused", "the source writer changed")
		}
		socket := session.Agent.WorkerSocket
		controls, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "review-controls"})
		if err != nil {
			return err
		}
		if controls.Thread != c.Thread || controls.Epoch != petition.Epoch || controls.Workspace != petition.CWD {
			return settle("refused", "the source visit changed")
		}
		if controls.State != "idle" && (petition.Root == "" || controls.CurrentRoot != petition.Root) {
			return settle("refused", "the initiating turn changed")
		}
		confirmation, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "worktree-request-confirm", SessionProtocol: api.ManagedSessionProtocol, Thread: c.Thread, Epoch: controls.Epoch, ID: id, Digest: fmt.Sprintf("%x", sha256.Sum256(raw))})
		if err != nil {
			return err
		}
		if confirmation.State != "confirmed" {
			return settle("refused", "the source writer did not confirm this tool call")
		}
		move.AllowProjectCommands = confirmation.DelegationModes.Permission == "Full access"
		target.Thread = c.Thread
		out.Request = api.AgentSwitchRequest{SessionProtocol: api.ManagedSessionProtocol, From: target, Epoch: petition.Epoch, Profile: petition.Profile, ExpectedAccount: c.Account, Worktree: move}
	} else if err != nil {
		return err
	} else if out.Request.From.Thread != petition.Thread || out.Request.From.Account != petition.Account || out.Request.Epoch != petition.Epoch || out.Request.Profile != petition.Profile || !reflect.DeepEqual(out.Request.Worktree, move) {
		return settle("refused", "the id belongs to another handoff")
	}
	if out.ID == "" || out.Phase == "closing" || out.Phase == "released" {
		out, err = g.sessions.SwitchFromTurn(ctx, id, out.Request, petition.Root)
		if errors.Is(err, sessions.ErrSwitchRefused) || errors.Is(err, sessions.ErrAgentLaunchConflict) {
			return settle("refused", err.Error())
		}
		if err != nil {
			return err
		}
	}
	if out.State == "created" {
		result, err = g.sessions.WorktreeMoveResult(out)
		if err != nil {
			return err
		}
	}
	if out.State == "created" || out.State == "refused" {
		return settle(out.State, out.Reason)
	}
	return nil
}

func (g *Gateway) sendWorktreeContinuation(ctx context.Context, dir, id string) error {
	out, err := g.sessions.ObserveSwitch(ctx, id)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, id+".json")
	if out.State == "refused" {
		return os.Remove(path)
	}
	if out.State != "created" || out.Target == nil {
		return nil
	}
	move := out.Request.Worktree
	if move == nil || move.ContinuationPrompt == nil || !api.ValidUUID(out.ContinuationID) {
		return errors.New("invalid worktree continuation")
	}
	home := api.SessionRef{Machine: g.machine.String(), TmuxID: out.Target.TmuxID, IdentityToken: out.Target.IdentityToken}
	finish := func(receipt api.ReviewReceipt) error {
		if err := recordWorktreeContinuation(dir, id, receipt); err != nil {
			return err
		}
		return os.Remove(path)
	}
	prior, err := g.currentReviewInput(ctx, out.ContinuationID, false)
	if err != nil && !errors.Is(err, review.ErrMissing) {
		return err
	}
	if errors.Is(err, review.ErrMissing) {
		var target api.ReviewTarget
		var epoch string
		automatic := api.WorktreeContinuation
		stored, err := g.reviews.DeliveryForWrite(home.Handle(), out.ContinuationID)
		switch {
		case err == nil:
			// Recover the already reserved input against its original visit.
			// The normal delivery path fences its claim if that visit is gone.
			target, epoch, automatic = stored.Input.Target, stored.Input.Epoch, stored.Input.Automatic
		case errors.Is(err, review.ErrMissing):
			if g.sessions.WorktreeReceiverExited(id) {
				return finish(api.ReviewReceipt{ActionID: out.ContinuationID, State: "refused", Reason: "the receiving writer exited before delivery"})
			}
			session, live, err := g.reviewActor(ctx, sessions.TerminalTarget(*out.Target))
			var sessionErr *sessions.Error
			if errors.Is(err, sessions.ErrTerminalTargetChanged) || errors.As(err, &sessionErr) &&
				(sessionErr.Code == sessions.ErrorSessionNotFound || sessionErr.Code == sessions.ErrorSessionIdentityMismatch) {
				return finish(api.ReviewReceipt{ActionID: out.ContinuationID, State: "refused", Reason: "the receiving session closed before delivery"})
			}
			if err != nil {
				return err
			}
			if session.Agent == nil || session.ForegroundFailed() {
				return errors.New("worktree receiver unavailable")
			}
			c, err := managedworker.Call(ctx, session.Agent.WorkerSocket, managedworker.Request{Op: "review-controls"})
			if err != nil {
				return err
			}
			if c.Thread != out.Thread || c.Workspace != out.Workspace || session.Agent.WorkerSocket != g.sessions.AgentLaunchSocket(id) {
				return finish(api.ReviewReceipt{ActionID: out.ContinuationID, State: "refused", Reason: "the receiving writer changed before delivery"})
			}
			live.Thread = c.Thread
			target, epoch = live, c.Epoch
		default:
			return err
		}
		if target.Session != home || target.PaneID != out.Target.PaneID || target.Thread != out.Thread || target.Profile != out.Request.Profile ||
			target.Account != out.Request.From.Account || target.Foreground.Provider != out.Request.From.Foreground.Provider {
			return finish(api.ReviewReceipt{ActionID: out.ContinuationID, State: "refused", Reason: "the receiving conversation changed before delivery"})
		}
		prior, err = g.submitManagedDelivery(ctx, home.Handle(), out.ContinuationID, "worktree handoff", api.ReviewDeliveryRequest{Automatic: automatic, SessionProtocol: api.ManagedSessionProtocol, Session: &home, Target: target, Epoch: epoch, Mode: "queue", Scope: "note", Segments: []api.ReviewSegment{{Text: move.ContinuationPrompt}}})
		if prior.ActionID == "" && err != nil {
			return err
		}
	}
	if prior.Target.Thread != out.Thread || prior.Target.Account != out.Request.From.Account || prior.ActionID != out.ContinuationID {
		return errors.New("worktree continuation receipt changed")
	}
	delivery, err := g.reviews.DeliveryForWrite(home.Handle(), out.ContinuationID)
	if err != nil {
		return err
	}
	in := delivery.Input
	if delivery.Digest != prior.Digest || in.Target != prior.Target || in.Target.Session != home || in.Target.PaneID != out.Target.PaneID ||
		in.Mode != "queue" || in.Scope != "note" || in.Payload != *move.ContinuationPrompt || len(in.Attachments) != 0 || len(in.ThreadReferences) != 0 || in.Action != nil {
		return errors.New("worktree continuation id belongs to another message")
	}
	return finish(prior)
}
