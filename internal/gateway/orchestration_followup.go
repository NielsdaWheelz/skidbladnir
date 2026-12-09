package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

type taskFollowup struct {
	Input    api.OrchestrationSubject  `json:"input"`
	Digest   string                    `json:"digest"`
	Previous *api.OrchestrationSubject `json:"previous,omitempty"`
}

func (f taskFollowup) subject() api.OrchestrationSubject {
	before, _ := f.Previous.Ref()
	next, _ := f.Input.Ref()
	key := api.OperationKey{Incarnation: f.Previous.Key().Incarnation, ID: api.WorkflowID("delegated follow-up", before+" "+next)}
	return api.TaskSubject(f.Previous.Address(), key)
}

func (g *Gateway) followupPath(id string) string {
	return filepath.Join(g.stateDir, "agent-task-followups", id+".json")
}

func (g *Gateway) readFollowup(id string) (taskFollowup, error) {
	var f taskFollowup
	b, err := privatefile.Read(g.followupPath(id), 8192)
	if err == nil {
		err = json.Unmarshal(b, &f)
	}
	return f, err
}

// The execution host linearizes the ordinary/follow-up choice against
// publication of the original delegated completion. A retry can observe
// this choice after the calling turn, or the entire writer, has gone away.
func (g *Gateway) selectFollowup(input api.OrchestrationSubject, digest string, origin api.SavedAddress) (taskFollowup, error) {
	g.delegationMu.Lock()
	defer g.delegationMu.Unlock()
	f, err := g.readFollowup(input.Key().ID)
	if err == nil {
		if !f.Input.Matches(input) || f.Digest != digest {
			return f, review.ErrStale
		}
		return f, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return f, err
	}
	f = taskFollowup{Input: input, Digest: digest}
	thread := input.Address().Conversation.Thread
	// A fresh unrelated conversation never acquires a delegated birth later.
	if !api.ValidUUID(thread) {
		return f, nil
	}
	var birth struct{ Parent api.SessionRef }
	b, err := privatefile.Read(filepath.Join(managedworker.ResultDirectory(g.stateDir), "delegation-"+thread+".json"), 4096)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err = json.Unmarshal(b, &birth); err != nil {
		return f, err
	}
	if birth.Parent.Machine != origin.Host || birth.Parent.ConversationID != "" && birth.Parent.ConversationID != origin.Conversation.Thread {
		return f, nil
	}
	raw, err := privatefile.Read(filepath.Join(g.stateDir, "agent-task-completions", thread+".json"), api.ReviewResponseLimit)
	if err == nil {
		var completion taskCompletion
		if err = json.Unmarshal(raw, &completion); err != nil {
			return f, err
		}
		s := completion.Wait.Subject()
		if completion.Wait.Kind() != "done" || s.Kind() != "task" || s.Key().ID != thread {
			return f, review.ErrStale
		}
		if s.Address() == origin {
			f.Previous = &s
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return f, err
	}
	raw, err = json.Marshal(f)
	if err == nil {
		err = privatefile.WriteFile(g.followupPath(input.Key().ID), raw)
	}
	return f, err
}

func (g *Gateway) classifyOrchestrationFollowup(ctx context.Context, d api.ReviewDelivery) (*api.OrchestrationSubject, error) {
	o := d.Input.Orchestration
	if o == nil || o.Notice != nil || o.Mode != api.OrchestrationIndependent || o.Origin == nil || o.OriginTurn == nil {
		return nil, nil
	}
	input := api.InputSubject(g.savedTaskConversation(d.Input.Target), o.Key)
	if !input.Valid() || !g.ownsOrchestration(input) || d.ID != input.Key().ID || !api.ValidSHA256(d.Digest) {
		return nil, review.ErrStale
	}
	f, err := g.selectFollowup(input, d.Digest, *o.Origin)
	if err != nil || f.Previous == nil {
		return nil, err
	}
	var reply api.OrchestrationSubject
	err = g.peers.Review(ctx, o.Origin.Host, http.MethodPut, api.AgentDelegationsPath+f.Previous.Key().ID+"/followup", f, &reply)
	if err != nil {
		return nil, err
	}
	if !reply.Matches(f.subject()) {
		return nil, review.ErrStale
	}
	return &reply, nil
}

// A signed destination requests task adoption only after its frozen input
// reservation exists. The parent never submits an additional provider input.
func (g *Gateway) delegatedFollowup(w http.ResponseWriter, r *http.Request) {
	if !requireOrchestrationProtocol(w, r) {
		return
	}
	f, ok := decodeJSON[taskFollowup](w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if f.Previous == nil || !g.ownsOrchestration(*f.Previous) || f.Previous.Kind() != "task" || !api.ValidUUID(id) || id != f.Previous.Key().ID || f.Input.Kind() != "input" || !f.Input.Valid() || !api.ValidSHA256(f.Digest) {
		reviewError(w, review.ErrInvalid)
		return
	}
	member, err := g.fleet.Authenticate(r)
	if err != nil || member.Kind != "computer" || member.Machine != f.Input.Address().Host || g.lifecycleOwner(r) != f.Input.Address().Enrollment {
		writeError(w, errorUnauthenticated)
		return
	}
	previous, err := g.readOrchestrationTask(*f.Previous)
	if err != nil || previous.FirstInput == nil || previous.FirstInput.Address() != f.Input.Address() || previous.FirstInput.Key().Incarnation != f.Input.Key().Incarnation {
		reviewError(w, review.ErrStale)
		return
	}
	home := api.SessionRef{Machine: f.Input.Address().Host, ConversationID: f.Input.Address().Conversation.Thread}
	var d api.ReviewDelivery
	err = g.peers.Review(r.Context(), home.Machine, http.MethodGet, "/v1/reviews/"+home.Handle()+"/deliveries/"+f.Input.Key().ID, nil, &d)
	if err != nil {
		reviewError(w, err)
		return
	}
	o := d.Input.Orchestration
	if o == nil || o.Mode != api.OrchestrationIndependent || o.Key != f.Input.Key() || o.Origin == nil || *o.Origin != f.Previous.Address() ||
		o.OriginIncarnation != f.Previous.Key().Incarnation || o.OriginTurn == nil || o.OriginTurn.Conversation != *o.Origin ||
		!o.OriginTurn.Valid() ||
		d.ID != f.Input.Key().ID || d.Digest != f.Digest || d.OrchestrationClaimant != o.Origin.Enrollment ||
		!d.Input.WantResult || !conversationMatches(f.Input.Address(), d.Input.Target) {
		reviewError(w, review.ErrStale)
		return
	}
	subject := f.subject()
	err = g.admitFollowup(r.Context(), f, previous, d, subject)
	reviewResult(w, subject, err)
}

func (g *Gateway) admitFollowup(ctx context.Context, f taskFollowup, previous api.AgentDelegation, d api.ReviewDelivery, subject api.OrchestrationSubject) error {
	g.delegationMu.Lock()
	defer g.delegationMu.Unlock()
	task, err := g.readDelegation(subject.Key().ID)
	if err == nil {
		if task.TaskRef == nil || !task.TaskRef.Matches(subject) || task.FollowupOf == nil || !task.FollowupOf.Matches(*f.Previous) || task.FirstInput == nil || !task.FirstInput.Matches(f.Input) || task.FirstDigest != f.Digest {
			return review.ErrStale
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	turn := *d.Input.Orchestration.OriginTurn
	session, actor, err := g.conversationActor(ctx, turn.Conversation.Conversation.Thread)
	if err != nil {
		return err
	}
	if session.Agent == nil || !conversationMatches(turn.Conversation, actor) {
		return review.ErrStale
	}
	c, err := managedworker.Call(ctx, session.Agent.WorkerSocket, managedworker.Request{Op: "delegation-parent"})
	if err != nil {
		return err
	}
	if c.SessionProtocol != api.ManagedSessionProtocol || c.Thread != actor.Thread || c.Epoch != turn.WriterEpoch ||
		c.CurrentRoot != turn.ReceivingTurn || !c.DelegationModes.Valid() {
		return review.ErrStale
	}
	if err = g.delegationRunOpen(ctx, actor, c.Epoch, c.CurrentRoot); err != nil {
		return err
	}
	child := d.Input.Target.Address()
	task = api.AgentDelegation{AgentDelegationRequest: api.AgentDelegationRequest{SessionProtocol: api.ManagedSessionProtocol, Parent: actor, Epoch: c.Epoch, Run: c.CurrentRoot, Machine: f.Input.Address().Host, Profile: d.Input.Target.Profile}, ID: subject.Key().ID, TaskRef: &subject, FirstInput: &f.Input, FirstDigest: f.Digest, FollowupOf: f.Previous, InputID: d.ID, WakeID: api.WorkflowID("delegated return", subject.Key().ID), State: "running", TaskClaimant: d.OrchestrationClaimant, Child: &child, InputAttempted: true}
	return g.saveDelegation(task)
}
