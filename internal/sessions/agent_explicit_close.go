package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
)

// Record explicit closure only for writers bound to this exact terminal lifetime.
// The app owns the decision about which closed conversations still have history.
func (manager *Manager) recordClosedWriters(input KillInput) error {
	state := filepath.Dir(manager.recovery.path)
	directory := filepath.Join(state, "agent-writers")
	files, err := os.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, file := range files {
		if filepath.Ext(file.Name()) != ".json" {
			continue
		}
		data, err := privatefile.Read(filepath.Join(directory, file.Name()), 1<<16)
		if err != nil {
			return err
		}
		var held agentWriter
		if err := json.Unmarshal(data, &held); err != nil {
			return err
		}
		if held.Target == nil || held.Target.TmuxID != input.TmuxID || held.Target.IdentityToken != input.IdentityToken {
			continue
		}
		if err := manager.writeClosedWriter(held); err != nil {
			return err
		}
	}
	return nil
}

func (manager *Manager) writeClosedWriter(held agentWriter) error {
	state := filepath.Dir(manager.recovery.path)
	if _, err := managedworker.SocketKey(state, held.Socket); err != nil {
		return err
	}
	path := filepath.Join(managedworker.ResultDirectory(state), "managed-"+filepath.Base(held.Socket)+".closed")
	return privatefile.WriteFile(path, []byte(held.Conversation.Thread))
}

// CloseManaged settles an idle writer and releases the prepared close only
// after its exact process and lease have exited.
func (manager *Manager) CloseManaged(ctx context.Context, thread, closeID string, expected api.PeerForeground) error {
	if err := manager.acquire(ctx); err != nil {
		return err
	}
	defer manager.release()

	branches, err := manager.readBranches()
	if err != nil {
		return err
	}
	claims := branches.claims(thread)
	if claims.Unresolved || claims.pending() || len(claims.Children) != 0 || claims.Fence == nil ||
		claims.Fence.Mode != "managed" || claims.Fence.ID != closeID || claims.Fence.PreCut {
		return branchChanged()
	}

	owner, err := manager.CurrentConversation(ctx, thread)
	if err != nil {
		return err
	}
	conversation := api.AgentConversation{Provider: owner.Provider, Account: owner.Account, Thread: thread}
	held, err := manager.readWriter(conversation)
	if err != nil || held.Target == nil || held.Target.ConversationID != thread || expected.Provider != owner.Provider ||
		expected.PID != int64(held.PID) || expected.StartIdentity != string(held.Start) {
		return ErrTerminalTargetChanged
	}
	if claims.Fence.Dispatching {
		attempt, err := manager.readRetirement(held.LaunchID)
		if err != nil {
			return ErrSessionDeleteUnknown
		}
		state, err := manager.retirementObservation(attempt)
		if err != nil || state != "retired" || !manager.previousWriterExited(held, held.Boot) {
			return ErrSessionDeleteUnknown
		}
	} else {
		live, err := manager.inspectConversation(ctx, conversation, held.Target, "", api.LaunchManaged)
		if err != nil || live == nil || live.Start != held.Start || live.Socket != held.Socket {
			return ErrTerminalTargetChanged
		}
		status, err := managedworker.Call(ctx, held.Socket, managedworker.Request{Op: "session-retire-status"})
		if err != nil || status.State != "ready" || status.Thread != thread || !api.ValidUUID(status.Epoch) {
			return ErrManagedCloseBlocked
		}
		claims.Fence.Dispatching = true
		if err := manager.saveBranches(branches); err != nil {
			return err
		}
		row := RetirementEntry{Thread: thread, Epoch: status.Epoch, writer: held}
		dispatch, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := manager.retireWorker(dispatch, row); err != nil {
			return errors.Join(ErrSessionDeleteUnknown, err)
		}
	}
	if err := manager.writeClosedWriter(held); err != nil {
		return errors.Join(ErrSessionDeleteUnknown, err)
	}
	claims.Fence, claims.Canceled = nil, nil
	if err := manager.saveBranches(branches); err != nil {
		return errors.Join(ErrSessionDeleteUnknown, err)
	}
	return nil
}

// Stop the exact writer while the confirmed branch fence and its pane still exist.
// Existing workers expose the same native stop through their ordinary restart action.
func (manager *Manager) stopClosingWriter(ctx context.Context, input KillInput, pane string) (agentWriter, error) {
	var none agentWriter
	session, err := manager.ResolveTerminal(ctx, TerminalTarget{TmuxID: input.TmuxID, IdentityToken: input.IdentityToken, PaneID: pane})
	if err != nil {
		return none, err
	}
	a := session.Agent
	expected := input.Managed
	if a == nil || a.WorkerSocket == "" || expected.Provider != a.Provider.String() || expected.PID != int64(a.PID) || expected.StartIdentity != string(a.StartIdentity) {
		return none, ErrTerminalTargetChanged
	}
	profile, ok := manager.Profile(a.Profile)
	if !ok {
		return none, ErrTerminalTargetChanged
	}
	account, err := agentruntime.AccountScope(profile)
	if err != nil {
		return none, err
	}
	controls, err := managedworker.Call(ctx, a.WorkerSocket, managedworker.Request{Op: "review-controls"})
	if err != nil || !api.ValidAgentThread(controls.Thread) || !api.ValidUUID(controls.Epoch) {
		return none, ErrManagedCloseBlocked
	}
	held, err := manager.readWriter(api.AgentConversation{Provider: expected.Provider, Account: account, Thread: controls.Thread})
	boot, bootErr := processinfo.BootIdentity()
	if err != nil || bootErr != nil || boot != held.Boot || held.Socket != a.WorkerSocket || held.PID != a.PID || held.Start != a.StartIdentity || held.Target == nil || held.Target.TmuxID != input.TmuxID || held.Target.IdentityToken != input.IdentityToken || held.Target.PaneID != pane {
		return none, ErrTerminalTargetChanged
	}
	owner, err := manager.CurrentConversation(ctx, controls.Thread)
	if err != nil || owner.Provider != expected.Provider || owner.Account != account || owner.Profile != string(a.Profile) {
		return none, ErrTerminalTargetChanged
	}
	id := controls.PreparedClose
	var target string
	if id == "" {
		for _, action := range controls.AvailableActions {
			if action.Operation == "session.restart" && action.Reason == "" {
				target = action.Target
				break
			}
		}
		if target == "" {
			return none, ErrManagedCloseBlocked
		}
		id = localLaunchID("explicit-close", input.CloseID+"\x00"+input.IdentityToken)
	} else if !api.ValidUUID(id) {
		return none, ErrManagedCloseUnconfirmed
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(id+"\x00"+controls.Thread+"\x00"+controls.Epoch+"\x00"+owner.Native)))
	read := managedworker.Request{Op: "review-receipt", ActionID: id, Thread: controls.Thread}
	req := read
	if target != "" {
		op := "review-action"
		if controls.CloseAfterStop {
			op = "session-close"
		}
		req = managedworker.Request{Op: op, SessionProtocol: api.ManagedSessionProtocol, ActionID: id, Thread: controls.Thread, Epoch: controls.Epoch, Digest: digest, Operation: "session.restart", TargetID: target}
	}
	receipt, err := managedworker.Call(ctx, held.Socket, req)
	if err != nil && target != "" && ctx.Err() == nil {
		// The stop can commit before its reply is lost. Read it without dispatching again.
		receipt, err = managedworker.Call(ctx, held.Socket, read)
	}
	if err != nil || receipt.ActionID != id || receipt.Digest != digest || receipt.Thread != controls.Thread || receipt.Epoch != controls.Epoch {
		return none, ErrManagedCloseUnconfirmed
	}
	if receipt.State == "applied" && receipt.NativeID == owner.Native {
		return held, nil
	}
	if receipt.State == "refused" || receipt.State == "invalid" {
		return none, ErrManagedCloseBlocked
	}
	return none, ErrManagedCloseUnconfirmed
}

func (manager *Manager) waitForWriterExit(ctx context.Context, held agentWriter, boot string) bool {
	tick := time.NewTicker(35 * time.Millisecond)
	defer tick.Stop()
	for !manager.previousWriterExited(held, boot) {
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
	}
	return true
}
