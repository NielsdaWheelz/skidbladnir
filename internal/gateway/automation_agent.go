package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/automation"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func workflowID(kind, key string) string {
	b := sha256.Sum256([]byte("skid workflow " + kind + "\x00" + key))
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

type stepTurn struct {
	ThreadID    string `json:"threadId"`
	TurnID      string `json:"turnId"`
	Environment string `json:"environment,omitempty"`
	Failed      string `json:"failed,omitempty"`
}

// The engine journals the receiver with the turn. Reconnect and cancel use that same address.
func (g *Gateway) workflowAgent(ctx context.Context, op string, data json.RawMessage) (any, error) {
	if op == "forge.issues.list" || op == "forge.pullRequests.list" {
		return g.listWorkflowItems(ctx, op, data)
	}
	environment, err := workflowEnvironment(op, data)
	if err != nil {
		return nil, err
	}
	if environment != "" && environment != g.machine.String() {
		return g.linkedWorkflowAgent(ctx, environment, op, data)
	}
	return g.localWorkflowAgent(ctx, op, data, "")
}

func (g *Gateway) localWorkflowAgent(ctx context.Context, op string, data json.RawMessage, origin string) (any, error) {
	switch op {
	case "start":
		return g.startWorkflowAgent(ctx, data, origin)
	case "result":
		var v struct {
			Turn    stepTurn
			QuietMs float64
		}
		if json.Unmarshal(data, &v) != nil || v.QuietMs < 0 || v.QuietMs > float64((1<<63-1)/time.Millisecond) {
			return nil, review.ErrInvalid
		}
		return g.workflowAgentResult(ctx, v.Turn, time.Duration(v.QuietMs*float64(time.Millisecond)), origin != "")
	case "interrupt":
		var v stepTurn
		if json.Unmarshal(data, &v) != nil || !api.ValidUUID(v.TurnID) || !api.ValidUUID(v.ThreadID) {
			return nil, review.ErrInvalid
		}
		return g.interruptWorkflowAgent(ctx, v)
	}
	return nil, review.ErrInvalid
}

// Stop only the input this step submitted. Reopening the same app can change
// the worker epoch, but cannot transfer this action's native binding.
func (g *Gateway) interruptWorkflowAgent(ctx context.Context, turn stepTurn) (string, error) {
	r, err := g.currentReviewInput(ctx, turn.TurnID, false)
	if err != nil || r.Target.Thread != turn.ThreadID {
		return "", review.ErrStale
	}
	switch r.State {
	case "refused", "failed", "interrupted", "invalid", "conflict":
		return "ended", nil
	}
	if r.ActualRoot != "" {
		_, err = g.reviews.InputResult(r, 0)
		if err == nil || errors.Is(err, review.ErrResultAcknowledged) {
			return "ended", nil
		}
		if !errors.Is(err, review.ErrResultPending) {
			return "", err
		}
	}
	owner, e := g.sessions.CurrentConversation(ctx, turn.ThreadID)
	if e != nil || owner.Provider != r.Target.Foreground.Provider || owner.Profile != r.Target.Profile || owner.Account != r.Target.Account {
		return "", review.ErrStale
	}
	target, c, e := g.scheduleDestination(ctx, automation.Task{Scope: scheduleScope(r.Target), ThreadMode: "continue", LaunchID: workflowID("stop-visit", turn.TurnID)})
	if e != nil {
		return "", e
	}
	op, what := "work.stop", r.ActualRoot
	if what == "" && r.State == "queued" {
		op, what = "queue.remove", turn.TurnID
	}
	if what == "" || !slices.ContainsFunc(c.AvailableActions, func(a api.ReviewAvailableAction) bool { return a.Operation == op && a.Target == what && a.Reason == "" }) {
		return "", errors.New("the exact native input cannot currently be stopped")
	}
	session, _, e := g.reviewActor(ctx, sessions.TerminalTarget{TmuxID: target.Session.TmuxID, IdentityToken: target.Session.IdentityToken, PaneID: target.PaneID})
	if e != nil || session.Agent == nil {
		return "", review.ErrStale
	}
	proof, e := managedworker.Call(ctx, session.Agent.WorkerSocket, managedworker.Request{Op: "review-receipt", ActionID: turn.TurnID, Thread: target.Thread})
	if e != nil || proof.Digest != r.Digest || proof.ActionID != turn.TurnID || proof.Thread != target.Thread || proof.ActualRoot != r.ActualRoot || proof.AcceptedItem != r.AcceptedItem {
		return "", review.ErrStale
	}
	key := workflowID("stop", turn.TurnID+"/"+c.Epoch+"/"+op)
	stopped, e := g.submitReviewInput(ctx, key, api.ReviewInput{SessionProtocol: api.ManagedSessionProtocol, Epoch: c.Epoch, Target: target, Action: &api.ReviewAction{Operation: op, TargetID: what}})
	if e != nil {
		return "", e
	}
	if stopped.State == "applied" {
		return "stopped", nil
	}
	if r.ActualRoot != "" {
		_, e = g.reviews.InputResult(r, 0)
		if e == nil || errors.Is(e, review.ErrResultAcknowledged) {
			return "ended", nil
		}
	}
	return "", errors.New("the addressed workflow input could not be confirmed stopped")
}

// Only a definite refusal before an input binding is an unsuccessful start.
// T3 journals that value and requires an explicit resume for a new attempt.
// A lost or ambiguous write keeps its original id for observation.
func workflowStart(r api.ReviewReceipt, err error) (stepTurn, error) {
	switch r.State {
	case "refused", "invalid", "conflict":
		if r.ActualRoot == "" && r.AcceptedItem == "" {
			return stepTurn{Failed: r.State + ": " + r.Reason}, nil
		}
	case "accepted", "queued", "steered":
		if err == nil {
			return stepTurn{ThreadID: r.Target.Thread, TurnID: r.ActionID}, nil
		}
	}
	if err == nil {
		err = fmt.Errorf("%w: workflow input is %s: %s", review.ErrDeliveryUnknown, r.State, r.Reason)
	}
	return stepTurn{}, err
}

func (g *Gateway) startWorkflowAgent(ctx context.Context, data json.RawMessage, origin string) (any, error) {
	var in struct {
		Key, Title, Prompt, Thread, Project, Environment string
		OutputSchema                                     json.RawMessage
		Issue                                            *checkout.WorkflowIssueAddress
		Model                                            *struct {
			InstanceID, Model string
			Options           []struct{ ID, Value string }
		}
		Launch *struct {
			Workspace                    *struct{ Type, Branch string }
			RuntimeMode, InteractionMode string
		}
	}
	if json.Unmarshal(data, &in) != nil || in.Key == "" || in.Prompt == "" || len(in.Prompt) > api.ReviewTextLimit || in.Environment != "" && in.Environment != g.machine.String() {
		return nil, errors.New("invalid workflow agent destination or prompt")
	}
	if in.Issue != nil && origin != "" {
		return nil, errors.New("an issue link belongs to a workflow agent on its own machine")
	}
	if in.Launch != nil && in.Launch.Workspace != nil && in.Launch.Workspace.Branch != "" {
		return nil, errors.New("the requested workflow checkout branch is unavailable")
	}
	if len(in.OutputSchema) != 0 {
		in.OutputSchema, _ = json.Marshal(in.OutputSchema)
	}
	if bytes.Equal(in.OutputSchema, []byte("null")) {
		in.OutputSchema = nil
	}
	cfg, err := g.workflows.Settings()
	if err != nil {
		return nil, err
	}
	if origin == "" && !cfg.Enabled {
		return nil, automation.ErrWorkflowsOff
	}
	var source api.ReviewWorkflowSource
	if origin != "" {
		raw, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		source = api.ReviewWorkflowSource{Machine: origin, Digest: fmt.Sprintf("%x", sha256.Sum256(raw))}
		in.Key = origin + "\x00" + in.Key
	}
	launch, id := workflowID("birth", in.Key), workflowID("input", in.Key)
	expected := in.Thread
	if expected == "" {
		expected = launch
	}
	finish := func(r api.ReviewReceipt, e error) (stepTurn, error) {
		turn, err := workflowStart(r, e)
		if err == nil && turn.ThreadID != "" && in.Issue != nil {
			g.linkWorkflowIssue(ctx, turn.ThreadID, in.Issue)
		}
		return turn, err
	}
	if r, e := g.currentReviewInput(ctx, id, false); e == nil {
		d, e := g.reviews.Delivery(r.Target.Session.Handle(), id)
		if e != nil || d.WorkflowSource != source || d.Input.Payload != in.Prompt || !bytes.Equal(d.Input.OutputSchema, in.OutputSchema) || r.Target.Thread != expected {
			return nil, review.ErrStale
		}
		return finish(r, nil)
	} else if !errors.Is(e, review.ErrMissing) {
		return nil, e
	}
	task := automation.Task{ID: in.Key, LaunchID: launch, InputID: id, ThreadMode: "continue"}
	if in.Thread != "" {
		if in.Launch != nil {
			return nil, errors.New("a continued thread keeps its launch settings")
		}
		if !api.ValidUUID(in.Thread) {
			return nil, review.ErrInvalid
		}
		// Reuse the existing pane when this app supplied a project's settings.
		for _, project := range cfg.Projects {
			if project.Thread == in.Thread {
				task.Scope = project
				break
			}
		}
		task.Scope.Thread = in.Thread
	} else {
		if in.Project == "" {
			return nil, errors.New("an agent step needs a project or a thread")
		}
		folder := in.Project
		fromApp := false
		if !filepath.IsAbs(folder) {
			current, e := g.sessions.CurrentConversation(ctx, in.Project)
			if e != nil {
				return nil, errors.New("the selected project is not registered on this machine")
			}
			folder, fromApp = current.CWD, true
		}
		scope, chosen := cfg.Projects[folder]
		if !chosen {
			if !fromApp && (origin == "" || in.Model == nil) {
				return nil, errors.New("no workflow project has been selected at this folder")
			}
			if in.Model == nil {
				return nil, errors.New("this project has no selected default model; select one in its session or name a model in the step")
			}
			scope.CWD = folder
		}
		if in.Model == nil {
			view, err := g.sessions.NewThreadDefaults(folder, "")
			if err != nil {
				return nil, err
			}
			sel := view.Effective.Selection
			if sel == nil {
				return nil, errors.New("no enrolled provider is available for this workflow project")
			}
			scope.Profile, scope.Provider, scope.Account = sel.Profile, sel.Provider, sel.Account
			scope.Model, scope.Effort = sel.Model, sel.Effort
		} else {
			profile, ok := g.sessions.Profile(agentruntime.ProfileKey(in.Model.InstanceID))
			if !ok || profile.Provider == "" || in.Model.Model == "" {
				return nil, errors.New("unknown provider instance or model")
			}
			scope.Profile, scope.Provider, scope.Model = string(profile.Key), profile.Provider.String(), in.Model.Model
			scope.Account, err = agentruntime.AccountScope(profile)
			if err != nil {
				return nil, err
			}
			scope.Effort = ""
			for _, o := range in.Model.Options {
				if o.ID != "effort" && o.ID != "reasoningEffort" {
					return nil, errors.New("unsupported workflow model option")
				}
				scope.Effort = o.Value
			}
		}
		if in.Launch != nil && (in.Launch.RuntimeMode != "" || in.Launch.InteractionMode != "" && in.Launch.InteractionMode != "default" || in.Launch.Workspace != nil && in.Launch.Workspace.Type != "root") {
			return nil, errors.New("the requested workflow launch settings are unavailable")
		}
		task.Scope, task.ThreadMode = scope, "new_thread"
	}
	if origin != "" {
		if err := g.reviews.BindWorkflowStart(id, source); err != nil {
			return nil, err
		}
	}
	target, c, err := g.scheduleDestination(ctx, task)
	if errors.Is(err, errScheduleLaunchRefused) {
		return stepTurn{Failed: err.Error()}, nil
	}
	if err != nil {
		return nil, err
	}
	r, err := g.submitManagedDelivery(ctx, target.Session.Handle(), id, "host workflow", api.ReviewDeliveryRequest{WorkflowSource: source, OutputSchema: in.OutputSchema, Automatic: "workflow", SessionProtocol: api.ManagedSessionProtocol, Session: &target.Session, Target: target, Epoch: c.Epoch, Mode: "queue", Scope: "note", ObservedRoot: c.CurrentRoot, WantResult: true, Segments: []api.ReviewSegment{{Text: &in.Prompt}}})
	return finish(r, err)
}

type workflowReply struct {
	Ending string                 `json:"ending"`
	Detail string                 `json:"detail"`
	Reply  string                 `json:"reply"`
	Output json.RawMessage        `json:"output,omitempty"`
	Seal   *api.ReviewAsideResult `json:"seal,omitempty"`
}

func (g *Gateway) workflowAgentResult(ctx context.Context, t stepTurn, quiet time.Duration, peer bool) (any, error) {
	if !api.ValidUUID(t.ThreadID) || !api.ValidUUID(t.TurnID) || t.Environment != "" && t.Environment != g.machine.String() {
		return nil, review.ErrInvalid
	}
	ticks := time.NewTicker(350 * time.Millisecond)
	defer ticks.Stop()
	for {
		r, err := g.currentReviewInput(ctx, t.TurnID, true)
		if err != nil {
			return nil, err
		}
		if r.Target.Thread != t.ThreadID {
			return nil, review.ErrStale
		}
		switch r.State {
		case "refused", "failed", "invalid", "conflict", "interrupted":
			ending := "failed"
			if r.State == "interrupted" {
				ending = "stopped"
			}
			return workflowReply{Ending: ending, Detail: r.Reason}, nil
		case "accepted", "steered":
			p, err := g.reviews.InputResult(r, 0)
			if err == nil {
				ending := "completed"
				if p.State == api.ReviewResultInterrupted {
					ending = "stopped"
				} else if p.State != api.ReviewResultAnswered {
					ending = "failed"
				}
				reply := workflowReply{Ending: ending, Detail: p.Reason}
				if peer {
					seal := p.Result()
					reply.Seal = &seal
				} else {
					var b bytes.Buffer
					for {
						data, err := base64.StdEncoding.DecodeString(p.Page)
						if err != nil {
							return nil, err
						}
						b.Write(data)
						if b.Len() == p.Length {
							break
						}
						if b.Len() > p.Length || len(data) == 0 {
							return nil, review.ErrStale
						}
						p, err = g.reviews.InputResult(r, b.Len())
						if err != nil {
							return nil, err
						}
					}
					reply.Reply = b.String()
				}
				d, err := g.reviews.Delivery(r.Target.Session.Handle(), t.TurnID)
				if err != nil {
					return nil, err
				}
				if len(d.Input.OutputSchema) != 0 && (ending == "completed" || p.Reason == "no_final_answer") {
					reply.Ending = "completed"
					output, err := g.workflowOutput(ctx, r, quiet)
					if err != nil {
						return nil, err
					}
					if output != nil {
						reply.Output = output
					}
				}
				return reply, nil
			}
			if !errors.Is(err, review.ErrResultPending) {
				return nil, err
			}
		case "unknown":
			return nil, review.ErrDeliveryUnknown
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticks.C:
		}
	}
}

// A completed agent can return its missing output from a later turn. Check its
// small typed result separately from the sealed transcript and its paged bytes.
func (g *Gateway) workflowOutput(ctx context.Context, r api.ReviewReceipt, quiet time.Duration) (json.RawMessage, error) {
	claim, _, err := g.reviews.Input(r.ActionID, true)
	if err != nil {
		return nil, err
	}
	args := automation.WorkflowOutputQuery{
		Archive: filepath.Join(managedworker.ResultDirectory(g.stateDir), "conversation-"+r.Target.Thread+".sqlite3"),
		Action:  r.ActionID, Digest: r.Digest, Root: r.ActualRoot, Item: r.AcceptedItem,
	}
	deadline := time.Now().Add(quiet)
	last := r.ActualRoot
	tick := time.NewTicker(350 * time.Millisecond)
	defer tick.Stop()
	for {
		raw, err := g.workflows.AgentOutput(ctx, args)
		if err != nil {
			return nil, err
		}
		var value struct {
			Output json.RawMessage
			Latest string
		}
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		if value.Output != nil || quiet <= 0 {
			return value.Output, nil
		}
		if value.Latest != "" && value.Latest != last {
			last = value.Latest
			deadline = time.Now().Add(quiet)
		}
		if time.Now().After(deadline) {
			status, err := managedworker.Call(ctx, claim.Socket, managedworker.Request{Op: "review-controls"})
			if err == nil && status.Thread != r.Target.Thread {
				return nil, review.ErrStale
			}
			if err != nil || status.CurrentRoot == "" {
				return nil, nil
			}
			deadline = time.Now().Add(quiet)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}
