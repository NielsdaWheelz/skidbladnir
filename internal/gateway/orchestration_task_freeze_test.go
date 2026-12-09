package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
)

func TestActiveTaskStopRequestsFrozenMembership(t *testing.T) {
	dir := t.TempDir()
	local, _ := machine.Parse("mh-" + strings.Repeat("1", 32))
	enrollment := "d-" + strings.Repeat("2", 32)
	store, err := lifecycle.Bootstrap(t.Context(), dir, local.String(), enrollment, api.NewUUID())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	address := api.SavedAddress{Host: local.String(), Enrollment: enrollment, Conversation: api.ReviewConversation{Thread: api.NewUUID(), Provider: "Codex", Account: "test"}}
	id := api.NewUUID()
	task := api.TaskSubject(address, api.OperationKey{ID: id, Incarnation: store.Incarnation()})
	remote := address
	remote.Host = "mh-" + strings.Repeat("3", 32)
	remote.Enrollment = "d-" + strings.Repeat("4", 32)
	remote.Conversation.Thread = id
	input := api.InputSubject(remote, api.OperationKey{ID: api.WorkflowID("delegated input", id), Incarnation: api.StoreIncarnation(api.NewUUID())})
	key := api.OperationKey{ID: api.NewUUID(), Incarnation: store.Incarnation()}
	var loseReply, hold atomic.Bool
	var submissions, observations atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			binding := api.OrchestrationBinding{Conversation: remote, AcceptedItem: "original", ReceivingTurn: "turn", WriterEpoch: api.NewUUID()}
			writeJSON(w, 200, api.PendingWait(input, api.InputProgress(api.AcceptedAdmission(binding))), nil)
		default:
			if r.URL.Path != api.AgentDelegationsPath+id+"/completion" {
				t.Errorf("unexpected path %s", r.URL.Path)
			}
			var command taskCompletionRead
			if err := json.NewDecoder(r.Body).Decode(&command); err != nil || command.Freeze == nil || !task.Matches(command.Task) {
				t.Errorf("unqualified freeze request: %v", err)
				return
			}
			if command.ObserveFreeze {
				observations.Add(1)
				if hold.Load() {
					writeJSON(w, 200, taskFreezeResult{Task: task, Key: *command.Freeze, Receipt: api.UnresolvedStop(*command.Freeze, "task_stop_effect_unconfirmed")}, nil)
					return
				}
			} else {
				submissions.Add(1)
				path := filepath.Join(dir, "orchestration-stop-intents", command.Freeze.String()+".json")
				raw, err := os.ReadFile(path)
				var plan struct {
					TaskInput api.OrchestrationSubject
				}
				if err != nil || json.Unmarshal(raw, &plan) != nil || !plan.TaskInput.Matches(input) {
					t.Errorf("remote contact without the task input in the durable stop intent: %v", err)
				}
				if hold.Load() {
					close(started)
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
			}
			if loseReply.Load() && !command.ObserveFreeze {
				http.Error(w, "reply lost", http.StatusBadGateway)
				return
			}
			writeJSON(w, 200, taskFreezeResult{Task: task, Key: *command.Freeze, Receipt: api.PartialStop([]api.OrchestrationMemberStop{{Scope: api.StopInput(input), Receipt: api.RefusedStop("exclusive_input_stop_unqualified", nil)}})}, nil)
		}
	}))
	defer server.Close()
	peers := fleet.Local{Machines: []fleet.Machine{{Machine: remote.Host, Name: "remote", Origin: server.URL}}, Members: []fleet.Member{{Machine: remote.Host, Kind: "computer", DeviceID: remote.Enrollment}}}
	g := &Gateway{stateDir: dir, machine: local, lifecycle: store, peers: fleetclient.New(dir, peers)}
	record := api.AgentDelegation{ID: id, State: "running", InputID: input.Key().ID, TaskRef: &task, FirstInput: &input, AgentDelegationRequest: api.AgentDelegationRequest{Machine: remote.Host}}
	if err := g.saveDelegation(record); err != nil {
		t.Fatal(err)
	}
	scope := api.StopTask(task)
	body, err := json.Marshal(scope)
	if err != nil {
		t.Fatal(err)
	}
	attempt := func(gateway *Gateway, operation api.OperationKey, body []byte) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPut, "/", bytes.NewReader(body))
		r.SetPathValue("op", operation.String())
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		gateway.stopOrchestration(&trackedResponseWriter{ResponseWriter: w, requestLimit: 8192}, r)
		return w
	}
	read := func(w *httptest.ResponseRecorder) api.OrchestrationStop {
		t.Helper()
		var out api.OrchestrationStop
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != 200 {
			t.Fatalf("stop failed: %d %s (%v)", w.Code, w.Body.Bytes(), err)
		}
		return out
	}
	stop := func(gateway *Gateway) api.OrchestrationStop { return read(attempt(gateway, key, body)) }
	if stopped := stop(g); len(stopped.Partial()) != 1 {
		t.Fatalf("active task lost per-member disposition: %s", stopped.Kind())
	}
	loseReply.Store(true)
	key.ID = api.NewUUID()
	if stopped := stop(g); stopped.Kind() != "unresolved" {
		t.Fatal("lost reply claimed custody", stopped.Kind())
	}
	reopened := &Gateway{stateDir: dir, machine: local, lifecycle: store, peers: g.peers}
	if stopped := stop(reopened); len(stopped.Partial()) != 1 || submissions.Load() != 2 || observations.Load() != 1 {
		t.Fatal("recovery submitted a new stop", stopped.Kind(), submissions.Load(), observations.Load())
	}
	if stopped := stop(reopened); len(stopped.Partial()) != 1 || observations.Load() != 1 {
		t.Fatal("proven member disposition was not retained", stopped.Kind(), observations.Load())
	}

	key.ID = api.NewUUID()
	ref, _ := scope.Ref()
	path := filepath.Join(dir, "orchestration-stop-intents", key.String()+".json")
	intent, _, err := g.claimStop(path, ref)
	if err != nil {
		t.Fatal(err)
	}
	if stopped := stop(reopened); stopped.Kind() != "unresolved" || observations.Load() != 1 {
		t.Fatal("scope-only recovery reached the effect owner", stopped.Kind())
	}
	intent.TaskInput = &input
	if err := saveStop(path, intent); err != nil {
		t.Fatal(err)
	}
	hold.Store(true)
	if stopped := stop(reopened); stopped.Kind() != "unresolved" || observations.Load() != 2 || submissions.Load() != 2 {
		t.Fatal("pre-contact recovery requested a freeze", stopped.Kind())
	}
	changed := record
	changed.Machine = local.String()
	if err := g.saveDelegation(changed); err != nil {
		t.Fatal(err)
	}
	if w := attempt(reopened, key, body); w.Code != http.StatusConflict || observations.Load() != 2 {
		t.Fatal("recovery moved to a changed execution host", w.Code, w.Body.String())
	}
	if err := g.saveDelegation(record); err != nil {
		t.Fatal(err)
	}

	key.ID = api.NewUUID()
	loseReply.Store(false)
	first := make(chan *httptest.ResponseRecorder, 1)
	go func(operation api.OperationKey) { first <- attempt(g, operation, body) }(key)
	defer func() {
		if hold.Load() {
			close(release)
		}
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("first freeze never contacted the effect owner")
	}
	if stopped := stop(g); stopped.Kind() != "unresolved" || observations.Load() != 3 || submissions.Load() != 3 {
		t.Fatal("concurrent replay requested another freeze", stopped.Kind())
	}
	other, err := json.Marshal(api.StopTurn(api.OrchestrationTurn{Conversation: address, WriterEpoch: api.NewUUID(), ReceivingTurn: "unrelated"}))
	if err != nil {
		t.Fatal(err)
	}
	if w := attempt(g, key, other); w.Code != http.StatusConflict {
		t.Fatal("concurrent replay changed the stop scope", w.Code, w.Body.String())
	}
	hold.Store(false)
	close(release)
	if stopped := read(<-first); len(stopped.Partial()) != 1 {
		t.Fatal("first freeze lost its authoritative result", stopped.Kind())
	}
	if stopped := stop(reopened); len(stopped.Partial()) != 1 || observations.Load() != 3 || submissions.Load() != 3 {
		t.Fatal("concurrent recovery did not retain the member result", stopped.Kind())
	}
}
