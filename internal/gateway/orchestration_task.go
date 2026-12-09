package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

func (g *Gateway) savedTaskConversation(target api.ReviewTarget) api.SavedAddress {
	return api.SavedAddress{Host: target.Session.Machine, Enrollment: g.lifecycle.Capabilities().Enrollment,
		Conversation: api.ReviewConversation{Thread: target.Thread, Account: target.Account, Provider: target.Foreground.Provider}}
}

// Admission and closure both hold delegationMu. A child admitted before the
// close is already a durable row; its changing delivery state is never membership.
func (g *Gateway) taskRunPath(target api.ReviewTarget, epoch, run string) string {
	scope, _ := json.Marshal([]string{target.Session.Machine, target.Foreground.Provider, target.Account, target.Thread, epoch, run})
	return filepath.Join(g.stateDir, "agent-task-runs", api.WorkflowID("closed delegated turn", string(scope))+".json")
}

func (g *Gateway) eachDelegation(visit func(api.AgentDelegation) error) error {
	files, err := os.ReadDir(filepath.Dir(g.taskPath("")))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, file := range files {
		id := strings.TrimSuffix(file.Name(), ".json")
		if !api.ValidUUID(id) {
			continue
		}
		task, err := g.readDelegation(id)
		if errors.Is(err, errRetiredManagedTask) {
			continue
		}
		if err != nil {
			return err
		}
		if err = visit(task); err != nil {
			return err
		}
	}
	return nil
}

func sameTaskConversation(a, b api.ReviewTarget) bool {
	return a.Thread == b.Thread && a.Account == b.Account && a.Foreground.Provider == b.Foreground.Provider && a.Session.Machine == b.Session.Machine
}

func (g *Gateway) closeTaskRun(r api.ReviewReceipt) ([]string, error) {
	g.delegationMu.Lock()
	defer g.delegationMu.Unlock()
	epoch := r.ResultBinding().Epoch
	if r.ActualRoot == "" || !api.ValidUUID(epoch) {
		return nil, review.ErrStale
	}
	path := g.taskRunPath(r.Target, epoch, r.ActualRoot)
	var children []string
	raw, err := privatefile.Read(path, api.PromptResponseLimit)
	if err == nil {
		err = json.Unmarshal(raw, &children)
		return children, err
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	err = g.eachDelegation(func(child api.AgentDelegation) error {
		if sameTaskConversation(child.Parent, r.Target) && child.Epoch == epoch && child.Run == r.ActualRoot {
			children = append(children, child.ID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	raw, err = json.Marshal(children)
	if err != nil {
		return nil, err
	}
	return children, privatefile.WriteFile(path, raw)
}

type taskInputSeal struct {
	Binding api.ReviewResultBinding `json:"binding"`
	Result  api.ReviewAsideResult   `json:"result"`
}

func (g *Gateway) taskInputPath(action string) string {
	return filepath.Join(g.stateDir, "agent-task-inputs", action)
}

// Result pages and the independent task copy must agree on every identity field
// and on the digest of the complete bytes, including the final newline.
func (g *Gateway) retainTaskInput(r api.ReviewReceipt) (taskInputSeal, error) {
	g.delegationMu.Lock()
	defer g.delegationMu.Unlock()
	return g.retainTaskInputLocked(r)
}

func (g *Gateway) retainTaskInputLocked(r api.ReviewReceipt) (taskInputSeal, error) {
	var kept taskInputSeal
	path := g.taskInputPath(r.ActionID)
	raw, err := privatefile.Read(path+".json", 4096)
	if err == nil {
		if err = json.Unmarshal(raw, &kept); err != nil {
			return kept, err
		}
		if kept.Binding != r.ResultBinding() || kept.Result.ActualRoot != r.ActualRoot {
			return kept, review.ErrStale
		}
		return kept, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return kept, err
	}
	var out bytes.Buffer
	for {
		p, err := g.reviews.InputResult(r, out.Len())
		if err != nil {
			return kept, err
		}
		if p.Binding == nil || p.State == api.ReviewResultUnknown {
			return kept, review.ErrDeliveryUnknown
		}
		if p.ActionID != r.ActionID || *p.Binding != r.ResultBinding() || p.ActualRoot != r.ActualRoot || p.Offset != out.Len() {
			return kept, review.ErrStale
		}
		if out.Len() == 0 {
			kept = taskInputSeal{*p.Binding, p.Result()}
		} else if p.Result() != kept.Result {
			return kept, review.ErrStale
		}
		page, err := base64.StdEncoding.Strict().DecodeString(p.Page)
		if err != nil || len(page) != min(api.ReviewPageSize, kept.Result.Length-out.Len()) {
			return kept, review.ErrStale
		}
		out.Write(page)
		if out.Len() == kept.Result.Length {
			break
		}
	}
	if fmt.Sprintf("%x", sha256.Sum256(out.Bytes())) != kept.Result.SHA256 {
		return kept, review.ErrStale
	}
	if err = privatefile.WriteFile(path+".bytes", out.Bytes()); err != nil {
		return kept, err
	}
	raw, err = json.Marshal(kept)
	if err != nil {
		return kept, err
	}
	return kept, privatefile.WriteFile(path+".json", raw)
}

func (g *Gateway) retainTaskInputBeforeAck(r api.ReviewReceipt) error {
	g.delegationMu.Lock()
	defer g.delegationMu.Unlock()
	return g.retainPromisedTaskInput(r)
}

func (g *Gateway) retainPromisedTaskInput(r api.ReviewReceipt) error {
	if !api.ValidUUID(r.ActionID) {
		return review.ErrInvalid
	}
	owned := false
	f, e := g.readFollowup(r.ActionID)
	if e == nil && f.Previous != nil {
		if f.Digest != r.Digest || !conversationMatches(f.Input.Address(), r.Target) {
			return review.ErrStale
		}
		owned = true
	} else if e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if api.WorkflowID("delegated input", r.Target.Thread) == r.ActionID {
		_, err := privatefile.Read(filepath.Join(managedworker.ResultDirectory(g.stateDir), "delegation-"+r.Target.Thread+".json"), 4096)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		owned = err == nil
	}
	if !owned {
		// An ordinary top-level conversation has no task claim on its wake.
		if !api.ValidUUID(r.Target.Thread) {
			return nil
		}
		_, err := os.Stat(filepath.Join(managedworker.ResultDirectory(g.stateDir), "delegation-"+r.Target.Thread+".json"))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		err = g.eachDelegation(func(t api.AgentDelegation) error {
			if t.TaskRef != nil && t.WakeID == r.ActionID && t.Wake != nil && sameTaskConversation(t.Parent, r.Target) {
				owned = true
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	if !owned {
		return nil
	}
	if _, err := os.Stat(g.taskInputPath(r.ActionID) + ".released"); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_, err := g.retainTaskInputLocked(r)
	return err
}

// Serialize only completion submissions to this saved recipient. A lost reply
// keeps this slot until its frozen wake reaches queue custody or is disposed.
func (g *Gateway) orderTaskWake(t *api.AgentDelegation) error {
	g.delegationMu.Lock()
	defer g.delegationMu.Unlock()
	ref, err := api.EncodeLifecycleReference(t.TaskRef.Address())
	if err != nil {
		return err
	}
	path := filepath.Join(g.stateDir, "agent-task-wake-order", api.WorkflowID("return order", ref)+".json")
	var slot struct {
		Task  string
		Order uint64
	}
	raw, err := privatefile.Read(path, 4096)
	if err == nil {
		err = json.Unmarshal(raw, &slot)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if slot.Task != t.ID {
		if slot.Task != "" {
			prev, err := g.readDelegation(slot.Task)
			if err != nil {
				return err
			}
			if prev.State != "delivered" && prev.State != "disposed" && prev.State != "stopped" && prev.State != "return_refused" && prev.State != "return_stopped" {
				return review.ErrResultPending
			}
		}
		if t.WakeOrder != 0 || slot.Order == ^uint64(0) {
			return review.ErrStale
		}
		slot.Task = t.ID
		slot.Order++
		data, err := json.Marshal(slot)
		if err != nil {
			return err
		}
		if err = privatefile.WriteFile(path, data); err != nil {
			return err
		}
	}
	if t.WakeOrder != 0 && t.WakeOrder != slot.Order {
		return review.ErrStale
	}
	if t.WakeOrder == 0 {
		t.WakeOrder = slot.Order
		return g.saveDelegation(*t)
	}
	return nil
}

type taskCompletion struct {
	Wait     api.OrchestrationWait      `json:"wait"`
	Manifest *api.OrchestrationManifest `json:"manifest,omitempty"`
	Members  []string                   `json:"members,omitempty"`
}
type taskCompletionRead struct {
	Source        string                   `json:"source"`
	Task          api.OrchestrationSubject `json:"task"`
	Offset        *int                     `json:"offset,omitempty"`
	Release       bool                     `json:"release,omitempty"`
	Freeze        *api.OperationKey        `json:"freeze,omitempty"`
	ObserveFreeze bool                     `json:"observeFreeze,omitempty"`
}
type taskCompletionResponse struct {
	taskCompletion
	Page *api.OrchestrationResultPage `json:"page,omitempty"`
}

func taskOutcome(subject api.OrchestrationSubject, state api.ReviewResultState, reason string) api.OrchestrationOutcome {
	switch state {
	case api.ReviewResultAnswered:
		return api.AnsweredOutcome(subject)
	case api.ReviewResultInterrupted:
		return api.InterruptedOutcome(receiptReason(reason, "input_interrupted"))
	default:
		return api.FailedOutcome(receiptReason(reason, "input_failed"))
	}
}

// Traverse only the initiating input and returned continuations in its own
// closed admission sets. A child can return while a sibling is still running.
func (g *Gateway) joinTask(ctx context.Context, t api.AgentDelegation) (taskCompletion, error) {
	subject := *t.TaskRef
	pending := func(phase string) taskCompletion {
		return taskCompletion{Wait: api.PendingWait(subject, api.TaskProgress(phase))}
	}
	unresolved := func(reason string) taskCompletion { return taskCompletion{Wait: api.UnresolvedWait(subject, reason)} }
	type member struct {
		input                    api.OrchestrationSubject
		notice                   *api.OrchestrationPeerNote
		order                    uint64
		claimant, prompt, digest string
	}
	queue := []member{{input: *t.FirstInput, claimant: subject.Address().Enrollment, prompt: t.Prompt, digest: t.FirstDigest}}
	seen := map[string]bool{}
	orders := map[uint64]bool{}
	var members []string
	var chosen *api.OrchestrationManifest
	var last uint64
	var failed *api.OrchestrationOutcome
	var waiting string
	for len(queue) > 0 {
		m := queue[0]
		queue = queue[1:]
		id := m.input.Key().ID
		if seen[id] || orders[m.order] {
			return taskCompletion{}, review.ErrStale
		}
		seen[id], orders[m.order] = true, true
		d, err := g.orchestrationInput(m.input)
		if err != nil {
			return taskCompletion{}, err
		}
		if m.notice != nil && !reflect.DeepEqual(d.Input.Orchestration.Notice, m.notice) || d.OrchestrationClaimant != m.claimant || (m.digest == "" && d.Input.Payload != m.prompt || m.digest != "" && d.Digest != m.digest) || d.Input.Orchestration.Mode != api.OrchestrationIndependent || d.Input.Mode != "queue" {
			return taskCompletion{}, review.ErrStale
		}
		r, err := g.orchestrationInputReceipt(ctx, m.input, d)
		if errors.Is(err, review.ErrMissing) {
			waiting = "joining"
			continue
		}
		if err != nil {
			return taskCompletion{}, err
		}
		switch r.State {
		case "refused", "conflict", "invalid", "interrupted", "failed":
			out := api.RefusedOutcome(receiptReason(r.Reason, "input_refused"))
			if r.State == "interrupted" {
				out = api.InterruptedOutcome(receiptReason(r.Reason, "input_interrupted"))
			}
			if r.State == "failed" {
				out = api.FailedOutcome(receiptReason(r.Reason, "input_failed"))
			}
			if failed == nil {
				failed = &out
			}
			continue
		case "accepted":
		case "queued", "claimed":
			if m.order == 0 {
				return pending("working"), nil
			}
			waiting = "joining"
			continue
		case "unknown":
			return unresolved("task_input_unconfirmed"), nil
		default:
			return unresolved("task_input_binding_unqualified"), nil
		}
		binding, ok := r.OrchestrationBinding(m.input.Address())
		if !ok {
			return unresolved("task_input_binding_unqualified"), nil
		}
		kept, err := g.retainTaskInput(r)
		switch {
		case errors.Is(err, review.ErrResultPending):
			if q, ok := g.orchestrationAttention(ctx, m.input, r); ok {
				scope, ref, offer, attention := q.Attention()
				if attention {
					return taskCompletion{Wait: api.NeedsAnswerWait(subject, scope, ref, offer)}, nil
				}
			}
			if m.order == 0 {
				return pending("working"), nil
			}
			waiting = "joining"
			continue
		case errors.Is(err, review.ErrDeliveryUnknown), errors.Is(err, review.ErrResultAcknowledged):
			return unresolved("task_input_result_unconfirmed"), nil
		case err != nil:
			return taskCompletion{}, err
		}
		members = append(members, id)
		manifest := api.OrchestrationManifest{Subject: subject, Input: m.input, Binding: binding, Digest: r.Digest, Result: kept.Result}
		if !manifest.Valid() {
			return taskCompletion{}, review.ErrStale
		}
		if chosen == nil || m.order > last {
			chosen = &manifest
			last = m.order
		}
		if kept.Result.State != api.ReviewResultAnswered && failed == nil {
			out := taskOutcome(subject, kept.Result.State, kept.Result.Reason)
			failed = &out
		}
		children, err := g.closeTaskRun(r)
		if err != nil {
			return taskCompletion{}, err
		}
		for _, childID := range children {
			child, err := g.readDelegation(childID)
			if err != nil {
				return taskCompletion{}, err
			}
			if child.State == "return_stopped" && child.TaskRef != nil && child.TaskOutcome != nil {
				if failed == nil {
					out := *child.TaskOutcome
					if out.Kind() == "answered" {
						out = api.InterruptedOutcome("return_withdrawn_by_task_stop")
					}
					failed = &out
				}
				continue
			}
			if child.State == "disposed" || child.State == "stopped" || child.State == "return_refused" {
				return unresolved("child_return_unavailable"), nil
			}
			if child.State != "delivered" {
				if child.TaskRef != nil && child.Reason == "needs_answer" {
					q := g.observeOrchestrationTask(ctx, *child.TaskRef)
					if scope, ref, offer, ok := q.Attention(); ok {
						return taskCompletion{Wait: api.NeedsAnswerWait(subject, scope, ref, offer)}, nil
					}
				}
				waiting = "joining"
				continue
			}
			if child.TaskRef == nil || child.Wake == nil || child.Wake.Orchestration == nil || child.Wake.Orchestration.Mode != api.OrchestrationIndependent || !child.Wake.WantResult || child.WakeOrder == 0 || !sameTaskConversation(child.Wake.Target, r.Target) {
				return unresolved("child_continuation_unqualified"), nil
			}
			if child.TaskOutcome == nil || child.TaskRef.Address() != m.input.Address() {
				return unresolved("child_outcome_unqualified"), nil
			}
			notice := api.OrchestrationFinal(*child.TaskRef, m.input.Address(), *child.TaskOutcome)
			if !reflect.DeepEqual(child.Wake.Orchestration.Notice, &notice) {
				return unresolved("child_continuation_unqualified"), nil
			}
			if failed == nil && child.TaskOutcome.Kind() != "answered" {
				failed = child.TaskOutcome
			}
			next := api.InputSubject(m.input.Address(), child.Wake.Orchestration.Key)
			if !next.Valid() || next.Key().ID != child.WakeID {
				return taskCompletion{}, review.ErrStale
			}
			queue = append(queue, member{input: next, notice: &notice, order: child.WakeOrder, claimant: child.TaskRef.Address().Enrollment, prompt: child.Notice})
		}
	}
	if waiting != "" {
		return pending(waiting), nil
	}
	if failed != nil {
		return taskCompletion{Wait: api.DoneWait(subject, *failed), Members: members}, nil
	}
	if chosen == nil {
		return taskCompletion{}, review.ErrStale
	}
	return taskCompletion{Wait: api.DoneWait(subject, api.AnsweredOutcome(subject)), Manifest: chosen, Members: members}, nil
}

func (g *Gateway) delegatedCompletion(w http.ResponseWriter, r *http.Request) {
	if !requireOrchestrationProtocol(w, r) {
		return
	}
	in, ok := decodeJSON[taskCompletionRead](w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !api.ValidUUID(id) || in.Task.Kind() != "task" || in.Task.Key().ID != id || in.Task.Address().Host != in.Source {
		reviewError(w, review.ErrInvalid)
		return
	}
	member, err := g.fleet.Authenticate(r)
	if err != nil || member.Kind != "computer" || member.Machine != in.Source || g.lifecycleOwner(r) != in.Task.Address().Enrollment {
		writeError(w, errorUnauthenticated)
		return
	}
	var t api.AgentDelegation
	if err = g.peers.Review(r.Context(), in.Source, http.MethodGet, api.AgentDelegationsPath+id, nil, &t); err != nil {
		reviewError(w, err)
		return
	}
	if t.ID != id || t.TaskRef == nil || !t.TaskRef.Matches(in.Task) || t.FirstInput == nil || !g.ownsOrchestration(*t.FirstInput) || t.FirstInput.Key().ID != t.InputID || t.Parent.Session.Machine != in.Source || t.Machine != g.machine.String() {
		reviewError(w, review.ErrStale)
		return
	}
	birthID := id
	if t.FollowupOf == nil {
		if t.InputID != api.WorkflowID("delegated input", id) {
			reviewError(w, review.ErrStale)
			return
		}
	} else {
		f, err := g.readFollowup(t.InputID)
		if err != nil || f.Previous == nil || !f.Previous.Matches(*t.FollowupOf) || !f.Input.Matches(*t.FirstInput) || f.Digest != t.FirstDigest || !f.subject().Matches(in.Task) {
			reviewError(w, review.ErrStale)
			return
		}
		birthID = f.Previous.Key().ID
	}
	if t.FirstInput.Address().Conversation.Thread != birthID {
		reviewError(w, review.ErrStale)
		return
	}
	var birth struct{ Parent api.SessionRef }
	raw, err := privatefile.Read(filepath.Join(managedworker.ResultDirectory(g.stateDir), "delegation-"+birthID+".json"), 4096)
	if err != nil || json.Unmarshal(raw, &birth) != nil || birth.Parent.Machine != in.Source || t.FollowupOf == nil && birth.Parent != t.Parent.Session {
		reviewError(w, review.ErrStale)
		return
	}
	if in.Freeze != nil {
		if !in.Freeze.Valid() || in.Freeze.Incarnation != in.Task.Key().Incarnation || in.Offset != nil || in.Release {
			reviewError(w, review.ErrInvalid)
			return
		}
		stopped, err := g.freezeDelegatedTask(r.Context(), t, *in.Freeze, in.ObserveFreeze)
		reviewResult(w, taskFreezeResult{Task: in.Task, Key: *in.Freeze, Receipt: stopped}, err)
		return
	}
	if in.ObserveFreeze {
		reviewError(w, review.ErrInvalid)
		return
	}
	// All admitted runs are durably closed before a done descriptor can be published.
	path := filepath.Join(g.stateDir, "agent-task-completions", id+".json")
	var completion taskCompletion
	raw, err = privatefile.Read(path, api.ReviewResponseLimit)
	if err == nil {
		err = json.Unmarshal(raw, &completion)
	} else if errors.Is(err, os.ErrNotExist) {
		completion, err = g.joinTask(r.Context(), t)
		if err == nil && completion.Wait.Kind() == "done" {
			raw, err = json.Marshal(completion)
			if err == nil {
				g.delegationMu.Lock()
				previous, readErr := privatefile.Read(path, api.ReviewResponseLimit)
				switch {
				case readErr == nil:
					completion = taskCompletion{}
					err = json.Unmarshal(previous, &completion)
				case errors.Is(readErr, os.ErrNotExist):
					err = privatefile.WriteFile(path, raw)
				default:
					err = readErr
				}
				g.delegationMu.Unlock()
			}
		}
	}
	if err != nil || !completion.Wait.Subject().Matches(in.Task) {
		if err == nil {
			err = review.ErrStale
		}
		reviewError(w, err)
		return
	}
	if in.Release {
		out, done := completion.Wait.Outcome()
		if in.Offset != nil || !done || t.State != "disposed" && (t.TaskOutcome == nil || !reflect.DeepEqual(out, *t.TaskOutcome) || !reflect.DeepEqual(t.TaskResult, completion.Manifest)) {
			reviewError(w, review.ErrStale)
			return
		}
		g.delegationMu.Lock()
		for _, id := range completion.Members {
			if !api.ValidUUID(id) {
				err = review.ErrStale
				break
			}
			path := g.taskInputPath(id)
			if err = privatefile.WriteFile(path+".released", []byte("adopted")); err != nil {
				break
			}
			if err = privatefile.Remove(path + ".bytes"); err != nil {
				break
			}
		}
		g.delegationMu.Unlock()
		if err != nil {
			reviewError(w, err)
			return
		}
	}
	response := taskCompletionResponse{taskCompletion: completion}
	response.Members = nil
	if in.Offset != nil {
		if completion.Manifest == nil {
			reviewError(w, review.ErrResultPending)
			return
		}
		p, err := taskResultPage(g.taskInputPath(completion.Manifest.Input.Key().ID)+".bytes", *completion.Manifest, *in.Offset)
		if err != nil {
			reviewError(w, err)
			return
		}
		response.Page = &p
	}
	reviewResult(w, response, nil)
}

func taskResultPage(path string, m api.OrchestrationManifest, offset int) (api.OrchestrationResultPage, error) {
	if !m.Valid() || offset < 0 || offset%api.ReviewPageSize != 0 || offset > m.Result.Length {
		return api.OrchestrationResultPage{}, review.ErrInvalid
	}
	f, err := privatefile.Open(path)
	if err != nil {
		return api.OrchestrationResultPage{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return api.OrchestrationResultPage{}, err
	}
	if info.Size() != int64(m.Result.Length) {
		return api.OrchestrationResultPage{}, review.ErrStale
	}
	data := make([]byte, min(api.ReviewPageSize, m.Result.Length-offset))
	if len(data) > 0 {
		if _, err = f.ReadAt(data, int64(offset)); err != nil {
			return api.OrchestrationResultPage{}, err
		}
	}
	return api.OrchestrationResultPage{Manifest: m, Offset: offset, Page: base64.StdEncoding.EncodeToString(data)}, nil
}

func (g *Gateway) taskResultPath(id string) string {
	return filepath.Join(g.stateDir, "agent-task-results", id)
}

func (g *Gateway) adoptDelegatedCompletion(ctx context.Context, t *api.AgentDelegation) error {
	if t.FirstInput == nil {
		return review.ErrStale
	}
	req := taskCompletionRead{Source: g.machine.String(), Task: *t.TaskRef}
	path := api.AgentDelegationsPath + t.ID + "/completion"
	var response taskCompletionResponse
	if err := g.peers.Review(ctx, t.Machine, http.MethodPut, path, req, &response); err != nil {
		return err
	}
	if !response.Wait.Subject().Matches(*t.TaskRef) {
		return review.ErrStale
	}
	out, done := response.Wait.Outcome()
	if !done {
		switch response.Wait.Kind() {
		case "pending":
			last, _ := response.Wait.Last()
			t.Reason = last.Kind()
		case "unresolved":
			t.Reason = "unresolved/" + response.Wait.Reason()
		case "needs_answer":
			t.Reason = "needs_answer"
		default:
			return review.ErrStale
		}
		return nil
	}
	if out.Kind() == "answered" {
		m := response.Manifest
		if m == nil || !m.Valid() || !m.Subject.Matches(*t.TaskRef) || m.Input.Address() != t.FirstInput.Address() || m.Input.Key().Incarnation != t.FirstInput.Key().Incarnation || m.Result.State != api.ReviewResultAnswered {
			return review.ErrStale
		}
		if err := g.copyDelegatedResult(ctx, t, &req, *m); err != nil {
			return err
		}
		t.TaskResult = m
	} else if response.Manifest != nil {
		return review.ErrStale
	}
	g.delegationMu.Lock()
	defer g.delegationMu.Unlock()
	if err := g.checkTaskDestination(ctx, *t.TaskRef); err != nil {
		return err
	}
	t.TaskOutcome = &out
	t.State, t.Reason, t.ReleasePending = "returning", "", true
	setTaskNotice(t)
	return g.saveDelegation(*t)
}

// A large answer may span several reconciliation deadlines. Resume only full
// pages of this immutable digest; verify every byte before publishing readiness.
func (g *Gateway) copyDelegatedResult(ctx context.Context, t *api.AgentDelegation, req *taskCompletionRead, m api.OrchestrationManifest) error {
	base := g.taskResultPath(t.ID)
	partial := base + "." + m.Result.SHA256 + ".partial"
	g.delegationMu.Lock()
	err := g.checkTaskDestination(ctx, *t.TaskRef)
	var f *os.File
	if err == nil {
		err = os.MkdirAll(filepath.Dir(base), 0700)
	}
	if err == nil {
		f, err = os.OpenFile(partial, os.O_CREATE|os.O_RDWR, 0600)
	}
	g.delegationMu.Unlock()
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	size := info.Size()
	if size > int64(m.Result.Length) {
		return review.ErrStale
	}
	if size != int64(m.Result.Length) {
		size -= size % api.ReviewPageSize
	}
	if err = f.Truncate(size); err != nil {
		return err
	}
	for size < int64(m.Result.Length) {
		offset := int(size)
		req.Offset = &offset
		var response taskCompletionResponse
		if err := g.peers.Review(ctx, t.Machine, http.MethodPut, api.AgentDelegationsPath+t.ID+"/completion", *req, &response); err != nil {
			return err
		}
		p := response.Page
		if p == nil || !p.Valid() || p.Offset != offset || p.Manifest != m {
			return review.ErrStale
		}
		b, err := base64.StdEncoding.Strict().DecodeString(p.Page)
		if err != nil {
			return err
		}
		n, err := f.WriteAt(b, size)
		if err != nil {
			return err
		}
		size += int64(n)
	}
	data, err := privatefile.Read(partial, api.ReviewResultLimit)
	if err != nil {
		return err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != m.Result.SHA256 {
		if err := privatefile.Remove(partial); err != nil {
			return err
		}
		return review.ErrStale
	}
	g.delegationMu.Lock()
	defer g.delegationMu.Unlock()
	if err := g.checkTaskDestination(ctx, *t.TaskRef); err != nil {
		return err
	}
	if err = privatefile.WriteFile(base+".bytes", data); err != nil {
		return err
	}
	return privatefile.Remove(partial)
}
func (g *Gateway) releaseTaskClaims(ctx context.Context, t *api.AgentDelegation) error {
	req := taskCompletionRead{Source: g.machine.String(), Task: *t.TaskRef, Release: true}
	var response taskCompletionResponse
	if err := g.peers.Review(ctx, t.Machine, http.MethodPut, api.AgentDelegationsPath+t.ID+"/completion", req, &response); err != nil {
		return err
	}
	if !response.Wait.Subject().Matches(*t.TaskRef) || response.Wait.Kind() != "done" {
		return review.ErrStale
	}
	t.ReleasePending = false
	return g.saveDelegation(*t)
}

func setTaskNotice(t *api.AgentDelegation) {
	t.Notice = api.OrchestrationFinal(*t.TaskRef, t.TaskRef.Address(), *t.TaskOutcome).Text()
}

func (g *Gateway) readOrchestrationTask(subject api.OrchestrationSubject) (api.AgentDelegation, error) {
	if subject.Kind() != "task" || !g.ownsOrchestration(subject) {
		return api.AgentDelegation{}, review.ErrMissing
	}
	t, err := g.readDelegation(subject.Key().ID)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			err = review.ErrMissing
		}
		return t, err
	}
	if t.TaskRef == nil || !t.TaskRef.Matches(subject) {
		return t, review.ErrMissing
	}
	return t, nil
}

func (g *Gateway) observeOrchestrationTask(ctx context.Context, s api.OrchestrationSubject) api.OrchestrationWait {
	t, err := g.readOrchestrationTask(s)
	if errors.Is(err, review.ErrMissing) {
		return api.MissingWait(s)
	}
	if err != nil {
		return api.UnavailableWait(s, "task_record_unavailable")
	}
	g.delegationMu.Lock()
	err = g.checkTaskDestination(ctx, s)
	g.delegationMu.Unlock()
	if errors.Is(err, errOrchestrationDisposed) {
		return api.DisposedWait(s)
	}
	if err != nil {
		return api.UnavailableWait(s, "task_disposition_unavailable")
	}
	if t.State == "disposed" {
		return api.DisposedWait(s)
	}
	if _, err := os.Stat(g.taskResultPath(t.ID) + ".ack"); err == nil {
		return api.RetiredWait(s)
	} else if !errors.Is(err, os.ErrNotExist) {
		return api.UnavailableWait(s, "task_ack_unavailable")
	}
	if t.TaskOutcome != nil {
		return api.DoneWait(s, *t.TaskOutcome)
	}
	if t.State == "stopped" {
		return api.UnresolvedWait(s, "task_stop_unconfirmed")
	}
	if t.State == "failed" {
		return api.DoneWait(s, api.FailedOutcome(receiptReason(t.Reason, "task_failed")))
	}
	if t.State == "running" && t.Reason == "needs_answer" {
		var current taskCompletionResponse
		if e := g.peers.Review(ctx, t.Machine, http.MethodPut, api.AgentDelegationsPath+t.ID+"/completion", taskCompletionRead{Source: g.machine.String(), Task: s}, &current); e != nil || !current.Wait.Subject().Matches(s) {
			return api.UnavailableWait(s, "task_attention_unavailable")
		}
		if current.Wait.Kind() != "done" {
			return current.Wait
		}
		return api.PendingWait(s, api.TaskProgress("joining"))
	}
	if reason, ok := strings.CutPrefix(t.Reason, "unresolved/"); ok {
		return api.UnresolvedWait(s, reason)
	}
	phase := "working"
	switch {
	case t.State == "starting":
		phase = "starting"
	case t.Reason == "joining":
		phase = "joining"
	case t.State == "waking" || t.State == "returning" || t.State == "delivered":
		return api.UnresolvedWait(s, "task_outcome_unavailable")
	case t.State == "running" && t.Reason != "" && t.Reason != "working":
		return api.UnavailableWait(s, "task_execution_unavailable")
	}
	return api.PendingWait(s, api.TaskProgress(phase))
}

var errTaskReturnPending = errors.New("return_pending")

func (g *Gateway) orchestrationTaskPage(ctx context.Context, s api.OrchestrationSubject, offset int) (api.OrchestrationResultPage, error) {
	t, err := g.readOrchestrationTask(s)
	if err != nil {
		return api.OrchestrationResultPage{}, err
	}
	if t.State == "disposed" {
		return api.OrchestrationResultPage{}, review.ErrMissing
	}
	if t.TaskResult == nil {
		return api.OrchestrationResultPage{}, review.ErrResultPending
	}
	g.delegationMu.Lock()
	defer g.delegationMu.Unlock()
	if err = g.checkTaskDestination(ctx, s); err != nil {
		return api.OrchestrationResultPage{}, err
	}
	path := g.taskResultPath(t.ID)
	if _, err = os.Stat(path + ".ack"); err == nil {
		return api.OrchestrationResultPage{}, review.ErrResultAcknowledged
	} else if !errors.Is(err, os.ErrNotExist) {
		return api.OrchestrationResultPage{}, err
	}
	return taskResultPage(path+".bytes", *t.TaskResult, offset)
}
func (g *Gateway) ackOrchestrationTask(ctx context.Context, s api.OrchestrationSubject, m api.OrchestrationManifest, claimant string) error {
	t, err := g.readOrchestrationTask(s)
	if err != nil {
		return err
	}
	if claimant == "" || claimant != t.TaskClaimant || t.TaskResult == nil || *t.TaskResult != m {
		return review.ErrStale
	}
	if t.State != "delivered" && t.State != "disposed" && t.State != "return_stopped" {
		return errTaskReturnPending
	}
	g.delegationMu.Lock()
	defer g.delegationMu.Unlock()
	if err = g.checkTaskDestination(ctx, s); err != nil {
		return err
	}
	path := g.taskResultPath(t.ID)
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if prior, e := privatefile.Read(path+".ack", 8192); e == nil {
		if !bytes.Equal(prior, raw) {
			return review.ErrStale
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	} else if err = privatefile.WriteFile(path+".ack", raw); err != nil {
		return err
	}
	return privatefile.Remove(path + ".bytes")
}
