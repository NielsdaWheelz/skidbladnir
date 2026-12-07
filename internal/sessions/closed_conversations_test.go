package sessions

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
)

func TestClosedManagedChatKeepsItsGroup(t *testing.T) {
	dir := t.TempDir()
	manager := Manager{recovery: workspaceRecovery{path: filepath.Join(dir, "checkpoint")}}
	c := api.AgentConversation{Thread: api.NewUUID(), Provider: "Codex", Account: strings.Repeat("a", 64)}
	target := &api.Target{ConversationID: c.Thread}
	id := api.NewUUID()
	writer := agentWriter{Conversation: c, Boot: "previous boot", LaunchID: id, Target: target, Socket: managedworker.SocketPath(dir, make([]byte, 16))}
	if err := manager.writeWriter(writer); err != nil {
		t.Fatal(err)
	}
	birth := agentBirth{Conversation: &c, Provider: c.Provider, Account: c.Account, Digest: strings.Repeat("b", 64),
		Settings: &agentLaunchSettings{Profile: "work", CWD: "/project", Group: "solid", CommandDigest: strings.Repeat("c", 64)},
		Receipt:  api.AgentLaunchReceipt{Interface: api.LaunchManaged, State: "created", LaunchID: id, Target: target}}
	if err := manager.writeBirth(birth); err != nil {
		t.Fatal(err)
	}
	if got := manager.savedConversationGroup(c); got == nil || *got != "solid" {
		t.Fatalf("group after reopening records: %v", got)
	}
	birth.Settings.Group = ""
	if err := manager.writeBirth(birth); err != nil {
		t.Fatal(err)
	}
	if got := manager.savedConversationGroup(c); got == nil || *got != "" {
		t.Fatalf("missing explicit unassigned membership: %v", got)
	}
	c.Account = strings.Repeat("d", 64)
	if manager.savedConversationGroup(c) != nil {
		t.Fatal("group crossed account boundary")
	}
}
