package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
)

func TestOrchestrationWaitRereadsAfterLastWake(t *testing.T) {
	dir := t.TempDir()
	host, _ := machine.Parse("mh-" + strings.Repeat("a", 32))
	enrollment := "d-" + strings.Repeat("b", 32)
	store, err := lifecycle.Bootstrap(t.Context(), dir, host.String(), enrollment, api.NewUUID())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	address := api.SavedAddress{Host: host.String(), Enrollment: enrollment,
		Conversation: api.ReviewConversation{Provider: "Codex", Account: "test", Thread: api.NewUUID()}}
	subject := api.TaskSubject(address, api.OperationKey{Incarnation: store.Incarnation(), ID: api.NewUUID()})
	g := &Gateway{stateDir: dir, machine: host, lifecycle: store, live: make(map[*liveConnection]struct{}), closedDevices: make(map[string]bool)}
	task := api.AgentDelegation{ID: subject.Key().ID, State: "running", TaskRef: &subject}
	if err := g.saveDelegation(task); err != nil {
		t.Fatal(err)
	}
	saved, err := api.EncodeLifecycleReference(address)
	if err != nil {
		t.Fatal(err)
	}
	request := func(timeout string) *http.Request {
		r := httptest.NewRequest("GET", "/?timeoutMs="+timeout, nil)
		r.SetPathValue("conversation", saved)
		r.SetPathValue("kind", "task")
		r.SetPathValue("op", subject.Key().String())
		return r.WithContext(context.WithValue(r.Context(), deviceContextKey{}, enrollment))
	}
	zero := httptest.NewRecorder()
	g.observeOrchestration(zero, request("0"))
	var initial api.OrchestrationWait
	if err := json.Unmarshal(zero.Body.Bytes(), &initial); err != nil || initial.Kind() != "pending" {
		t.Fatalf("zero-budget sample: %s (%v)", initial.Kind(), err)
	}
	synctest.Test(t, func(t *testing.T) {
		w := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			g.observeOrchestration(w, request("200"))
			close(done)
		}()
		// The first sample is pending and the handler is parked at its last wake.
		synctest.Wait()
		task.State, task.Reason = "failed", "fixture failed"
		if err := g.saveDelegation(task); err != nil {
			t.Fatal(err)
		}
		<-done
		var got api.OrchestrationWait
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Kind() != "done" {
			t.Fatalf("final wake returned %s instead of the durable failure", got.Kind())
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	canceled := httptest.NewRecorder()
	g.observeOrchestration(canceled, request("200").WithContext(context.WithValue(ctx, deviceContextKey{}, enrollment)))
	if canceled.Body.Len() != 0 {
		t.Fatalf("canceled request returned %s", canceled.Body.String())
	}
}
