package gateway

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/hostconfig"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

type parentTestRuntime struct{ lifecycle.LaunchRuntime }

func (parentTestRuntime) PrepareLifecycleAgent(_ context.Context, _ api.StoreIncarnation, generation string, _ api.AgentLaunchRequest, _, _ bool) (sessions.LifecycleLaunchPermit, error) {
	return sessions.LifecycleLaunchPermit{Generation: generation}, nil
}

func (parentTestRuntime) CreateLifecycleAgent(_ context.Context, p sessions.LifecycleLaunchPermit, _ api.AgentLaunchRequest, _ group.Label) (sessions.LifecycleAgentResult, error) {
	return sessions.LifecycleAgentResult{
		Binding: api.ManagedBinding{Conversation: api.NewUUID(), Account: api.BoundSubscriber(strings.Repeat("a", 64)), Epoch: api.NewUUID()},
		Receipt: api.AgentLaunchReceipt{LaunchID: p.Generation, Interface: api.LaunchManaged, State: "created"},
	}, nil
}

func TestReparentThroughAdvertisedHub(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	config := filepath.Join(dir, "config.yaml")
	must(os.WriteFile(config, []byte(hostconfig.DefaultYAML), 0600))
	f, err := fleet.Open(fleet.Options{Directory: dir, ConfigPath: config, HandlePath: filepath.Join(dir, "machine"), ObserverPath: filepath.Join(dir, "observer"), Name: "hub", Home: dir, LoginShell: "/bin/bash"})
	must(err)
	defer f.Close()
	local, _ := f.Watch()
	store, err := lifecycle.Create(ctx, dir, local.Machine, local.DeviceID, local.LifecycleGeneration)
	must(err)
	defer store.Close()
	must(store.SetGate(ctx, false))

	host, err := machine.Parse(local.Machine)
	must(err)
	dirs, err := workdir.New(dir, "")
	must(err)
	manager, err := sessions.New(sessions.Config{Machine: host, Workdir: dirs, TmuxPath: "/bin/false", SocketName: "parent", CheckpointPath: filepath.Join(dir, "workspace.json")})
	must(err)
	g := New(ctx, Config{Fleet: f, Machine: host, Lifecycle: store, Sessions: manager, StateDir: dir, Logger: slog.Default()})
	server := httptest.NewServer(g)
	defer server.Close()
	desktop := fleet.Local{Hub: local.Hub, FleetID: local.FleetID, Members: local.Members, Bearer: local.Bearer,
		Machines: []fleet.Machine{{Machine: local.Hub, Name: "hub", Origin: server.URL}}}
	var advertised api.LaunchHostCapabilities
	must(fleet.Call(ctx, desktop.Target(local.Hub), http.MethodGet, "/v2/capabilities", nil, &advertised))
	if advertised.Checkout != api.CheckoutProtocol || advertised.ManagedOrchestration != api.ManagedOrchestrationProtocol {
		t.Fatalf("missing advertised protocols: %+v", advertised)
	}
	client := fleetclient.New(t.TempDir(), desktop)
	hub, fleetID, err := client.ReparentAuthority(ctx)
	must(err)

	launch := lifecycle.LaunchService{Store: store, Runtime: parentTestRuntime{}}
	born := func() api.ParentBinding {
		t.Helper()
		key := api.OperationKey{Incarnation: hub.StoreIncarnation, ID: api.NewUUID()}
		r, err := launch.Put(ctx, local.DeviceID, "", key, api.AgentCreate{Options: api.AgentLaunchRequest{LaunchProtocol: api.AgentLaunchProtocol, Interface: api.LaunchManaged, SessionProtocol: api.ManagedSessionProtocol}}, nil)
		must(err)
		if r.Target == nil {
			t.Fatalf("launch: %+v", r)
		}
		b, err := client.ReadLifecycleParent(ctx, *r.Target)
		must(err)
		return b
	}
	child, parent := born(), born()
	move := api.ReparentRequest{Hub: hub, Fleet: fleetID, Expected: child, Next: &parent.Child}
	key := api.OperationKey{Incarnation: hub.StoreIncarnation, ID: api.NewUUID()}
	receipt, err := client.LifecycleReparent(ctx, hub, key, move)
	must(err)
	if receipt.Phase != "done" || receipt.Historical {
		t.Fatalf("parent move: %+v", receipt)
	}
	after, err := client.ReadLifecycleParent(ctx, child.Child.Target)
	must(err)
	if after.Parent == nil || *after.Parent != parent.Child {
		t.Fatalf("stored parent: %v, want %v", after.Parent, parent.Child)
	}
}
