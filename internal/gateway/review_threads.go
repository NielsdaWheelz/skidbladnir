package gateway

import (
	"context"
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
	if !api.ValidUUID(from.Epoch) || !api.ValidT3ID(from.EnvironmentID) || !api.ValidT3ID(target.Thread) {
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
	return api.ReviewAsideSetup{Machine: target.Session.Machine, Supervisor: target.Session, Profile: target.Profile,
		Account: target.Account, Provider: target.Foreground.Provider, CWD: bound.Workspace, Model: bound.Model}, nil
}

// The worker handshake pins the execution backend. Controls pin its live scope.
func threadReferenceScope(controls managedworker.Response, thread, epoch string) bool {
	return controls.SessionProtocol == api.ManagedSessionProtocol && controls.Thread == thread &&
		controls.Epoch == epoch && api.ValidT3ID(controls.EnvironmentID)
}

func (g *Gateway) reviewThreadReferences(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeJSON[struct {
		Target api.ReviewTarget `json:"target"`
		Epoch  string           `json:"epoch"`
		Query  string           `json:"query"`
	}](w, r)
	if !ok {
		return
	}
	if !api.ValidUUID(in.Epoch) || !api.ValidT3ID(in.Target.Thread) || len([]rune(in.Query)) > 200 || strings.ContainsRune(in.Query, 0) {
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
	rows, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "review-thread-references", Thread: in.Target.Thread, Epoch: in.Epoch, Query: &in.Query})
	if err == nil && (rows.State != "ready" || rows.Thread != in.Target.Thread || rows.Epoch != in.Epoch || rows.EnvironmentID != controls.EnvironmentID) {
		err = review.ErrStale
	}
	if err != nil {
		reviewError(w, err)
		return
	}
	threads := rows.Threads
	var missing []string
	if len(rows.LinkedEnvironments) != 0 && in.Query != "" {
		local, _ := g.fleet.Watch()
		scoped := api.HostThreadReferenceQuery{EnvironmentIDs: rows.LinkedEnvironments, Query: in.Query}
		var reads sync.WaitGroup
		results := make([]api.HostThreadReferences, len(local.Machines))
		for i, machine := range local.Machines {
			if target := local.Route(machine); target.Machine != local.Machine && target.Origin != "" {
				reads.Go(func() { results[i], _ = g.peers.ReadHostThreadReferences(ctx, target, scoped) })
			}
		}
		reads.Wait()
		found := make(map[string]bool)
		for _, peer := range results {
			if peer.EnvironmentID == "" || found[peer.EnvironmentID] {
				continue
			}
			if len(peer.Threads) == 0 {
				found[peer.EnvironmentID] = true
				continue
			}
			verified, err := managedworker.Call(ctx, socket, managedworker.Request{
				Op: "review-thread-references", Thread: in.Target.Thread, Epoch: in.Epoch, Query: &in.Query, ThreadCandidates: peer.Threads,
			})
			if err != nil || verified.State != "ready" || verified.EnvironmentID != rows.EnvironmentID || verified.Thread != in.Target.Thread || verified.Epoch != in.Epoch {
				continue
			}
			found[peer.EnvironmentID] = !slices.Contains(verified.UnavailableEnvironments, peer.EnvironmentID)
			threads = append(threads, verified.Threads...)
		}
		for _, id := range rows.LinkedEnvironments {
			if !found[id] {
				missing = append(missing, id)
			}
		}
	}
	reviewResult(w, struct {
		Threads     []api.ReviewThreadRef `json:"threads"`
		Unavailable []string              `json:"unavailableEnvironmentIds,omitempty"`
	}{threads, missing}, nil)
}

func (g *Gateway) hostThreadReferences(w http.ResponseWriter, r *http.Request) {
	member, err := g.fleet.Authenticate(r)
	if err != nil || member.Kind != "computer" {
		writeError(w, errorUnauthenticated)
		return
	}
	query, ok := decodeJSON[api.HostThreadReferenceQuery](w, r)
	if !ok {
		return
	}
	if len(query.EnvironmentIDs) == 0 || len(query.EnvironmentIDs) > 128 || len([]rune(query.Query)) > 200 || strings.ContainsRune(query.Query, 0) || slices.ContainsFunc(query.EnvironmentIDs, func(s string) bool { return !api.ValidT3ID(s) }) {
		reviewError(w, review.ErrInvalid)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	result, err := g.sessions.HostThreadReferences(ctx, query)
	reviewResult(w, result, err)
}
