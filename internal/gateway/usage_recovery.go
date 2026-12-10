package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/automation"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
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
		prior, err := g.launches.PriorBirth(ctx, source)
		if err != nil {
			return err
		}
		key, err := g.launches.BackgroundKey(ctx, api.WorkflowID("usage reset visit", c.RequestID+"/"+source))
		if err != nil {
			return err
		}
		host := g.lifecycle.Capabilities()
		target, controls, err = g.launchScheduledDestination(ctx, key, api.ExactResumeCreate{
			Prior: prior, Expected: api.SavedAddress{Host: host.Host, Enrollment: host.Enrollment, Conversation: owner},
		}, scope, g.launches.RunBackground)
		if err != nil {
			return err
		}
	}
	if controls.State != "idle" || controls.Draft || controls.Lifecycle == nil || controls.Lifecycle.UsageLimit == nil {
		return nil
	}
	failure := controls.Lifecycle.UsageLimit
	if failure.NativeThread != c.Native || failure.RunID != c.RunID || failure.ResetsAt != c.ResetAt || failure.RequestID != c.RequestID || failure.RecoveryState != "armed" || !api.ValidUUID(failure.RetryID) {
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
	route := usageRetryRoute{Arm: c.RequestID, Retry: failure.RetryID, Run: c.RunID, Reset: c.ResetAt, Socket: socket, Target: target, Epoch: controls.Epoch}
	data, err := api.EncodeJSON(route)
	if err != nil {
		return err
	}
	path := g.usageRetryPath(route.Retry)
	if err := privatefile.WriteFile(path, data); err != nil {
		return err
	}
	receipt := route.receipt(data)
	reply, err := managedworker.Call(ctx, socket, managedworker.Request{
		Op: "usage-limit-due", SessionProtocol: api.ManagedSessionProtocol, Thread: target.Thread, Epoch: controls.Epoch, ID: c.RequestID, Digest: receipt.Digest,
	})
	if err != nil {
		return err
	}
	switch reply.State {
	case "held", "changed":
		return nil
	case "claimed", "applied", "unknown", "refused":
		if reply.ID == c.RequestID && workerReceiptMatches(receipt, reply) {
			return nil
		}
	}
	return review.ErrDeliveryUnknown
}

// An observation route contains no delivery state. Only the worker journal can
// answer whether this attempt was claimed, even if the gateway died mid-call.
type usageRetryRoute struct {
	Arm, Retry, Run, Reset, Socket, Epoch string
	Target                                api.ReviewTarget
}

func (g *Gateway) usageRetryPath(id string) string {
	return filepath.Join(g.stateDir, "usage-limit-retries", id+".json")
}

func (r usageRetryRoute) receipt(data []byte) api.ReviewReceipt {
	sum := sha256.Sum256(data)
	return api.ReviewReceipt{ActionID: r.Retry, Target: r.Target, Epoch: r.Epoch, Digest: hex.EncodeToString(sum[:])}
}

func (g *Gateway) observeUsageRetry(ctx context.Context, id string) (api.ReviewReceipt, error) {
	if !api.ValidUUID(id) {
		return api.ReviewReceipt{}, review.ErrInvalid
	}
	data, err := privatefile.Read(g.usageRetryPath(id), 16<<10)
	if errors.Is(err, os.ErrNotExist) {
		return api.ReviewReceipt{}, review.ErrMissing
	}
	if err != nil {
		return api.ReviewReceipt{}, err
	}
	var route usageRetryRoute
	if json.Unmarshal(data, &route) != nil || route.Retry != id || route.Target.Session.Machine != g.machine.String() || !api.ValidUUID(route.Arm) {
		return api.ReviewReceipt{}, review.ErrStale
	}
	if _, err := managedworker.SocketKey(g.stateDir, route.Socket); err != nil {
		return api.ReviewReceipt{}, err
	}
	arm, _, err := g.reviews.Input(route.Arm, false)
	if err != nil {
		return api.ReviewReceipt{}, err
	}
	if arm.Mode != "action" || arm.Socket != route.Socket || !scheduleScope(arm.Receipt.Target).Matches(scheduleScope(route.Target)) {
		return api.ReviewReceipt{}, review.ErrStale
	}
	receipt := route.receipt(data)
	// The journal is atomically replaced and survives the socket's departure.
	out, err := managedworker.DepartedReceipt(g.stateDir, route.Socket, id, route.Target.Thread)
	if err != nil {
		return api.ReviewReceipt{}, err
	}
	if out.State == "missing" {
		return api.ReviewReceipt{}, review.ErrMissing
	}
	if !workerReceiptMatches(receipt, out) {
		return api.ReviewReceipt{}, review.ErrStale
	}
	if out.State == "unknown" {
		read, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		live, err := managedworker.Call(read, route.Socket, managedworker.Request{Op: "review-receipt", ActionID: id, Thread: route.Target.Thread})
		if err == nil && workerReceiptMatches(receipt, live) {
			out = live
		}
	}
	setWorkerReceipt(&receipt, out)
	return receipt, nil
}
