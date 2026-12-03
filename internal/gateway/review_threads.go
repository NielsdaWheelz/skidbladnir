package gateway

import (
	"cmp"
	"context"
	"math"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

func (g *Gateway) sideChatSetup(ctx context.Context, from api.ReviewSideChatFrom) (api.ReviewAsideSetup, error) {
	var setup api.ReviewAsideSetup
	target := from.Target
	if !api.ValidUUID(from.Epoch) || !api.ValidConversationID(from.EnvironmentID) || !api.ValidUUID(target.Thread) || from.ThroughTurn != "" && !api.ValidReviewWorkID(from.ThroughTurn) {
		return setup, review.ErrInvalid
	}
	socket, err := g.managedActor(ctx, target)
	if err != nil {
		return setup, err
	}
	bound, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "review-controls"})
	if err != nil {
		return setup, err
	}
	if bound.EnvironmentID != from.EnvironmentID || bound.Thread != target.Thread || bound.Epoch != from.Epoch ||
		!filepath.IsAbs(bound.Workspace) || bound.Model == "" {
		return setup, review.ErrStale
	}
	if bound.EnvironmentID != target.Session.Machine {
		return setup, review.ErrStale
	}
	turn := from.ThroughTurn
	empty := false
	if turn == "" {
		turn, empty = bound.ForkPoint, bound.ForkEmpty
	}
	if !empty && !api.ValidReviewWorkID(turn) || empty && turn != "" {
		return setup, review.ErrStale
	}
	return api.ReviewAsideSetup{ForkTurn: turn, EmptyFork: empty, Machine: target.Session.Machine, Supervisor: target.Session, Profile: target.Profile,
		Account: target.Account, Provider: target.Foreground.Provider, CWD: bound.Workspace, Model: bound.Model, Effort: bound.Effort}, nil
}

// The worker handshake pins the execution backend. Controls pin its live scope.
func threadReferenceScope(controls managedworker.Response, thread, epoch string) bool {
	return controls.SessionProtocol == api.ManagedSessionProtocol && controls.Thread == thread &&
		controls.Epoch == epoch && api.ValidConversationID(controls.EnvironmentID)
}

func (g *Gateway) reviewThreadReferences(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeJSON[struct {
		Target    api.ReviewTarget `json:"target"`
		Epoch     string           `json:"epoch"`
		Query     string           `json:"query"`
		Reference *struct {
			EnvironmentID string   `json:"environmentId"`
			ThreadIDs     []string `json:"threadIds"`
		} `json:"reference"`
	}](w, r)
	if !ok {
		return
	}
	if !api.ValidUUID(in.Epoch) || !api.ValidConversationID(in.Target.Thread) || len([]rune(in.Query)) > 200 || strings.ContainsRune(in.Query, 0) {
		reviewError(w, review.ErrInvalid)
		return
	}
	ref := in.Reference
	if ref != nil && (in.Query != "" || !api.ValidConversationID(ref.EnvironmentID) || len(ref.ThreadIDs) == 0 ||
		len(ref.ThreadIDs) > 64) {
		reviewError(w, review.ErrInvalid)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	socket, err := g.managedActor(ctx, in.Target)
	if err != nil {
		reviewError(w, err)
		return
	}
	controls, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "review-controls"})
	if err == nil && !threadReferenceScope(controls, in.Target.Thread, in.Epoch) {
		err = review.ErrStale
	}
	if err != nil {
		reviewError(w, err)
		return
	}
	if controls.EnvironmentID != g.machine.String() {
		reviewError(w, review.ErrStale)
		return
	}
	type result struct {
		Threads     []api.ReviewThreadRef `json:"threads"`
		Unavailable []string              `json:"unavailableEnvironmentIds,omitempty"`
	}
	out := result{Threads: []api.ReviewThreadRef{}}
	if ref != nil {
		// A foreign or malformed link must leave valid siblings resolvable.
		ids := slices.DeleteFunc(ref.ThreadIDs, func(id string) bool { return !api.ValidUUID(id) })
		if len(ids) == 0 {
			reviewResult(w, out, nil)
			return
		}
		page, err := g.referenceHost(ctx, api.HostThreadReferenceQuery{
			SourceEnvironment: g.machine.String(), SourceThread: in.Target.Thread,
			Environment: ref.EnvironmentID, ThreadIDs: ids,
		})
		if err == nil {
			for _, row := range page.Threads {
				if row.EnvironmentID == ref.EnvironmentID && slices.Contains(ids, row.ThreadID) {
					out.Threads = append(out.Threads, row)
				}
			}
		}
		reviewResult(w, out, err)
		return
	}
	if strings.TrimSpace(in.Query) == "" {
		reviewResult(w, out, nil)
		return
	}
	local, _ := g.fleet.Watch()
	// Each peer receives the same clock for recency. Its own account supplies
	// the eligible candidates, including visibility of the composing thread.
	q := api.HostThreadReferenceQuery{SourceEnvironment: g.machine.String(), SourceThread: in.Target.Thread, Environment: g.machine.String(), Query: in.Query, Now: time.Now().UnixMilli()}
	here, err := g.sessions.HostThreadReferences(ctx, q)
	if err != nil {
		reviewError(w, err)
		return
	}
	pages := make([]api.HostThreadReferences, len(local.Machines)+1)
	pages[0] = here
	var reads sync.WaitGroup
	for i, m := range local.Machines {
		if m.Machine == local.Machine {
			continue
		}
		target := local.Route(m)
		reads.Go(func() {
			peerQuery := q
			peerQuery.Environment = m.Machine
			if target.Origin != "" {
				pages[i+1], _ = g.peers.ReadHostThreadReferences(ctx, target, peerQuery)
			}
		})
	}
	reads.Wait()
	strong := slices.ContainsFunc(pages, func(page api.HostThreadReferences) bool { return page.HasStrong })
	var matches []api.ThreadMatch
	for i, page := range pages {
		if i > 0 && page.EnvironmentID == "" && local.Machines[i-1].Machine != local.Machine {
			out.Unavailable = append(out.Unavailable, local.Machines[i-1].Machine)
		}
		for _, m := range page.Matches {
			score := m.Loose
			if strong {
				score = m.Exact
			}
			if score == nil {
				continue
			}
			m.Exact = score
			matches = append(matches, m)
		}
	}
	slices.SortStableFunc(matches, func(a, b api.ThreadMatch) int {
		if c := cmp.Compare(b.Exact.Class, a.Exact.Class); c != 0 {
			return c
		}
		if a.Exact.Whole != b.Exact.Whole {
			if a.Exact.Whole {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.Exact.Score, a.Exact.Score)
	})
	for _, m := range matches[:min(5, len(matches))] {
		out.Threads = append(out.Threads, m.Ref)
	}
	reviewResult(w, out, nil)
}

func (g *Gateway) referenceHost(ctx context.Context, query api.HostThreadReferenceQuery) (api.HostThreadReferences, error) {
	if query.Environment == g.machine.String() {
		return g.sessions.HostThreadReferences(ctx, query)
	}
	local, _ := g.fleet.Watch()
	for _, m := range local.Machines {
		if m.Machine != query.Environment {
			continue
		}
		if target := local.Route(m); target.Origin != "" {
			if page, ok := g.peers.ReadHostThreadReferences(ctx, target, query); ok {
				return page, nil
			}
		}
	}
	return api.HostThreadReferences{}, review.ErrMissing
}

func (g *Gateway) verifyThreadReferences(ctx context.Context, source api.ReviewTarget, refs []api.ReviewThreadReference) bool {
	groups := map[string][]string{}
	for _, ref := range refs {
		if !slices.Contains(groups[ref.EnvironmentID], ref.ThreadID) {
			groups[ref.EnvironmentID] = append(groups[ref.EnvironmentID], ref.ThreadID)
		}
	}
	for host, ids := range groups {
		query := api.HostThreadReferenceQuery{Environment: host, SourceEnvironment: source.Session.Machine, SourceThread: source.Thread, ThreadIDs: ids}
		page, err := g.referenceHost(ctx, query)
		if err != nil || len(page.Threads) != len(ids) {
			return false
		}
		for _, ref := range refs {
			if ref.EnvironmentID == host && !slices.Contains(page.Threads, api.ReviewThreadRef{EnvironmentID: host, ThreadID: ref.ThreadID, Title: ref.Title}) {
				return false
			}
		}
	}
	return true
}

func (g *Gateway) hostThreadReferences(w http.ResponseWriter, r *http.Request) {
	member, err := g.fleet.Authenticate(r)
	if err != nil || member.Kind != "computer" {
		writeError(w, errorUnauthenticated)
		return
	}
	q, ok := decodeJSON[api.HostThreadReferenceQuery](w, r)
	if !ok {
		return
	}
	if q.SourceEnvironment != member.Machine || q.Environment != g.machine.String() || !api.ValidUUID(q.SourceThread) ||
		len(q.ThreadIDs) > 64 || slices.ContainsFunc(q.ThreadIDs, func(id string) bool { return !api.ValidUUID(id) }) ||
		len([]rune(q.Query)) > 200 || strings.ContainsRune(q.Query, 0) || q.Read && len(q.ThreadIDs) != 1 ||
		len(q.After) > 4096 || q.After != "" && !q.Read || q.Query != "" && len(q.ThreadIDs) != 0 || math.Abs(float64(q.Now)) > 1e15 {
		reviewError(w, review.ErrInvalid)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	result, err := g.sessions.HostThreadReferences(ctx, q)
	reviewResult(w, result, err)
}

// The message receipt binds exactly which references its receiving agent may read.
func (g *Gateway) readAttachedThread(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeJSON[struct {
		After string `json:"after"`
	}](w, r)
	if !ok {
		return
	}
	action, contextID := r.PathValue("action"), r.PathValue("context")
	if !api.ValidUUID(action) || !api.ValidUUID(contextID) || len(req.After) > 4096 {
		reviewError(w, review.ErrInvalid)
		return
	}
	claim, _, err := g.reviews.Input(action, false)
	if err != nil {
		reviewError(w, err)
		return
	}
	if claim.Socket == "" || claim.Mode == "action" || slices.Contains([]string{"invalid", "conflict", "refused"}, claim.Receipt.State) {
		reviewError(w, review.ErrMissing)
		return
	}
	target := claim.Receipt.Target
	refs := claim.ThreadReferences
	if claim.QueueEditAttempted {
		refs, _, err = managedworker.QueueSources(g.stateDir, claim.Socket, claim.Receipt)
		if err != nil {
			reviewError(w, review.ErrMissing)
			return
		}
	}
	for _, ref := range refs {
		if ref.ContextID != contextID {
			continue
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		result, err := g.referenceHost(ctx, api.HostThreadReferenceQuery{SourceEnvironment: target.Session.Machine, SourceThread: target.Thread, Environment: ref.EnvironmentID, ThreadIDs: []string{ref.ThreadID}, Read: true, After: req.After})
		if err != nil || result.Page == nil || result.Page.Thread.ThreadID != ref.ThreadID || result.Page.Thread.EnvironmentID != ref.EnvironmentID {
			reviewError(w, review.ErrMissing)
			return
		}
		reviewResult(w, result.Page, nil)
		return
	}
	reviewError(w, review.ErrMissing)
}
