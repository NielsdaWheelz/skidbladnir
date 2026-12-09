package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/automation"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/hostconfig"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

func TestAssignmentAckLeavesManagedSealIntact(t *testing.T) {
	dir := t.TempDir()
	host, _ := machine.Parse("mh-" + strings.Repeat("c", 32))
	dirs, err := workdir.New(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	manager, err := sessions.New(sessions.Config{TmuxPath: "/bin/false", SocketName: "review", Machine: host,
		Workdir: dirs, CheckpointPath: filepath.Join(dir, "workspace.json")})
	if err != nil {
		t.Fatal(err)
	}
	g := Gateway{stateDir: dir, reviews: review.New(dir, host.String(), ""), sessions: manager, schedules: automation.New(dir, "")}
	thread, id := api.NewUUID(), api.NewUUID()
	target := api.ReviewTarget{Session: api.SessionRef{Machine: host.String(), ConversationID: thread}, Thread: thread,
		Account: "test", Profile: "test", Foreground: api.PeerForeground{Provider: "Codex", PID: 1, StartIdentity: "1"}}
	brief, answer := "brief", "answer"
	delivery, err := g.reviews.Reserve(target.Session.Handle(), id, api.ReviewDeliveryRequest{
		Target: target, Session: &target.Session, Epoch: api.NewUUID(), Scope: "note", Mode: "queue", WantResult: true,
		SessionProtocol: api.ManagedSessionProtocol, Segments: []api.ReviewSegment{{Text: &brief}},
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, _, err := g.reviews.ClaimInput(id, delivery.Input)
	if err != nil {
		t.Fatal(err)
	}
	receipt.State, receipt.ActualRoot, receipt.AcceptedItem = "accepted", "turn", "item"
	receipt, err = g.reviews.FinishInput(receipt)
	if err != nil {
		t.Fatal(err)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(answer)))
	header, _ := json.Marshal(map[string]any{"action_id": id, "epoch": receipt.Epoch, "digest": receipt.Digest, "thread": thread,
		"actual_root": receipt.ActualRoot, "accepted_item": receipt.AcceptedItem, "state": "answered", "length": len(answer), "sha256": hash})
	if err := privatefile.WriteFile(filepath.Join(managedworker.ResultDirectory(dir), "review-"+id+".result"), append(append(header, '\n'), answer...)); err != nil {
		t.Fatal(err)
	}
	page, err := g.reviews.InputResult(receipt, 0)
	if err != nil || page.Binding == nil {
		t.Fatalf("fixture did not seal the managed result: %v", err)
	}
	body, _ := json.Marshal(api.ReviewInputResultAck{SessionProtocol: api.ManagedSessionProtocol, ReviewAsideResult: page.Result(),
		Assignment: &api.AssignmentBinding{InputID: id, BriefSHA256: hash, ConversationID: thread, ActualRoot: receipt.ActualRoot, AcceptedItem: receipt.AcceptedItem}})
	r := httptest.NewRequest(http.MethodDelete, "/v1/review-input/"+id+"/result", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.SetPathValue("a", id)
	w := httptest.NewRecorder()
	g.reviewInputResult(&trackedResponseWriter{ResponseWriter: w, requestLimit: MaximumBodyBytes}, r)
	if _, err := g.reviews.InputResult(receipt, 0); w.Code == http.StatusNoContent || err != nil {
		t.Fatalf("assignment ack changed managed custody: %d, %v", w.Code, err)
	}
}

func TestNativeDelegationUsesItsAssignmentSeal(t *testing.T) {
	host := "mh-" + strings.Repeat("b", 32)
	input := api.NewUUID()
	calls := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls <- r.Method + " " + r.URL.RequestURI()
		if r.Method == http.MethodDelete {
			var ack api.ReviewInputResultAck
			if err := json.NewDecoder(r.Body).Decode(&ack); err != nil || ack.Assignment == nil || ack.Assignment.InputID != input {
				t.Errorf("wrong assignment acknowledgement: %+v (%v)", ack, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSON(w, http.StatusConflict, api.Error{Code: "JobPending"}, nil)
	}))
	defer server.Close()
	dir := t.TempDir()
	peers := fleetclient.New(dir, fleet.Local{Machines: []fleet.Machine{{Machine: host, Name: "fixture", Origin: server.URL}}})
	g := Gateway{stateDir: dir, peers: peers}
	task := api.AgentDelegation{
		ID: api.NewUUID(), InputID: input, State: "running",
		AgentDelegationRequest: api.AgentDelegationRequest{Machine: host, Assignment: &api.DelegatedAssignment{Billing: "included"}},
	}
	if err := g.driveDelegation(t.Context(), &task); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-calls:
		if got != "GET /v1/review-input/"+input+"/result?offset=0" {
			t.Fatal(got)
		}
	default:
		t.Fatal("the native assignment never reached its result owner")
	}
	answer, root := "exact assignment answer", "receiving-turn"
	seal, err := json.Marshal(fleetclient.ManagedResult{
		ActionID: input, ActualRoot: root, State: api.ReviewResultAnswered, FinalItem: "final", NoticeCount: new(0),
		Length: len(answer), Answer: answer, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(answer))),
		Assignment: &api.AssignmentBinding{InputID: input, BriefSHA256: strings.Repeat("a", 64), ConversationID: api.NewUUID(), AcceptedItem: "brief", ActualRoot: root},
	})
	if err != nil {
		t.Fatal(err)
	}
	task.State, task.Seal = "delivered", seal
	if err := g.driveDelegation(t.Context(), &task); err != nil || task.Seal != nil {
		t.Fatalf("the delivered assignment seal was not retired: %v", err)
	}
	select {
	case got := <-calls:
		if got != "DELETE /v1/review-input/"+input+"/result" {
			t.Fatal(got)
		}
	default:
		t.Fatal("assignment acknowledgement never reached its result owner")
	}
}

func TestFailedLiveObservationKeepsTheClaim(t *testing.T) {
	dir := t.TempDir()
	host := "mh-" + strings.Repeat("a", 32)
	thread, id, epoch := api.NewUUID(), api.NewUUID(), api.NewUUID()
	proc, err := process.Observe(process.PID(os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	target := api.ReviewTarget{Session: api.SessionRef{Machine: host, ConversationID: thread}, Thread: thread, Account: "test", Profile: "test", Foreground: api.PeerForeground{Provider: "Codex", PID: int64(proc.PID), StartIdentity: string(proc.StartIdentity)}}
	g := &Gateway{stateDir: dir, sessions: &sessions.Manager{}, reviews: review.New(dir, host, "")}
	text := "hello"
	delivery, err := g.reviews.Reserve(target.Session.Handle(), id, api.ReviewDeliveryRequest{SessionProtocol: api.ManagedSessionProtocol, Target: target, Session: &target.Session, Scope: "note", Mode: "queue", Epoch: epoch, WantResult: true, Segments: []api.ReviewSegment{{Text: &text}}})
	if err != nil {
		t.Fatal(err)
	}
	r, fresh, err := g.reviews.ClaimInput(id, delivery.Input)
	if err != nil || !fresh {
		t.Fatal(fresh, err)
	}
	if err := g.reviews.BindWorker(id, filepath.Join(dir, "unresponsive.sock")); err != nil {
		t.Fatal(err)
	}
	if _, err := g.reviews.FinishInput(r); err != nil {
		t.Fatal(err)
	}
	observed, err := g.currentReviewInput(t.Context(), id, true)
	if err != nil || observed.State != "claimed" {
		t.Fatalf("failed observation changed a live claim: %s (%v)", observed.State, err)
	}
	held, _, err := g.reviews.Input(id, true)
	if err != nil || held.Receipt != r {
		t.Fatalf("failed observation rewrote the durable receipt: %+v (%v)", held.Receipt, err)
	}
}

func TestDelegatedBriefStaysWithLaunchAccount(t *testing.T) {
	host, enrollment := "mh-"+strings.Repeat("a", 32), "d-"+strings.Repeat("b", 32)
	id := api.NewUUID()
	launchKey := api.OperationKey{ID: id, Incarnation: api.StoreIncarnation(api.NewUUID())}
	saved := api.SavedAddress{Host: host, Enrollment: enrollment, Conversation: api.ReviewConversation{Thread: id, Provider: "Codex", Account: strings.Repeat("1", 64)}}
	birth := api.LiveTarget{Address: api.LiveAddress{Host: host, Enrollment: enrollment, Instance: api.InstanceID(api.NewUUID())}, Binding: api.ManagedBinding{Conversation: id, Account: api.BoundSubscriber(saved.Conversation.Account), Epoch: api.NewUUID()}}
	child := api.Target{ConversationID: id}
	parent := api.TaskSubject(saved, launchKey)
	task := api.AgentDelegation{
		AgentDelegationRequest: api.AgentDelegationRequest{Machine: host, Profile: "profile", Prompt: "original brief"},
		State:                  "sending", ID: id, InputID: api.WorkflowID("delegated input", id), Child: &child, ChildLive: &birth, TaskRef: &parent,
		Admission: &api.ChildAdmission{Parent: birth, DestinationHost: host, DestinationEnrollment: enrollment, Launch: launchKey},
	}
	page := api.ReviewTarget{Session: api.SessionRef{Machine: host, ConversationID: id}, Thread: id, Profile: "profile", Account: strings.Repeat("2", 64), Foreground: api.PeerForeground{Provider: "Codex", PID: 1, StartIdentity: "1"}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/review-pages":
			writeJSON(w, http.StatusOK, fleetclient.ManagedView{Target: &page}, nil)
		case "/v2/launches/" + launchKey.String():
			writeJSON(w, http.StatusOK, api.LifecycleLaunchReceipt{Operation: launchKey, Phase: api.LaunchOpened, Saved: &saved, Target: &birth, Effects: &api.AgentLaunchReceipt{Target: &child}}, nil)
		default:
			http.Error(w, "unexpected dispatch", http.StatusConflict)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	local := fleet.Local{Machines: []fleet.Machine{{Machine: host, Name: "remote", Origin: server.URL}}, Members: []fleet.Member{{Kind: "computer", Machine: host, DeviceID: enrollment}}}
	g := &Gateway{stateDir: dir, peers: fleetclient.New(dir, local)}
	err := g.driveDelegation(t.Context(), &task)
	if !errors.Is(err, review.ErrStale) || task.InputAttempted || task.FirstInput != nil && task.FirstInput.Address() != saved {
		t.Fatalf("different account reused thread: attempted=%v, first=%v, err=%v", task.InputAttempted, task.FirstInput, err)
	}
}

func TestPeerNoteRequiresOriginalEnrollment(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(config, []byte(hostconfig.DefaultYAML), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := fleet.Open(fleet.Options{Directory: dir, ConfigPath: config, HandlePath: filepath.Join(dir, "machine"), ObserverPath: filepath.Join(dir, "observer"), Name: "fixture", Home: dir, LoginShell: "/bin/bash"})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	local, _ := f.Watch()
	store, err := lifecycle.Bootstrap(t.Context(), dir, local.Machine, local.DeviceID, local.LifecycleGeneration)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	g := &Gateway{fleet: f, lifecycle: store}
	old := api.SavedAddress{Host: local.Machine, Enrollment: "d-" + strings.Repeat("1", 32), Conversation: api.ReviewConversation{Thread: api.NewUUID(), Provider: "Codex", Account: "test"}}
	source := api.InputSubject(old, api.OperationKey{ID: api.NewUUID(), Incarnation: api.StoreIncarnation(api.NewUUID())})
	// A foreign destination distinguishes refusal of the issuer from a later routing failure.
	dest := old
	dest.Host = "mh-" + strings.Repeat("2", 32)
	note := api.OrchestrationFinal(source, dest, api.AnsweredOutcome(source))
	payload, err := api.EncodeJSON(note)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPut, "/", bytes.NewReader(payload))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+local.Bearer)
	r.SetPathValue("id", (api.OperationKey{ID: api.NewUUID(), Incarnation: store.Incarnation()}).String())
	r = r.WithContext(context.WithValue(r.Context(), deviceContextKey{}, local.DeviceID))
	w := &trackedResponseWriter{ResponseWriter: httptest.NewRecorder(), requestLimit: api.PromptResponseLimit}
	g.receiveOrchestrationNote(w, r)
	if w.status != http.StatusBadRequest {
		t.Fatalf("previous enrollment reached destination routing: %d %s", w.status, w.errorCode)
	}

	current := old
	current.Enrollment = local.DeviceID
	other := current
	other.Conversation.Thread = api.NewUUID()
	source = api.InputSubject(current, api.OperationKey{ID: api.NewUUID(), Incarnation: store.Incarnation()})
	payload, err = api.EncodeJSON(api.OrchestrationFinal(source, other, api.AnsweredOutcome(source)))
	if err != nil {
		t.Fatal(err)
	}
	r = httptest.NewRequest(http.MethodPut, "/", bytes.NewReader(payload))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+local.Bearer)
	r.SetPathValue("id", (api.OperationKey{ID: api.NewUUID(), Incarnation: api.StoreIncarnation(api.NewUUID())}).String())
	r = r.WithContext(context.WithValue(r.Context(), deviceContextKey{}, local.DeviceID))
	w = &trackedResponseWriter{ResponseWriter: httptest.NewRecorder(), requestLimit: api.PromptResponseLimit}
	g.receiveOrchestrationNote(w, r)
	if w.errorCode != "ReviewStale" {
		t.Fatalf("expected the original destination authority to be fenced, got %d %s", w.status, w.errorCode)
	}
}
