package fleetclient

import (
	"context"
	"encoding/json"
	"math"
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
)

func (client *Client) ReadHostThreadReferences(ctx context.Context, target fleet.Target, query api.HostThreadReferenceQuery) (api.HostThreadReferences, bool) {
	body, err := json.Marshal(query)
	if err != nil {
		return api.HostThreadReferences{}, false
	}
	data, failure := client.exchange(ctx, peer{Target: target}, "host_thread_references", wireRoute{http.MethodPost, api.HostThreadReferencesPath, false, http.StatusOK}, body, MaximumInventoryBytes)
	var result api.HostThreadReferences
	if failure != nil || json.Unmarshal(data, &result) != nil || result.Machine != target.Machine || result.EnvironmentID != query.Environment || result.EnvironmentID != target.Machine || result.Threads == nil || len(result.Threads) > 64 || len(result.Matches) > 10 {
		return api.HostThreadReferences{}, false
	}
	for _, row := range result.Threads {
		if row.EnvironmentID != result.EnvironmentID || !api.ValidConversationID(row.ThreadID) || row.Title == "" {
			return api.HostThreadReferences{}, false
		}
	}
	for _, m := range result.Matches {
		if !ValidThreadReference(m.Ref) || m.Ref.EnvironmentID != query.Environment {
			return api.HostThreadReferences{}, false
		}
		for _, score := range []*api.ThreadScore{m.Exact, m.Loose} {
			if score != nil && (score.Class < 0 || score.Class > 3 || score.Score <= 0 || math.IsNaN(score.Score) || math.IsInf(score.Score, 0)) {
				return api.HostThreadReferences{}, false
			}
		}
	}
	if p := result.Page; p != nil && (!query.Read || len(query.ThreadIDs) != 1 || p.Thread.EnvironmentID != query.Environment || p.Thread.ThreadID != query.ThreadIDs[0] || p.Messages == nil) {
		return api.HostThreadReferences{}, false
	}
	return result, true
}

func (client *Client) readReference(ctx context.Context, request Request) Result {
	target, ok := client.managedPeer(request)
	if !ok {
		return Failed("machine_not_found", "not_sent")
	}
	var out api.ThreadReferencePage
	err := client.Review(ctx, target.Machine, http.MethodPost, "/v1/review-inputs/"+request.ID+"/thread-references/"+request.ContextID, struct {
		After string `json:"after,omitempty"`
	}{request.ReferenceAfter}, &out)
	if err != nil {
		return reviewFailure(err)
	}
	if !ValidThreadReference(out.Thread) || out.Messages == nil {
		return Failed("protocol_error", "not_sent")
	}
	return success(out)
}
