package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// Capture the committed ownership before any provider effect. Deliberately stop at dispatch.
type choiceTransferProbe struct {
	LaunchRuntime
	server     tmux.ServerIdentity
	selected   api.AgentConversation
	onDispatch func()
}

func (p *choiceTransferProbe) PrepareRecoveryAgent(_ context.Context, _ api.OperationKey, g string, mode api.LaunchMode, saved api.AgentConversation, _ string, _ sessions.RecoveryTitle, settings sessions.RecoveryLaunchSettings) (sessions.LifecycleLaunchPermit, api.AgentLaunchRequest, error) {
	if saved != p.selected || mode != api.LaunchNative {
		return sessions.LifecycleLaunchPermit{}, api.AgentLaunchRequest{}, errors.New("unexpected selection")
	}
	return sessions.LifecycleLaunchPermit{Generation: g, Server: p.server, Conversation: &saved, NativeThread: saved.Thread, RecoverySettings: &settings}, api.AgentLaunchRequest{Profile: settings.Profile, CWD: settings.CWD, Interface: mode}, nil
}
func (p *choiceTransferProbe) CreateLifecycleAgent(_ context.Context, permit sessions.LifecycleLaunchPermit, _ api.AgentLaunchRequest, _ group.Label) (sessions.LifecycleAgentResult, error) {
	p.onDispatch()
	return sessions.LifecycleAgentResult{Receipt: api.AgentLaunchReceipt{LaunchID: permit.Generation, State: "unknown", Reason: "test stops at dispatch"}}, nil
}
func TestCodexChoiceCannotReplaceExistingWriterClaim(t *testing.T) {
	ctx := t.Context()
	s, n := familySurveyOwner(t, "a")
	exec := func(q string, args ...any) {
		t.Helper()
		if _, e := s.db.Exec(q, args...); e != nil {
			t.Fatal(e)
		}
	}
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	account := strings.Repeat("b", 64)
	old := api.AgentConversation{Provider: "Codex", Account: account, Thread: api.NewUUID()}
	selected := old
	selected.Thread = api.NewUUID()
	server := tmux.ServerIdentity{Epoch: "v1-" + strings.Repeat("a", 32), PID: "42", StartTime: "84"}
	d := tmux.RecoveryDestination{Server: server, Session: "$1", Window: "@1", Pane: "%1", Nonce: api.NewUUID(), Serial: "1"}
	if !d.Valid() {
		t.Fatal(d)
	}
	raw, err := json.Marshal(d)
	must(err)
	exec("UPDATE meta SET gated=0")
	exec("UPDATE instance SET phase='ended',exit_proof='workspace_source_exited/test' WHERE id=?", n.Live.Address.Instance)
	exec(`UPDATE recovery_session SET kind='native',profile='work',provider='Codex',account=?,reason='title_missing',settings_data='{"profile":"work","cwd":"/work"}',destination=? WHERE id=?`, account, string(raw), n.SessionID)
	exec("INSERT INTO writer_claim(provider,account,conversation,native_thread,instance) VALUES('codex',?,?,?,?)", account, old.Thread, old.Thread, n.Live.Address.Instance)
	var rev int64
	must(s.db.QueryRow("SELECT revision FROM recovery_session WHERE id=?", n.SessionID).Scan(&rev))
	key := api.OperationKey{Incarnation: s.incarnation, ID: api.NewUUID()}
	cmd := api.ResolveRecoveryCreate{SessionID: n.SessionID, ExpectedRevision: rev, Saved: api.SavedAddress{Host: s.host, Enrollment: s.enrollment, Conversation: selected}}
	probe := &choiceTransferProbe{server: server, selected: selected, onDispatch: func() { t.Fatal("choice displaced a held writer") }}
	svc := LaunchService{Store: s, Runtime: probe}
	receipt, err := svc.Put(ctx, "owner", "", key, cmd, nil)
	must(err)
	if receipt.Phase != api.LaunchRefused {
		t.Fatal(receipt)
	}
	var id, thread string
	must(s.db.QueryRow("SELECT instance,conversation FROM writer_claim").Scan(&id, &thread))
	if id != string(n.Live.Address.Instance) || thread != old.Thread {
		t.Fatal("unproved writer lost custody")
	}
}
