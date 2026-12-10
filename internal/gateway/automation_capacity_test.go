package gateway

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/automation"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
)

func TestPendingScheduleRetriesTheSameOccurrence(t *testing.T) {
	ctx, dir, now := t.Context(), t.TempDir(), time.Now()
	store, err := lifecycle.Create(ctx, dir, "mh-"+strings.Repeat("a", 32), "d-"+strings.Repeat("b", 32), api.NewUUID())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	g := Gateway{lifecycle: store, schedules: automation.New(dir, store.Incarnation())}
	scope := automation.Scope{Thread: api.NewUUID()}
	action := api.ReviewAction{Operation: "schedule.create", TargetID: scope.Thread,
		Arguments: api.ReviewArguments{"title": []byte(`"check"`), "prompt": []byte(`"check"`), "everyMinutes": []byte("1")}}
	schedule, _, err := g.schedules.Apply(scope, false, api.NewUUID(), "create", action, now)
	if err != nil {
		t.Fatal(err)
	}
	_, task, err := g.schedules.Apply(scope, false, api.NewUUID(), "run", api.ReviewAction{Operation: "schedule.run", TargetID: schedule.NativeID}, now)
	if err != nil || task == nil {
		t.Fatalf("start: %+v, %v", task, err)
	}
	pending := func(_ context.Context, key api.OperationKey, _ api.CreateCommand) (api.LifecycleLaunchReceipt, error) {
		return api.LifecycleLaunchReceipt{Operation: key, Phase: api.LaunchDispatching}, nil
	}
	_, _, err = g.launchScheduledDestination(ctx, task.Launch, api.AgentCreate{}, scope, pending)
	if !errors.Is(err, errScheduleLaunchPending) {
		t.Fatalf("pending launch: %v", err)
	}
	if err := g.schedules.Hold(*task, err.Error(), now); err != nil {
		t.Fatal(err)
	}
	// Reopen the persisted timer as a new gateway would.
	g.schedules = automation.New(dir, store.Incarnation())
	next, wait, _, err := g.schedules.Next(now)
	if err != nil || next != nil || wait != 3*time.Second {
		t.Fatalf("next: %+v, %s, %v", next, wait, err)
	}
	next, _, _, err = g.schedules.Next(now.Add(wait))
	if err != nil || next == nil {
		t.Fatalf("due: %+v, %v", next, err)
	}
	retry, err := g.schedules.BeginDue(*next, now.Add(wait), nil)
	if err != nil || retry == nil || retry.Launch != task.Launch || retry.InputID != task.InputID || retry.Count != task.Count {
		t.Fatalf("retry changed occurrence %+v to %+v, %v", task, retry, err)
	}
}
