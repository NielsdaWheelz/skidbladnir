package gateway

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

func TestPrecutManagedDelegationIsInert(t *testing.T) {
	g := &Gateway{stateDir: t.TempDir()}
	id := api.NewUUID()
	if err := g.saveDelegation(api.AgentDelegation{ID: id, State: "sending"}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.readDelegation(id); !errors.Is(err, review.ErrStale) {
		t.Fatalf("the old task remains eligible for dispatch: %v", err)
	}
	if err := g.eachDelegation(func(api.AgentDelegation) error {
		t.Error("the old task was offered as a current graph member")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestInputAckPreservesPromisedTaskBytes(t *testing.T) {
	testInputRetirementPreservesPromisedTask(t, false)
}

func TestInputDisposalPreservesPromisedTaskBytes(t *testing.T) {
	testInputRetirementPreservesPromisedTask(t, true)
}

func testInputRetirementPreservesPromisedTask(t *testing.T, dispose bool) {
	t.Helper()
	host, _ := machine.Parse("mh-" + strings.Repeat("a", 32))
	thread := api.NewUUID()
	dir := t.TempDir()
	target := api.ReviewTarget{Session: api.SessionRef{Machine: host.String(), ConversationID: thread}, Thread: thread, Profile: "test", Account: "test", Foreground: api.PeerForeground{Provider: "Codex", PID: 1, StartIdentity: "1"}}
	g := &Gateway{stateDir: dir, machine: host, reviews: review.New(dir, host.String(), "")}
	taskID := thread
	action := api.WorkflowID("delegated input", taskID)
	prompt := "answer"
	req := api.ReviewDeliveryRequest{SessionProtocol: api.ManagedSessionProtocol, Session: &target.Session, Target: target, Epoch: api.NewUUID(), Mode: "queue", Scope: "note", WantResult: true, Segments: []api.ReviewSegment{{Text: &prompt}}}
	req.Orchestration = &api.ReviewOrchestration{Key: api.OperationKey{Incarnation: api.StoreIncarnation(api.NewUUID()), ID: action}, Mode: api.OrchestrationIndependent}
	req.OrchestrationClaimant = "d-" + strings.Repeat("1", 32)
	d, err := g.reviews.Reserve(target.Session.Handle(), action, req)
	if err != nil {
		t.Fatal(err)
	}
	r, owned, err := g.reviews.ClaimInput(action, d.Input)
	if err != nil || !owned {
		t.Fatal(err, owned)
	}
	r.ActualRoot, r.AcceptedItem, r.State = "turn-x", "item-x", "accepted"
	r.DispatchEpoch = r.Epoch
	r, err = g.reviews.FinishInput(r)
	if err != nil || r.State != "accepted" {
		t.Fatal(err, r)
	}
	parent := api.SessionRef{Machine: host.String(), ConversationID: api.NewUUID()}
	birth, _ := json.Marshal(map[string]any{"parent": parent})
	jobs := managedworker.ResultDirectory(dir)
	if err = privatefile.WriteFile(filepath.Join(jobs, "delegation-"+taskID+".json"), birth); err != nil {
		t.Fatal(err)
	}
	answer := "result\n"
	h := fmt.Sprintf("%x", sha256.Sum256([]byte(answer)))
	header, _ := json.Marshal(map[string]any{"action_id": action, "epoch": r.Epoch, "digest": r.Digest, "thread": thread, "actual_root": r.ActualRoot, "accepted_item": r.AcceptedItem, "state": "answered", "length": len(answer), "sha256": h})
	if err = privatefile.WriteFile(filepath.Join(jobs, "review-"+action+".result"), append(append(header, '\n'), answer...)); err != nil {
		t.Fatal(err)
	}
	page, err := g.reviews.InputResult(r, 0)
	if err != nil || page.Binding == nil {
		t.Fatal(err, page)
	}
	if dispose {
		deleted := api.AppLifecycleReceipt{ID: api.NewUUID(), Thread: thread, State: "applied", Lifecycle: &api.AppLifecycle{State: "deleted"}}
		if err := g.recordTaskDeletion(deleted); err != nil {
			t.Fatal(err)
		}
		address := api.SavedAddress{Host: host.String(), Enrollment: "d-" + strings.Repeat("1", 32), Conversation: api.ReviewConversation{Thread: thread, Provider: "Codex", Account: "test"}}
		subject := api.InputSubject(address, req.Orchestration.Key)
		if result := g.orchestrationSnapshot(t.Context(), subject, ""); result.Kind() != "disposed" {
			t.Fatal("disposed input remained observable", result.Kind())
		}
	} else {
		if err := g.retainTaskInputBeforeAck(r); err != nil {
			t.Fatal(err)
		}
		if err := g.reviews.AckInputResult(r, page.Result()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = g.reviews.InputResult(r, 0); !errors.Is(err, review.ErrResultAcknowledged) {
		t.Fatal("input not retired", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "agent-task-inputs", action+".bytes"))
	if err != nil || string(b) != answer {
		t.Fatal("input retired while promised task bytes are unavailable", err)
	}
}

func TestJoinRequiresEachReturnedContinuationAndItsChildren(t *testing.T) {
	testJoinFanout(t, false, false)
}

func TestAnsweredContinuationKeepsChildFailure(t *testing.T) {
	testJoinFanout(t, true, false)
}

func TestTaskFreezeIncludesSiblingAndOwnedContinuationOnly(t *testing.T) {
	testJoinFanout(t, false, true)
}

func testJoinFanout(t *testing.T, childFails, freeze bool) {
	t.Helper()
	host, _ := machine.Parse("mh-" + strings.Repeat("a", 32))
	g := &Gateway{stateDir: t.TempDir(), machine: host}
	g.reviews = review.New(g.stateDir, host.String(), "")
	thread := api.NewUUID()
	parent := api.ReviewTarget{Session: api.SessionRef{Machine: host.String(), ConversationID: thread}, Thread: thread, Profile: "test", Account: strings.Repeat("b", 64), Foreground: api.PeerForeground{Provider: "Codex", PID: 1, StartIdentity: "1"}}
	addr := api.SavedAddress{Host: host.String(), Enrollment: "d-" + strings.Repeat("c", 32), Conversation: api.ReviewConversation{Thread: thread, Provider: "Codex", Account: parent.Account}}
	inc := api.StoreIncarnation(api.NewUUID())
	input := func(id string) api.OrchestrationSubject {
		return api.InputSubject(addr, api.OperationKey{Incarnation: inc, ID: id})
	}
	writerEpoch := api.NewUUID()
	seed := func(id, run string, notice *api.OrchestrationPeerNote) api.ReviewReceipt {
		t.Helper()
		key := input(id).Key()
		payload := run
		if notice != nil {
			payload = notice.Text()
		}
		q := api.ReviewDeliveryRequest{SessionProtocol: api.ManagedSessionProtocol, Epoch: writerEpoch, Mode: "queue", Scope: "note", WantResult: true, Target: parent, Session: &parent.Session, Segments: []api.ReviewSegment{{Text: &payload}}, OrchestrationClaimant: addr.Enrollment, Orchestration: &api.ReviewOrchestration{Key: key, Mode: api.OrchestrationIndependent, Notice: notice}}
		d, err := g.reviews.Reserve(parent.Session.Handle(), id, q)
		if err != nil {
			t.Fatal(err)
		}
		r, owned, err := g.reviews.ClaimInput(id, d.Input)
		if err != nil || !owned {
			t.Fatal(err, owned)
		}
		r.State, r.DispatchEpoch, r.ActualRoot, r.AcceptedItem = "accepted", r.Epoch, run, "item-"+run
		r, err = g.reviews.FinishInput(r)
		if err != nil || r.State != "accepted" {
			t.Fatal(err, r)
		}
		header, _ := json.Marshal(map[string]any{"action_id": id, "epoch": r.DispatchEpoch, "digest": r.Digest, "thread": thread, "actual_root": run, "accepted_item": r.AcceptedItem, "state": "answered", "length": len(run), "sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(run)))})
		if err := privatefile.WriteFile(filepath.Join(managedworker.ResultDirectory(g.stateDir), "review-"+id+".result"), append(append(header, '\n'), run...)); err != nil {
			t.Fatal(err)
		}
		return r
	}
	id := api.NewUUID()
	origin := api.TaskSubject(addr, api.OperationKey{Incarnation: inc, ID: id})
	first := input(api.WorkflowID("delegated input", id))
	task := api.AgentDelegation{ID: id, TaskRef: &origin, FirstInput: &first, AgentDelegationRequest: api.AgentDelegationRequest{Prompt: "initial"}}
	r := seed(first.Key().ID, "initial", nil)
	child := func(owner api.ReviewReceipt) api.AgentDelegation {
		t.Helper()
		id := api.NewUUID()
		s := api.TaskSubject(addr, api.OperationKey{Incarnation: inc, ID: id})
		c := api.AgentDelegation{ID: id, TaskRef: &s, WakeID: api.WorkflowID("delegated return", id), State: "running", AgentDelegationRequest: api.AgentDelegationRequest{Parent: parent, Epoch: owner.DispatchEpoch, Run: owner.ActualRoot}}
		if err := g.saveDelegation(c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	returned := func(c *api.AgentDelegation, order uint64, run string) api.ReviewReceipt {
		t.Helper()
		out := api.AnsweredOutcome(*c.TaskRef)
		if childFails && order == 2 {
			out = api.FailedOutcome("child_failed")
		}
		notice := api.OrchestrationFinal(*c.TaskRef, c.TaskRef.Address(), out)
		q := api.ReviewOrchestration{Key: input(c.WakeID).Key(), Mode: api.OrchestrationIndependent, Notice: &notice}
		c.Notice, c.TaskOutcome = notice.Text(), &out
		c.State, c.WakeOrder, c.Wake = "delivered", order, &api.ReviewDeliveryRequest{Target: parent, WantResult: true, Orchestration: &q}
		if err := g.saveDelegation(*c); err != nil {
			t.Fatal(err)
		}
		return seed(c.WakeID, run, &notice)
	}
	a, b := child(r), child(r)
	observe := func() taskCompletion {
		t.Helper()
		q, err := g.joinTask(t.Context(), task)
		if err != nil {
			t.Fatal(err)
		}
		return q
	}
	if q := observe(); q.Wait.Kind() != "pending" {
		t.Fatal("initial turn completed while children still have custody", q)
	}
	wake := returned(&a, 1, "one")
	late := child(wake)
	if freeze {
		other := seed(api.NewUUID(), "unrelated-turn", nil)
		unrelated := child(other)
		g.peers = fleetclient.New(g.stateDir, fleet.Local{})
		key := api.OperationKey{Incarnation: inc, ID: api.NewUUID()}
		cut, err := g.freezeDelegatedTask(t.Context(), task, key, false)
		if err != nil || len(cut.Partial()) != 7 {
			t.Fatalf("incomplete task frontier: %v %v", cut.Partial(), err)
		}
		checkFence := func(g *Gateway, c api.AgentDelegation, want bool) {
			t.Helper()
			got, err := g.taskWakeStopped(c)
			if err != nil || got != want {
				t.Fatalf("wake %s: stopped=%v want=%v err=%v", c.ID, got, want, err)
			}
		}
		checkFence(g, b, true)
		checkFence(g, late, true)
		checkFence(g, a, false)
		checkFence(g, unrelated, false)
		delivered := child(other)
		delivered.State = "delivered"
		if err := g.saveDelegation(delivered); err != nil {
			t.Fatal(err)
		}
		if frozen, err := g.freezeTaskWake(delivered, input(delivered.WakeID)); frozen || !errors.Is(err, review.ErrDeliveryUnknown) {
			t.Fatal("missing home contradicted prior queue custody", frozen, err)
		}
		if err := g.delegationRunOpen(t.Context(), parent, wake.DispatchEpoch, wake.ActualRoot); !errors.Is(err, review.ErrStale) {
			t.Fatal("late child could enter frozen return continuation", err)
		}
		if err := g.delegationRunOpen(t.Context(), parent, other.DispatchEpoch, other.ActualRoot); err != nil {
			t.Fatal("unrelated run lost admission", err)
		}
		b.TaskOutcome = new(api.AnsweredOutcome(*b.TaskRef))
		b.State, b.Machine = "returning", host.String()
		if err := g.driveDelegation(t.Context(), &b); err != nil || b.State != "return_stopped" {
			t.Fatal("late sibling return crossed stop", b.State, err)
		}
		reopened := &Gateway{stateDir: g.stateDir}
		checkFence(reopened, late, true)
		retry, err := reopened.freezeDelegatedTask(t.Context(), task, key, true)
		if err != nil || !reflect.DeepEqual(cut, retry) {
			t.Fatal("restart changed the frozen member receipts", err)
		}
		return
	}
	returned(&b, 2, "two")
	seed(api.NewUUID(), "unrelated-later-answer", nil)
	if q := observe(); q.Wait.Kind() != "pending" {
		t.Fatal("sibling or unrelated answer completed a nested continuation", q)
	}
	returned(&late, 3, "last")
	q := observe()
	if childFails {
		out, done := q.Wait.Outcome()
		if !done || out.Kind() != "failed" || out.Reason() != "child_failed" || q.Manifest != nil {
			t.Fatalf("child failure was lost: outcome=%s, reason=%s, manifest=%v", out.Kind(), out.Reason(), q.Manifest != nil)
		}
		return
	}
	if q.Wait.Kind() != "done" || q.Manifest == nil || q.Manifest.Input.Key().ID != late.WakeID || q.Manifest.Result.ActualRoot != "last" {
		t.Fatal("join selected wrong continuation", q)
	}
	again := observe()
	if again.Manifest == nil || *again.Manifest != *q.Manifest {
		t.Fatal("winner changed on retry")
	}
}

func TestReturnOrderSurvivesUnconfirmedQueueCustody(t *testing.T) {
	dir := t.TempDir()
	g := &Gateway{stateDir: dir}
	addr := api.SavedAddress{Host: "mh-" + strings.Repeat("a", 32), Enrollment: "d-" + strings.Repeat("b", 32), Conversation: api.ReviewConversation{Thread: api.NewUUID(), Provider: "Codex", Account: "test"}}
	task := func() api.AgentDelegation {
		id := api.NewUUID()
		s := api.TaskSubject(addr, api.OperationKey{Incarnation: api.StoreIncarnation(api.NewUUID()), ID: id})
		return api.AgentDelegation{ID: id, TaskRef: &s, State: "waking"}
	}
	a, b := task(), task()
	if err := g.orderTaskWake(&a); err != nil {
		t.Fatal(err)
	}
	reopened := &Gateway{stateDir: dir}
	if err := reopened.orderTaskWake(&b); !errors.Is(err, review.ErrResultPending) {
		t.Fatal("later wake advanced after an unconfirmed first wake", err)
	}
	if err := reopened.orderTaskWake(&a); err != nil || a.WakeOrder != 1 {
		t.Fatal("retry changed order", a, err)
	}
	a.State = "delivered"
	if err := g.saveDelegation(a); err != nil {
		t.Fatal(err)
	}
	if err := reopened.orderTaskWake(&b); err != nil || b.WakeOrder != 2 {
		t.Fatal("next confirmed wake order", b, err)
	}
}

func TestFollowupDecisionStaysWithTheOriginalParentAndOperation(t *testing.T) {
	dir := t.TempDir()
	g := &Gateway{stateDir: dir}
	addr := api.SavedAddress{Host: "mh-" + strings.Repeat("a", 32), Enrollment: "d-" + strings.Repeat("b", 32), Conversation: api.ReviewConversation{Thread: api.NewUUID(), Provider: "Codex", Account: "test"}}
	parent := addr
	parent.Conversation.Thread = api.NewUUID()
	newInput := func() api.OrchestrationSubject {
		return api.InputSubject(addr, api.OperationKey{Incarnation: api.StoreIncarnation(api.NewUUID()), ID: api.NewUUID()})
	}
	prior := api.TaskSubject(parent, api.OperationKey{Incarnation: api.StoreIncarnation(api.NewUUID()), ID: addr.Conversation.Thread})
	birth, _ := json.Marshal(map[string]any{"parent": api.SessionRef{Machine: parent.Host, ConversationID: parent.Conversation.Thread}})
	if err := privatefile.WriteFile(filepath.Join(managedworker.ResultDirectory(dir), "delegation-"+addr.Conversation.Thread+".json"), birth); err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)
	early := newInput()
	first, err := g.selectFollowup(early, digest, parent)
	if err != nil || first.Previous != nil {
		t.Fatal("unsealed child became a fresh task", err)
	}
	completion, _ := json.Marshal(taskCompletion{Wait: api.DoneWait(prior, api.AnsweredOutcome(prior))})
	if err = privatefile.WriteFile(filepath.Join(dir, "agent-task-completions", addr.Conversation.Thread+".json"), completion); err != nil {
		t.Fatal(err)
	}
	reopened := &Gateway{stateDir: dir}
	first, err = reopened.selectFollowup(early, digest, parent)
	if err != nil || first.Previous != nil {
		t.Fatal("ordinary retry reclassified after completion", err)
	}
	late := newInput()
	chosen, err := reopened.selectFollowup(late, digest, parent)
	if err != nil || chosen.Previous == nil || !chosen.Previous.Matches(prior) || chosen.subject().Matches(prior) {
		t.Fatal("original parent could not acquire a distinct task", err)
	}
	retry, err := g.selectFollowup(late, digest, parent)
	if err != nil || !retry.subject().Matches(chosen.subject()) {
		t.Fatal("follow-up minted twice", err)
	}
	if _, err = g.selectFollowup(late, strings.Repeat("f", 64), parent); !errors.Is(err, review.ErrStale) {
		t.Fatal("different operation payload reused the decision", err)
	}
	other := parent
	other.Conversation.Thread = api.NewUUID()
	x, err := g.selectFollowup(newInput(), digest, other)
	if err != nil || x.Previous != nil {
		t.Fatal("another parent acquired a follow-up", err)
	}
}

func TestStopKeyCannotChangeScopeAfterRestart(t *testing.T) {
	dir := t.TempDir()
	addr := api.SavedAddress{Host: "mh-" + strings.Repeat("a", 32), Enrollment: "d-" + strings.Repeat("b", 32), Conversation: api.ReviewConversation{Thread: api.NewUUID(), Provider: "Codex", Account: "test"}}
	key := api.OperationKey{Incarnation: api.StoreIncarnation(api.NewUUID()), ID: api.NewUUID()}
	work := api.OperationKey{Incarnation: key.Incarnation, ID: api.NewUUID()}
	task := api.StopTask(api.TaskSubject(addr, work))
	path := filepath.Join(dir, key.String()+".json")
	taskRef, _ := task.Ref()
	if _, first, err := (&Gateway{}).claimStop(path, taskRef); err != nil || !first {
		t.Fatal(first, err)
	}
	reopened := &Gateway{}
	if _, first, err := reopened.claimStop(path, taskRef); err != nil || first {
		t.Fatal(first, err)
	}
	inputRef, _ := api.StopInput(api.InputSubject(addr, work)).Ref()
	if _, _, err := reopened.claimStop(path, inputRef); !errors.Is(err, review.ErrStale) {
		t.Fatal("task stop id changed scope on replay", err)
	}
}

func TestInterruptedStopAdmissionOnlyObserves(t *testing.T) {
	dir := t.TempDir()
	host, _ := machine.Parse("mh-" + strings.Repeat("a", 32))
	enrollment := "d-" + strings.Repeat("b", 32)
	incarnation := api.StoreIncarnation(api.NewUUID())
	store, err := lifecycle.Bootstrap(t.Context(), dir, host.String(), enrollment, string(incarnation))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	key := api.OperationKey{Incarnation: store.Incarnation(), ID: api.NewUUID()}
	scope := api.StopTurn(api.OrchestrationTurn{
		Conversation: api.SavedAddress{Host: host.String(), Enrollment: enrollment,
			Conversation: api.ReviewConversation{Provider: "Claude", Account: "test", Thread: api.NewUUID()}},
		WriterEpoch: api.NewUUID(), ReceivingTurn: "turn-x",
	})
	g := &Gateway{stateDir: dir, lifecycle: store, reviews: review.New(dir, host.String(), "")}
	ref, _ := scope.Ref()
	if _, _, err := g.claimStop(filepath.Join(dir, "orchestration-stop-intents", key.String()+".json"), ref); err != nil {
		t.Fatal(err)
	}
	requestBytes, err := json.Marshal(scope)
	if err != nil {
		t.Fatal(err)
	}
	check := func(key api.OperationKey, kind string) {
		t.Helper()
		request := httptest.NewRequest(http.MethodPut, "/", bytes.NewReader(requestBytes))
		request.SetPathValue("op", key.String())
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		g.stopOrchestration(&trackedResponseWriter{ResponseWriter: response, requestLimit: 8192}, request)
		var got api.OrchestrationStop
		if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil || response.Code != http.StatusOK || got.Kind() != kind {
			t.Fatalf("wanted %s, got %s (%v)", kind, response.Body.Bytes(), err)
		}
	}
	check(key, "unresolved")
	key.ID = api.NewUUID()
	check(key, "refused")
	check(key, "refused")
}

func TestDeletedParentAndSideLoseOnlyTheirTaskClaims(t *testing.T) {
	dir := t.TempDir()
	g := &Gateway{stateDir: dir}
	addr := api.SavedAddress{Host: "mh-" + strings.Repeat("a", 32), Enrollment: "d-" + strings.Repeat("b", 32), Conversation: api.ReviewConversation{Thread: api.NewUUID(), Provider: "Codex", Account: "test"}}
	task := func(parent string) api.AgentDelegation {
		a := addr
		a.Conversation.Thread = parent
		id := api.NewUUID()
		s := api.TaskSubject(a, api.OperationKey{Incarnation: api.StoreIncarnation(api.NewUUID()), ID: id})
		tk := api.AgentDelegation{ID: id, State: "delivered", TaskRef: &s, AgentDelegationRequest: api.AgentDelegationRequest{Parent: api.ReviewTarget{Thread: parent}}}
		if err := g.saveDelegation(tk); err != nil {
			t.Fatal(err)
		}
		if err := privatefile.WriteFile(g.taskResultPath(id)+".bytes", []byte("kept")); err != nil {
			t.Fatal(err)
		}
		return tk
	}
	p := task(addr.Conversation.Thread)
	c, other := task(api.NewUUID()), task(api.NewUUID())
	act := api.NewUUID()
	if err := g.prepareTaskDeletion(p.Parent.Thread, act); err != nil {
		t.Fatal(err)
	}
	g = &Gateway{stateDir: dir, reviews: review.New(dir, addr.Host, "")}
	receipt := api.AppLifecycleReceipt{ID: act, Thread: p.Parent.Thread, State: "applied", Lifecycle: &api.AppLifecycle{State: "deleted"}, SideChats: []api.SideChatVisibility{{Thread: c.Parent.Thread, State: "deleted"}, {Thread: other.Parent.Thread, State: "open"}}}
	for range 2 {
		if err := g.recordTaskDeletion(receipt); err != nil {
			t.Fatal(err)
		}
	}
	for _, tk := range []api.AgentDelegation{p, c} {
		if err := g.checkTaskDestination(t.Context(), *tk.TaskRef); !errors.Is(err, errOrchestrationDisposed) {
			t.Fatal("deleted route visible", err)
		}
		if _, err := os.Stat(g.taskResultPath(tk.ID) + ".bytes"); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("deleted bytes retained", err)
		}
		reopened, err := g.readDelegation(tk.ID)
		if err != nil || reopened.State != "disposed" {
			t.Fatal("stale task record resurrected", err, reopened.State)
		}
	}
	if err := g.checkTaskDestination(t.Context(), *other.TaskRef); err != nil {
		t.Fatal("unrelated task fenced", err)
	}
	if b, err := os.ReadFile(g.taskResultPath(other.ID) + ".bytes"); err != nil || string(b) != "kept" {
		t.Fatal(err)
	}
}

func TestTypedTaskReturnOwnsItsContinuationResult(t *testing.T) {
	host := "mh-" + strings.Repeat("a", 32)
	target := api.ReviewTarget{Session: api.SessionRef{Machine: host, ConversationID: api.NewUUID()}, Foreground: api.PeerForeground{Provider: "Codex", PID: 1, StartIdentity: "1"}, Profile: "test", Account: "test"}
	target.Thread = target.Session.ConversationID
	addr := api.SavedAddress{Host: host, Enrollment: "d-" + strings.Repeat("b", 32), Conversation: api.ReviewConversation{Thread: target.Thread, Provider: "Codex", Account: "test"}}
	newKey := func() api.OperationKey {
		return api.OperationKey{Incarnation: api.StoreIncarnation(api.NewUUID()), ID: api.NewUUID()}
	}
	source := api.TaskSubject(addr, newKey())
	task := api.OrchestrationFinal(source, addr, api.AnsweredOutcome(source))
	input := api.InputSubject(addr, newKey())
	ordinary := api.OrchestrationFinal(input, addr, api.AnsweredOutcome(input))
	store := review.New(t.TempDir(), host, "")
	for _, item := range []struct {
		notice   api.OrchestrationPeerNote
		want, ok bool
	}{{task, true, true}, {task, false, false}, {ordinary, true, false}, {ordinary, false, true}} {
		key := newKey()
		text := item.notice.Text()
		req := api.ReviewDeliveryRequest{SessionProtocol: api.ManagedSessionProtocol, Session: &target.Session, Target: target, Epoch: api.NewUUID(), Mode: "queue", Scope: "note", WantResult: item.want, Orchestration: &api.ReviewOrchestration{Mode: api.OrchestrationIndependent, Key: key, Notice: &item.notice}, Segments: []api.ReviewSegment{{Text: &text}}, OrchestrationClaimant: addr.Enrollment}
		_, err := store.Reserve(target.Session.Handle(), key.ID, req)
		if (err == nil) != item.ok {
			t.Fatalf("task=%v, wantResult=%v, err=%v", item.notice.TaskContinuation(), item.want, err)
		}
	}
}

func TestProviderTurnStopOffer(t *testing.T) {
	address := api.SavedAddress{Host: "mh-" + strings.Repeat("a", 32), Enrollment: "d-" + strings.Repeat("b", 32),
		Conversation: api.ReviewConversation{Provider: "Codex", Account: "test", Thread: api.NewUUID()}}
	r := api.ReviewReceipt{DispatchEpoch: api.NewUUID(), AcceptedItem: "item", State: "accepted"}
	for _, tc := range []struct {
		provider, turn string
		offer          bool
	}{
		{"Codex", "valid/δ turn", true},
		{"Codex", "invalid\x00turn", false},
		{"Claude", "valid/δ turn", false},
	} {
		address.Conversation.Provider = tc.provider
		r.Target.Foreground.Provider, r.ActualRoot = tc.provider, tc.turn
		stop := refuseExclusiveInputStop(address, r)
		wire, err := json.Marshal(stop)
		var decoded api.OrchestrationStop
		if err != nil || json.Unmarshal(wire, &decoded) != nil {
			t.Fatalf("unreadable stop for %q: %s %v", tc.turn, wire, err)
		}
		reason, offer, ok := decoded.Refusal()
		if !ok || reason != "exclusive_input_stop_unqualified" || (offer != nil) != tc.offer {
			t.Fatalf("%s with %q yielded %s", tc.provider, tc.turn, wire)
		}
		if offer != nil {
			turn, ok := offer.Turn()
			if !ok || turn.Conversation != address || turn.WriterEpoch != r.DispatchEpoch || turn.ReceivingTurn != tc.turn {
				t.Fatalf("offered wrong scope: %s", wire)
			}
		}
	}
}

func TestMalformedReceivingTurnCannotSealOutcome(t *testing.T) {
	address := api.SavedAddress{Host: "mh-" + strings.Repeat("a", 32), Enrollment: "d-" + strings.Repeat("b", 32),
		Conversation: api.ReviewConversation{Provider: "Codex", Account: "test", Thread: api.NewUUID()}}
	key := api.OperationKey{Incarnation: api.StoreIncarnation(api.NewUUID()), ID: api.NewUUID()}
	subject := api.InputSubject(address, key)
	g := &Gateway{reviews: review.New(t.TempDir(), address.Host, "")}
	receipt := api.ReviewReceipt{State: "accepted", ActionID: key.ID, ActualRoot: "invalid\x00turn", DispatchEpoch: api.NewUUID(), AcceptedItem: "item"}
	wait, found := g.orchestrationOutcome(subject, receipt)
	if !found || wait.Kind() != "unresolved" || wait.Reason() != "receiving_binding_unproved" {
		t.Fatalf("malformed proof yielded %s %q", wait.Kind(), wait.Reason())
	}
}
