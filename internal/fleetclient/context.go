package fleetclient

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// Current gives the observed execution context or derives it from this row.
func (row Row) Current() ExecutionContext {
	session := &row.Session
	if session.Execution != nil {
		return *session.Execution
	}
	if session.Connection != nil {
		return ExecutionContext{Kind: "remoteUnknown"}
	}
	result := ExecutionContext{Kind: "local", Machine: row.Machine, Label: row.Label, CWD: session.CWD}
	if session.Agent != nil {
		result.Agent = &api.ContextAgent{Provider: session.Agent.Provider, Profile: session.Agent.Profile, Label: session.Agent.Label}
	}
	return result
}

// EnrichContexts writes display context into each remote row: where
// its connection chain ends (≤8 hops, cycle stop, 2 s), else remoteUnknown.
// The caller gives this pass exclusive access to rows until it returns. Only
// Execution changes. The peer headers supply availability and are read-only;
// their session slices are never read. Each connection id is asked once per pass.
func (client *Client) EnrichContexts(parent context.Context, rows []Session, peers []Peer) {
	first := slices.IndexFunc(rows, func(row Session) bool { return row.Connection != nil })
	if first < 0 {
		return
	}
	rows = rows[first:]
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	var lookups sync.Map // connection id -> func() (peer, *api.TerminalContext)
	skip := make(map[string]bool, len(peers))
	for _, peer := range peers {
		skip[peer.Machine] = peer.Error != nil && !peer.OK
	}
	var pending sync.WaitGroup
	for index, session := range rows {
		if session.Connection == nil {
			continue
		}
		pending.Go(func() {
			execution := ExecutionContext{Kind: "remoteUnknown"}
			defer func() { rows[index].Execution = &execution }()
			seen := make(map[string]bool)
			id := session.Connection.ID
			for depth := 0; depth < 8 && id != ""; depth++ {
				if seen[id] || ctx.Err() != nil {
					return
				}
				seen[id] = true
				key := id
				lookup, _ := lookups.LoadOrStore(key, sync.OnceValues(func() (peer, *api.TerminalContext) { return client.lookupContext(ctx, key, skip) }))
				target, remote := lookup.(func() (peer, *api.TerminalContext))()
				if remote == nil {
					return
				}
				if remote.Connection != nil {
					id = remote.Connection.ID
					continue
				}
				execution = ExecutionContext{Kind: "remote", Machine: target.Machine, Label: target.Label, CWD: remote.CWD}
				if remote.Agent != nil {
					agent := *remote.Agent
					if agent.Label == "" {
						agent.Label = agent.Profile
					}
					execution.Agent = &agent
				}
				return
			}
		})
	}
	pending.Wait()
}

// lookupContext asks every peer not skipped for one connection id. Exactly one
// answering peer is a match; none or several is not found (nil).
func (client *Client) lookupContext(ctx context.Context, id string, skip map[string]bool) (peer, *api.TerminalContext) {
	peers := client.peerSnapshot()
	answers := make([]*api.TerminalContext, len(peers))
	var pending sync.WaitGroup
	for index, target := range peers {
		if skip[target.Machine] {
			continue
		}
		pending.Go(func() {
			result := client.call(ctx, target, "terminal_context", id, nil)
			if result.OK {
				answer := result.Value.(api.TerminalContext)
				answers[index] = &answer
			}
		})
	}
	pending.Wait()
	match := -1
	for index, answer := range answers {
		if answer == nil {
			continue
		}
		if match != -1 {
			return peer{}, nil
		}
		match = index
	}
	if match == -1 {
		return peer{}, nil
	}
	return peers[match], answers[match]
}
