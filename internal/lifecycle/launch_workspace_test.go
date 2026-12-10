package lifecycle

import (
	"context"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

type workspaceRuntime struct {
	LaunchRuntime
	cwd string
}

func (*workspaceRuntime) PrepareLifecycleAgent(_ context.Context, _ api.StoreIncarnation, generation string, _ api.AgentLaunchRequest, _, _ bool) (sessions.LifecycleLaunchPermit, error) {
	server := tmux.ServerIdentity{Epoch: "v1-" + strings.Repeat("a", 32), PID: "1", StartTime: "2"}
	return sessions.LifecycleLaunchPermit{Generation: generation, Server: server}, nil
}

func (r *workspaceRuntime) CreateLifecycleAgent(_ context.Context, p sessions.LifecycleLaunchPermit, _ api.AgentLaunchRequest, _ group.Label) (sessions.LifecycleAgentResult, error) {
	target := api.Target{TmuxID: "$0", IdentityToken: p.Server.SessionToken("$0"), PaneID: "%0"}
	return sessions.LifecycleAgentResult{
		Receipt: api.AgentLaunchReceipt{LaunchID: p.Generation, Interface: api.LaunchNative, State: "created", Target: &target,
			Open: &api.SessionOpen{Kind: "terminal", Generation: p.Generation, PaneID: target.PaneID}},
		Binding: api.NewOwnedBinding(target, p.Generation), CWD: r.cwd,
	}, nil
}

func TestNativeLaunchUsesHostWorkspace(t *testing.T) {
	for name, cwd := range map[string]string{"resolved": "/destination/home", "unavailable": ""} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			store, err := Create(ctx, t.TempDir(), "mh-"+strings.Repeat("a", 32), "d-"+strings.Repeat("b", 32), api.NewUUID())
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			if err := store.SetGate(ctx, false); err != nil {
				t.Fatal(err)
			}
			service := LaunchService{Store: store, Runtime: &workspaceRuntime{cwd: cwd}}
			key := api.OperationKey{Incarnation: store.Incarnation(), ID: api.NewUUID()}
			command := api.AgentCreate{Options: api.AgentLaunchRequest{CWD: "~", Profile: "work", EnrollmentScope: api.EnrollmentScope(strings.Repeat("b", 64)), LaunchProtocol: api.AgentLaunchProtocol, Interface: api.LaunchNative}}
			opened, err := service.Put(ctx, "owner", "", key, command, nil)
			if err != nil || opened.Phase != api.LaunchOpened || opened.Target == nil {
				t.Fatalf("opened %+v, %v", opened, err)
			}
			_, rows, err := store.ReadCurrent(ctx)
			if err != nil || len(rows) != 1 || rows[0].Workspace != cwd || rows[0].State.Kind != "open" ||
				rows[0].State.Readiness != api.RecoveryCannotOpen || rows[0].State.Target == nil || *rows[0].State.Target != *opened.Target {
				t.Fatalf("current rows %+v, %v", rows, err)
			}
			var saved string
			if err := store.db.QueryRowContext(ctx, "SELECT cwd FROM recovery_session WHERE instance=?", opened.Target.Address.Instance).Scan(&saved); err != nil || saved != cwd {
				t.Fatalf("recovery cwd %q, want %q: %v", saved, cwd, err)
			}
		})
	}
}
