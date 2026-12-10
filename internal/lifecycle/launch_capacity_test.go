package lifecycle

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
	"github.com/NielsdaWheelz/skidbladnir/internal/workload"
)

type capacityRuntime struct {
	LaunchRuntime
	start   workload.Start
	readErr error
	binding api.ManagedBinding
	creates int
}

func (*capacityRuntime) PrepareLifecycleAgent(_ context.Context, _ api.StoreIncarnation, generation string, _ api.AgentLaunchRequest, background, _ bool) (sessions.LifecycleLaunchPermit, error) {
	return sessions.LifecycleLaunchPermit{Generation: generation, Background: background}, nil
}

func (r *capacityRuntime) CreateLifecycleAgent(ctx context.Context, p sessions.LifecycleLaunchPermit, _ api.AgentLaunchRequest, _ group.Label) (sessions.LifecycleAgentResult, error) {
	r.creates++
	return r.ObserveLifecycleAgent(ctx, p)
}

func (r *capacityRuntime) ObserveLifecycleAgent(_ context.Context, p sessions.LifecycleLaunchPermit) (sessions.LifecycleAgentResult, error) {
	result := sessions.LifecycleAgentResult{Receipt: api.AgentLaunchReceipt{LaunchID: p.Generation, Interface: api.LaunchManaged, State: "unknown"}}
	if r.binding.Epoch != "" {
		result.Receipt.State, result.Binding, result.CWD = "created", r.binding, "/host/work"
	}
	return result, nil
}

func (r *capacityRuntime) ObserveWorkloadStart(context.Context, sessions.LifecycleLaunchPermit) (workload.Start, error) {
	return r.start, r.readErr
}

func TestAutomaticTerminalAnchorWaitsForAdmission(t *testing.T) {
	runtime := &capacityRuntime{}
	launch := LaunchService{Runtime: runtime}
	permit := sessions.LifecycleLaunchPermit{Generation: api.NewUUID(), Background: true, Server: tmux.ServerIdentity{Epoch: "v1-" + strings.Repeat("a", 32)}}
	effect := sessions.LifecycleAgentResult{Binding: api.OwnedBinding{Generation: permit.Generation}}
	for _, step := range []struct {
		start workload.Start
		wait  string
	}{
		{workload.Start{Missing: true, Registering: true}, "waiting for the workload to start"},
		{workload.Start{Queued: true}, "waiting for a workload slot"},
		{workload.Start{Entered: time.Now()}, ""},
		{workload.Start{Missing: true}, ""}, // previously unscoped terminal
	} {
		runtime.start = step.start
		if got := launch.workloadWait(t.Context(), permit, &effect); got != step.wait {
			t.Fatalf("%+v: got %q, want %q", step.start, got, step.wait)
		}
	}
}

func TestQueuedBackgroundLaunchSurvivesGatewayRestart(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	host, enrollment, generation := "mh-"+strings.Repeat("a", 32), "d-"+strings.Repeat("b", 32), api.NewUUID()
	store, err := Create(ctx, dir, host, enrollment, generation)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SetGate(ctx, false); err != nil {
		t.Fatal(err)
	}
	runtime := &capacityRuntime{start: workload.Start{Queued: true}}
	launch := LaunchService{Store: store, Runtime: runtime}
	key := api.OperationKey{Incarnation: store.Incarnation(), ID: api.NewUUID()}
	command := api.AgentCreate{Options: api.AgentLaunchRequest{CWD: "~", LaunchProtocol: api.AgentLaunchProtocol, Interface: api.LaunchManaged, SessionProtocol: api.ManagedSessionProtocol}}
	check := func(want api.LaunchPhase, reason string) api.LifecycleLaunchReceipt {
		t.Helper()
		r, err := launch.Put(ctx, backgroundLaunchOwner, "", key, command, nil)
		if err != nil || r.Operation != key || r.Phase != want || r.Reason != reason || runtime.creates != 1 {
			t.Fatalf("receipt %+v, creates %d, err %v", r, runtime.creates, err)
		}
		return r
	}
	check(api.LaunchDispatching, "waiting for a workload slot")
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(ctx, dir, host, enrollment, generation)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	launch.Store = store
	runtime.readErr = errors.New("user manager unavailable")
	check(api.LaunchDispatching, "waiting to confirm workload status")
	runtime.readErr = nil
	check(api.LaunchDispatching, "waiting for a workload slot")
	runtime.start = workload.Start{Entered: time.Now()}
	check(api.LaunchDispatching, "waiting for the provider to confirm the conversation")
	runtime.binding = api.ManagedBinding{Conversation: api.NewUUID(), Account: api.BoundSubscriber(strings.Repeat("a", 64)), Epoch: api.NewUUID()}
	if r := check(api.LaunchOpened, ""); r.Target == nil || r.Target.Binding != runtime.binding {
		t.Fatalf("lost admitted worker on %s: %+v", key, r)
	}
	_, rows, err := store.ReadCurrent(ctx)
	if err != nil || len(rows) != 1 || rows[0].Workspace != "/host/work" {
		t.Fatalf("workspace after restart: %+v, %v", rows, err)
	}
}
