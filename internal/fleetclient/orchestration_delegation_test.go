package fleetclient

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
)

func TestManagedDelegationUsesScopedCaller(t *testing.T) {
	const account = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	address := api.SavedAddress{
		Host: "mh-" + strings.Repeat("a", 32), Enrollment: "d-" + strings.Repeat("a", 32),
		Conversation: api.AgentConversation{Provider: "Codex", Account: account, Thread: api.NewUUID()},
	}
	key := api.OperationKey{Incarnation: api.StoreIncarnation(api.NewUUID()), ID: api.NewUUID()}
	destination := api.SavedAddress{
		Host: "mh-" + strings.Repeat("b", 32), Enrollment: "d-" + strings.Repeat("b", 32),
		Conversation: api.AgentConversation{Provider: "Codex", Account: account, Thread: key.ID},
	}
	subject := api.TaskSubject(address, key)
	turn := api.OrchestrationTurn{Conversation: address, WriterEpoch: api.NewUUID(), ReceivingTurn: "running"}
	target := api.ReviewTarget{
		Session: api.SessionRef{Machine: address.Host, ConversationID: address.Conversation.Thread},
		Thread:  address.Conversation.Thread, Account: account, Profile: "work",
		Foreground: api.PeerForeground{Provider: "Codex", PID: 12, StartIdentity: "123"},
	}
	first := api.InputSubject(destination, api.OperationKey{Incarnation: key.Incarnation, ID: api.WorkflowID("delegated input", key.ID)})
	live := api.LiveTarget{
		Address: api.LiveAddress{Host: destination.Host, Enrollment: destination.Enrollment, Instance: api.InstanceID(api.NewUUID())},
		Binding: api.ManagedBinding{Conversation: destination.Conversation.Thread, Account: api.BoundSubscriber(account), Epoch: api.NewUUID()},
	}
	task := api.AgentDelegation{
		AgentDelegationRequest: api.AgentDelegationRequest{Parent: target, Machine: destination.Host},
		ID:                     key.ID, InputID: first.Key().ID, State: "running", TaskRef: &subject, ChildLive: &live, FirstInput: &first,
		Admission: &api.ChildAdmission{
			Parent: api.LiveTarget{
				Address: api.LiveAddress{Host: address.Host, Enrollment: address.Enrollment, Instance: api.InstanceID(api.NewUUID())},
				Binding: api.ManagedBinding{Conversation: address.Conversation.Thread, Account: api.BoundSubscriber(account), Epoch: turn.WriterEpoch},
			},
			ParentIncarnation: key.Incarnation, DestinationHost: destination.Host, DestinationEnrollment: destination.Enrollment,
			Launch: api.OperationKey{Incarnation: first.Key().Incarnation, ID: key.ID},
		},
	}
	taskPath := api.AgentDelegationsPath + key.ID
	for _, scenario := range []struct {
		name, root, failure            string
		observe, wrongChild, lostInput bool
		callerUnproved                 bool
	}{
		{name: "launch", root: turn.ReceivingTurn},
		{name: "turn changed", root: "successor", failure: "ParentNotActive"},
		{name: "child from wrong host", root: turn.ReceivingTurn, failure: "delegated_birth_unproved", wrongChild: true},
		{name: "lost first input receipt", root: turn.ReceivingTurn, lostInput: true},
		{name: "observe after turn", observe: true},
		{name: "observation unavailable", observe: true, failure: "unavailable"},
		{name: "sender turn unavailable", callerUnproved: true, failure: "ManagedCallerTurnUnproved"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			reply := task
			reply.InputAttempted = scenario.lostInput
			if scenario.wrongChild {
				wrong := live
				wrong.Address.Host = address.Host
				reply.ChildLive = &wrong
			}
			var mu sync.Mutex
			var calls []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				encode := func(value any) {
					if err := json.NewEncoder(w).Encode(value); err != nil {
						t.Errorf("fixture response: %v", err)
					}
				}
				path := r.URL.Path
				if strings.HasPrefix(path, "/v2/") &&
					(r.Header.Get(api.CurrentProtocolHeader) != api.CurrentProtocol ||
						r.Header.Get(api.ManagedOrchestrationHeader) != api.ManagedOrchestrationProtocol) {
					t.Error("request omitted a negotiated protocol")
				}
				if strings.HasPrefix(path, "/v2/orchestration/callers/") {
					path = "/callers"
				}
				calls = append(calls, r.Method+" "+path)
				switch r.Method + " " + path {
				case "GET /callers":
					if scenario.callerUnproved {
						w.WriteHeader(http.StatusServiceUnavailable)
						encode(api.Error{Code: "ManagedCallerTurnUnproved", Dispatch: "not_sent"})
						return
					}
					origin := api.OrchestrationSender{Address: address, Incarnation: key.Incarnation}
					if !scenario.observe {
						origin.Turn = &turn
					}
					encode(origin)
				case "GET /v2/capabilities":
					encode(api.LaunchHostCapabilities{HostCapabilities: api.HostCapabilities{
						Host: address.Host, Enrollment: address.Enrollment, StoreIncarnation: key.Incarnation,
						Protocol: api.LifecycleProtocol,
					}, CurrentProtocol: api.CurrentProtocol, ManagedOrchestration: api.ManagedOrchestrationProtocol})
				case "POST /v1/review-pages":
					var in api.ReviewPageRequest
					if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Conversation == nil || *in.Conversation != address.Conversation ||
						in.Target.ConversationID != address.Conversation.Thread || in.Epoch != turn.WriterEpoch {
						t.Errorf("unscoped parent read: %+v (%v)", in, err)
					}
					encode(ManagedView{Target: &target, Epoch: turn.WriterEpoch, CurrentRoot: scenario.root})
				case "PUT " + taskPath:
					var in api.AgentDelegationRequest
					if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Parent != target || in.Epoch != turn.WriterEpoch ||
						in.Run != turn.ReceivingTurn || in.Machine != destination.Host || in.Prompt != "brief" {
						t.Errorf("unscoped delegation: %+v (%v)", in, err)
					}
					encode(reply)
				case "GET " + taskPath:
					if scenario.failure == "" {
						encode(task)
					} else {
						w.WriteHeader(http.StatusServiceUnavailable)
						encode(api.Error{Code: "unavailable", Dispatch: "not_sent"})
					}
				default:
					t.Errorf("unexpected request: %s %s", r.Method, path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			client := New(t.TempDir(), fleet.Local{
				Machine: address.Host, LocalBearer: "caller-host-fixture",
				Machines: []fleet.Machine{
					{Machine: address.Host, Name: "parent"},
					{Machine: destination.Host, Name: "child"},
				},
				Members: []fleet.Member{{Kind: "computer", Machine: address.Host, DeviceID: address.Enrollment}},
			})
			client.self.Origin, client.peers[0].Origin = server.URL, server.URL
			var provisional api.OrchestrationSubject
			result := client.StartManagedDelegation(t.Context(), Request{
				Operation: "start", Machine: "child", Observe: scenario.observe, ID: key.String(), Text: " brief ",
			}, func(subject api.OrchestrationSubject) { provisional = subject })
			expected := []string{"GET /callers", "GET /v2/capabilities"}
			if scenario.callerUnproved {
				expected = expected[:1]
			} else if scenario.observe {
				expected = append(expected, "GET "+taskPath)
			} else {
				expected = append(expected, "POST /v1/review-pages")
				if scenario.failure == "" || scenario.wrongChild {
					expected = append(expected, "PUT "+taskPath)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(calls, expected) {
				t.Fatalf("calls = %v, want %v (%v)", calls, expected, result.Error)
			}
			if scenario.failure != "" {
				dispatch := "not_sent"
				if scenario.wrongChild {
					dispatch = "unknown"
				}
				if result.Error == nil || result.Error.Code != scenario.failure || result.Error.Dispatch != dispatch || provisional.Valid() != scenario.wrongChild {
					t.Fatalf("wrong refusal or provisional status: %+v", result)
				}
				ref, _ := subject.Ref()
				if (scenario.observe || scenario.wrongChild) && result.Error.ActionID != ref {
					t.Fatalf("observation lost recovery reference: %+v", result.Error)
				}
				return
			}
			start, ok := result.Value.(api.OrchestrationStart)
			selected, named := start.Task()
			if !result.OK || !ok || !named || selected != subject || provisional.Valid() == scenario.observe {
				t.Fatalf("wrong delegation result or provisional status: %+v", result)
			}
			wantAdmission := "reserved"
			if scenario.lostInput {
				wantAdmission = "uncertain"
			}
			if first, ok := start.FirstInput(); !ok || first.Admission.Kind() != wantAdmission {
				t.Fatalf("first input admission = %s, want %s", first.Admission.Kind(), wantAdmission)
			}
		})
	}
}

func TestOrchestrationCallerWithoutLocalAuthority(t *testing.T) {
	client := New(t.TempDir(), fleet.Local{Machine: "mh-" + strings.Repeat("a", 32), Bearer: "paired-fixture"})
	sender, caller, err := client.orchestrationCaller(t.Context())
	if err != nil || caller != nil || sender.Address.Valid() {
		t.Fatalf("paired client acquired a local caller: %+v %+v %v", sender, caller, err)
	}
}
