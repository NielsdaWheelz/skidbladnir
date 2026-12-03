package gateway

import (
	"context"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/automation"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func (g *Gateway) resumeDueConversations(ctx context.Context) error {
	for after := ""; ; {
		page, err := g.sessions.UsageRecoveryDue(ctx, after)
		if err != nil {
			return err
		}
		for _, c := range page.Candidates {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := g.resumeAtReset(ctx, c); err != nil && ctx.Err() == nil {
				g.logger.Warn("Conversation.UsageRecoverySkipped", "thread", c.Thread, "error", err)
			}
		}
		if page.Next == "" {
			return nil
		}
		after = page.Next
	}
}

func (g *Gateway) resumeAtReset(ctx context.Context, c sessions.UsageRecoveryCandidate) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	current, err := g.sessions.CurrentConversation(ctx, c.Thread)
	if err != nil {
		return err
	}
	if !strings.EqualFold(current.Provider, c.Provider) {
		return nil
	}
	c.Provider = current.Provider
	if current != c.ConversationDescriptor || !api.ValidUUID(c.RequestID) {
		return nil
	}

	owner := api.AgentConversation{Provider: c.Provider, Account: c.Account, Thread: c.Thread}
	scope := automation.Scope{Provider: c.Provider, Profile: c.Profile, Account: c.Account, CWD: c.CWD, Thread: c.Thread}
	var target api.ReviewTarget
	var controls managedworker.Response
	if pane, ok := g.sessions.RecordedConversationPane(owner); ok {
		target, controls, err = g.scheduledTarget(ctx, pane, scope)
	}
	if err != nil || target.Thread == "" {
		source, err := g.sessions.ExactReopenBirth(ctx, current)
		if err != nil {
			return err
		}
		// Exact reopen verifies the native identity and original launch settings.
		// A later writer that also exited gets a distinct birth under the same arm.
		owner.Thread = c.Native
		request := api.AgentLaunchRequest{SessionProtocol: api.ManagedSessionProtocol, Conversation: &owner, ResumeFrom: source}
		id := workflowID("usage reset visit", c.RequestID+"/"+source)
		target, controls, err = g.launchAutomationDestination(ctx, id, request, scope)
		if err != nil {
			return err
		}
	}
	if controls.State != "idle" || controls.Draft || controls.Lifecycle == nil || controls.Lifecycle.UsageLimit == nil {
		return nil
	}
	failure := controls.Lifecycle.UsageLimit
	if failure.NativeThread != c.Native || failure.RunID != c.RunID || failure.ResetsAt != c.ResetAt || failure.RequestID != c.RequestID || failure.RecoveryState != "armed" {
		return nil
	}
	for _, work := range controls.Work {
		if work.Kind == "workflow" {
			switch work.State {
			case "completed", "failed", "killed", "stopped":
			default:
				return nil
			}
		}
	}
	socket, err := g.resolveManagedActor(ctx, target)
	if err != nil {
		return err
	}
	reply, err := managedworker.Call(ctx, socket, managedworker.Request{
		Op: "usage-limit-due", SessionProtocol: api.ManagedSessionProtocol, Thread: target.Thread, Epoch: controls.Epoch, ID: c.RequestID,
	})
	if err != nil {
		return err
	}
	switch reply.State {
	case "held", "changed":
		return nil
	case "claimed", "applied", "unknown", "refused":
		if reply.ID == c.RequestID && reply.ActionID == failure.RetryID && api.ValidUUID(reply.ActionID) {
			return nil
		}
	}
	return review.ErrDeliveryUnknown
}
