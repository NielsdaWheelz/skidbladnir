package sessions

import (
	"context"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
)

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
