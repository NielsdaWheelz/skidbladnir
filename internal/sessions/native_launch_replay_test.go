package sessions

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func TestStockCodexSettlesTerminalBirthWithoutReplayingItsTerminal(t *testing.T) {
	ctx := t.Context()
	manager := &Manager{recovery: workspaceRecovery{path: filepath.Join(t.TempDir(), "workspace.json")}}
	generation, native := api.NewUUID(), api.NewUUID()
	hash := strings.Repeat("b", 64)
	c := api.AgentConversation{Provider: "codex", Account: hash, Thread: api.NewUUID()}
	server := tmux.ServerIdentity{Epoch: "v1-" + strings.Repeat("a", 32), PID: "123", StartTime: "456"}
	target := api.Target{TmuxID: "$0", IdentityToken: server.SessionToken("$0"), PaneID: "%0"}
	receipt := api.AgentLaunchReceipt{Interface: api.LaunchNative, State: "created", LaunchID: generation, Target: &target,
		Open: &api.SessionOpen{Kind: "terminal", PaneID: target.PaneID, Generation: generation}}
	birth := agentBirth{Digest: hash, Provider: "Codex", Account: c.Account, Conversation: &c, ResumeThread: native,
		Receipt: receipt, Settings: &agentLaunchSettings{Profile: "work", CWD: "/project", CommandDigest: hash, NativeCodexImage: hash}}
	if err := manager.writeBirth(birth); err != nil {
		t.Fatal(err)
	}
	permit := LifecycleLaunchPermit{Generation: generation, Server: server, Conversation: &c, NativeThread: native}
	result, err := manager.ObserveLifecycleAgent(ctx, permit)
	binding := api.NewOwnedBinding(target, generation)
	if err != nil || result.Binding != binding || result.Receipt.State != "created" || result.CWD != birth.Settings.CWD {
		t.Fatalf("settling proved terminal creation after process loss = %+v, %v", result, err)
	}
	if result.Conversation != nil || result.NativeThread != "" || result.RecoveredNative != nil {
		t.Fatalf("terminal birth invented a verified conversation: %+v", result)
	}
	// Lifecycle can retain an ancillary terminal from a previous partial receipt.
	receipt.Terminal = &target
	visit := api.LifecycleLaunchReceipt{Phase: api.LaunchOpened, Target: &api.LiveTarget{Binding: binding}, Effects: &receipt}
	current := manager.PresentCodexOpen(ctx, c, visit)
	if current.Phase != api.LaunchUnresolved || current.Target != nil || current.Effects.State != "created" ||
		current.Effects.Target != nil || current.Effects.Open != nil || current.Effects.Terminal != nil || visit.Target == nil || receipt.Target == nil || receipt.Open == nil {
		t.Fatalf("projected %+v from %+v", current, visit)
	}
	direct, err := manager.AgentLaunch(ctx, generation)
	if err != nil || direct.State != "created" || direct.Target != nil || direct.Open != nil {
		t.Fatalf("agent receipt = %+v, %v", direct, err)
	}
	permit.NativeThread = api.NewUUID()
	if result, err := manager.ObserveLifecycleAgent(ctx, permit); err == nil || result.Binding != nil {
		t.Fatalf("different thread settled with the original proof: %+v", result)
	}
	birth.Settings.NativeCodexImage = ""
	if _, ok := birth.codexBirthBinding(); ok {
		t.Fatal("unbound legacy birth was accepted as an observed terminal")
	}
}
