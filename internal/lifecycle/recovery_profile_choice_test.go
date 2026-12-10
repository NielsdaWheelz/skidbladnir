package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// A legacy slot may use today's profile only through the owner's explicit
// choice. The permit must not attest to the predecessor's access settings.
type nativeProfileChoice struct {
	LaunchRuntime
	server tmux.ServerIdentity
}

func (p nativeProfileChoice) PrepareLifecycleAgent(_ context.Context, _ api.StoreIncarnation, generation string, r api.AgentLaunchRequest, background, aside bool) (sessions.LifecycleLaunchPermit, error) {
	if r.Profile != "work" || r.CWD != "/work" || r.Interface != api.LaunchNative || r.Conversation == nil || r.ExpectedAccount != r.Conversation.Account || background || aside {
		return sessions.LifecycleLaunchPermit{}, errors.New("unexpected native profile selection")
	}
	return sessions.LifecycleLaunchPermit{Generation: generation, Conversation: r.Conversation, NativeThread: r.Conversation.Thread, Server: p.server}, nil
}

func TestLostNativeSlotRequiresExplicitProfileChoice(t *testing.T) {
	ctx := t.Context()
	store, node := familySurveyOwner(t, "a")
	server := tmux.ServerIdentity{Epoch: "v1-" + strings.Repeat("a", 32), PID: "42", StartTime: "84"}
	dest := tmux.RecoveryDestination{Server: server, Session: "$1", Window: "@1", Pane: "%1", Serial: "1", Nonce: api.NewUUID()}
	raw, err := json.Marshal(dest)
	if err != nil {
		t.Fatal(err)
	}
	account := strings.Repeat("b", 64)
	saved := api.SavedAddress{Host: store.host, Enrollment: store.enrollment, Conversation: api.AgentConversation{Provider: "Codex", Account: account, Thread: api.NewUUID()}}
	if _, err = store.db.Exec("UPDATE instance SET phase='ended',exit_proof='workspace_source_exited/test' WHERE id=?", node.Live.Address.Instance); err != nil {
		t.Fatal(err)
	}
	if _, err = store.db.Exec(`UPDATE recovery_session SET kind='native', provider='Codex',profile='work',account=?,
		reason='title_unverified', host_boot=?,native_pid=42,native_start='84',destination=? WHERE id=?`, account, api.NewUUID(), string(raw), node.SessionID); err != nil {
		t.Fatal(err)
	}
	_, rows, err := store.ReadCurrent(ctx)
	if err != nil || len(rows) != 1 || rows[0].State.Kind != "choose" || rows[0].State.Reason != "choose_reopen_settings" {
		t.Fatalf("lost slot: %+v %v", rows, err)
	}
	ref := rows[0].Slot
	key := api.OperationKey{Incarnation: store.incarnation, ID: api.NewUUID()}
	generation := api.NewUUID()
	svc := LaunchService{Store: store, Runtime: nativeProfileChoice{server: server}}
	cmd := api.ResolveRecoveryCreate{SessionID: ref.SessionID, ExpectedRevision: ref.Revision, Saved: saved}
	if _, _, _, err := svc.prepareRecoveryChoice(ctx, key, generation, cmd, false, nil); !errors.Is(err, errRecoverySettings) {
		t.Fatalf("implicit settings: %v", err)
	}
	cmd.UseProfileSettings = true
	if _, _, _, err := svc.prepareRecoveryChoice(ctx, key, generation, cmd, true, nil); err == nil {
		t.Fatal("automatic use of profile defaults")
	}
	_, permit, _, err := svc.prepareRecoveryChoice(ctx, key, generation, cmd, false, nil)
	if err != nil || permit.Destination == nil || *permit.Destination != dest || permit.RecoverySettings != nil {
		t.Fatalf("manual choice: %+v %v", permit, err)
	}
}
