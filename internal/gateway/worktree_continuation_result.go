package gateway

import (
	"encoding/json"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

// Called after the host has matched the input, payload, digest and receiving
// writer. The compact receipt survives the removal of the dispatch marker.
func recordWorktreeContinuation(dir, id string, prior api.ReviewReceipt) error {
	result := map[string]string{"actionId": prior.ActionID}
	switch prior.State {
	case "queued":
		result["status"], result["delivery"] = "scheduled", "queued"
	case "accepted":
		result["status"], result["delivery"] = "scheduled", "started"
	case "refused", "invalid", "conflict", "failed", "interrupted":
		result["status"], result["detail"] = "failed", prior.Reason
		if result["detail"] == "" {
			result["detail"] = prior.State
		}
	default:
		result["status"] = "unknown"
	}
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(filepath.Join(dir, id+".receipt"), data)
}
