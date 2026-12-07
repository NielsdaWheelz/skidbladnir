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
	if receipt, ok := claims.ManagedCloses[closeID]; ok {
		if receipt.Expected != expected {
			return ErrTerminalTargetChanged
		}
		if receipt.Closed {
			return nil
		}
		return ErrManagedCloseBlocked
	}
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
	// Upgrade an interrupted prior gateway's fence. That gateway also wrote
	// the retirement attempt before it could signal a provider.
	var attempt retirementAttempt
	if claims.Fence.Dispatching {
		attempt, err = manager.readRetirement(held.LaunchID)
		switch {
		case err == nil:
			if !attempt.targets(held) || claims.Fence.RetirementID != "" && claims.Fence.RetirementID != attempt.Receipt.ID {
				return ErrSessionDeleteUnknown
			}
		case !errors.Is(err, os.ErrNotExist), claims.Fence.RetirementID != "":
			return ErrSessionDeleteUnknown
		}
	}
	if attempt.Receipt.ID == "" {
		if _, err := manager.detachedWriter(ctx, held, held.LaunchID); err != nil {
			return ErrTerminalTargetChanged
		}
		status, err := managedworker.CallWriter(ctx, held.Socket, held.PID, held.Start, managedworker.Request{Op: "session-retire-status"})
		if err != nil || status.Thread != thread || !api.ValidUUID(status.Epoch) {
			return ErrManagedCloseUnconfirmed
		}
		if status.State == "blocked" {
			return manager.finishManagedClose(branches, claims, held, expected, false)
		}
		if status.State != "ready" {
			return ErrManagedCloseUnconfirmed
		}
		attempt, err = manager.prepareRetirement(RetirementEntry{Thread: thread, Epoch: status.Epoch, writer: held})
		if err != nil {
			return errors.Join(ErrSessionDeleteUnknown, err)
		}
	}
	if claims.Fence.RetirementID == "" {
		claims.Fence.RetirementID, claims.Fence.Dispatching = attempt.Receipt.ID, true
		if err := manager.saveBranches(branches); err != nil {
			return err
		}
	}
	dispatch, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := manager.driveRetirement(dispatch, attempt); err != nil {
		if errors.Is(err, errRetireRefused) {
			return manager.finishManagedClose(branches, claims, held, expected, false)
		}
		return errors.Join(ErrSessionDeleteUnknown, err)
	}
	if err := manager.writeClosedWriter(held); err != nil {
		return errors.Join(ErrSessionDeleteUnknown, err)
	}
	return manager.finishManagedClose(branches, claims, held, expected, true)
}

func (manager *Manager) finishManagedClose(store branchStore, claims *branchClaims, held agentWriter, expected api.PeerForeground, closed bool) error {
	if claims.ManagedCloses == nil {
		claims.ManagedCloses = make(map[string]managedCloseReceipt)
	}
	claims.ManagedCloses[claims.Fence.ID] = managedCloseReceipt{WriterID: held.LaunchID, Expected: expected, Closed: closed}
	claims.Fence = nil
	if err := manager.saveBranches(store); err != nil {
		return errors.Join(ErrSessionDeleteUnknown, err)
	}
	if !closed {
		return ErrManagedCloseBlocked
	}
	return nil
}

// A parent may remove its registration only while this visit's last writer
// is still the exact generation that completed a confirmed close.
func (manager *Manager) closedManagedOccupant(ctx context.Context, thread string, claims *branchClaims) bool {
	if len(claims.ManagedCloses) == 0 || claims.Fence != nil || claims.pending() || claims.Unresolved || len(claims.Children) != 0 {
		return false
	}
	owner, err := manager.CurrentConversation(ctx, thread)
	if err != nil {
		return false
	}
	held, err := manager.readWriter(api.AgentConversation{Provider: owner.Provider, Account: owner.Account, Thread: thread})
	if err != nil || held.Target == nil || held.Target.ConversationID != thread {
		return false
	}
	expected := api.PeerForeground{Provider: owner.Provider, PID: int64(held.PID), StartIdentity: string(held.Start)}
	for _, receipt := range claims.ManagedCloses {
		if receipt.Closed && receipt.WriterID == held.LaunchID && receipt.Expected == expected {
			boot, err := processinfo.BootIdentity()
			return err == nil && manager.previousWriterExited(held, boot)
		}
	}
	return false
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
