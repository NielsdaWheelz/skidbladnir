package fleetclient

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"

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
	if failure != nil || json.Unmarshal(data, &result) != nil || result.Machine != target.Machine || !slices.Contains(query.EnvironmentIDs, result.EnvironmentID) || result.Threads == nil || len(result.Threads) > 50 {
		return api.HostThreadReferences{}, false
	}
	for _, row := range result.Threads {
		if row.EnvironmentID != result.EnvironmentID || !api.ValidT3ID(row.ThreadID) || row.Title == "" {
			return api.HostThreadReferences{}, false
		}
	}
	return result, true
}
