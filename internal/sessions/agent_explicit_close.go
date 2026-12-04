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
		if _, err := managedworker.SocketKey(state, held.Socket); err != nil {
			return err
		}
		marker := filepath.Join(managedworker.ResultDirectory(state), "managed-"+filepath.Base(held.Socket)+".closed")
		if err := privatefile.WriteFile(marker, []byte(held.Conversation.Thread)); err != nil {
			return err
		}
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
	for _, action := range controls.AvailableActions {
		if action.Operation != "session.restart" || action.Target == "" || action.Reason != "" {
			continue
		}
		op := "review-action"
		if controls.CloseAfterStop {
			op = "session-close"
		}
		id := localLaunchID("explicit-close", input.CloseID+"\x00"+input.IdentityToken)
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(id+"\x00"+controls.Thread+"\x00"+controls.Epoch+"\x00"+action.Target)))
		receipt, err := managedworker.Call(ctx, held.Socket, managedworker.Request{Op: op, SessionProtocol: api.ManagedSessionProtocol, ActionID: id, Thread: controls.Thread, Epoch: controls.Epoch, Digest: digest, Operation: action.Operation, TargetID: action.Target})
		if err == nil && receipt.ActionID == id && receipt.Digest == digest && receipt.Thread == controls.Thread && receipt.Epoch == controls.Epoch && receipt.State == "applied" && api.ValidAgentThread(receipt.NativeID) {
			return held, nil
		}
		return none, ErrManagedCloseBlocked
	}
	return none, ErrManagedCloseBlocked
}

func (manager *Manager) waitForWriterExit(ctx context.Context, held agentWriter) bool {
	tick := time.NewTicker(35 * time.Millisecond)
	defer tick.Stop()
	for !manager.previousWriterExited(held, held.Boot) {
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
	}
	return true
}
