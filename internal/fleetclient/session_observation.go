package fleetclient

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/auth"
)

// ObserveSession reads the selection on its owning host.
func (client *Client) ObserveSession(ctx context.Context, ref Reference) (ObservedSession, *Failure) {
	if !ref.valid() {
		return ObservedSession{}, Failed("SessionIdentityMismatch", "not_sent").Error
	}
	host, found := client.peerByMachine(ref.Machine)
	if !found {
		return ObservedSession{}, Failed("machine_unknown", "not_sent").Error
	}
	in := api.SessionObservationRequest{Target: ref.Target(), Generation: ref.Generation}
	body, _ := json.Marshal(in)
	route := wireRoute{method: http.MethodPost, path: api.SessionObservationPath, status: http.StatusOK}
	encoded, failure := client.exchange(ctx, host, "observe-session", route, body, MaximumInventoryBytes)
	if failure != nil {
		// Stock gateways answer unrecognized routes with InvalidRequest.
		// Keep exact read-only selection working while peers are updated.
		status, message := auth.AdmissionInvalid.Response()
		if failure.fromGateway && failure.HTTPStatus == status && failure.Code == string(auth.AdmissionInvalid) && failure.Message == message ||
			failure.HTTPStatus == http.StatusNotFound && !failure.fromGateway {
			list := client.InventoryMachine(ctx, ref.Machine)
			if !list.OK {
				return ObservedSession{}, list.Error
			}
			peer := list.Value.(Peer)
			for _, row := range peer.Sessions {
				if row.Ref.SessionEqual(ref) && (row.Ref.Reference == ref ||
					ref.Root == "" && ref.Generation == "" && row.ActivePaneID == ref.PaneID ||
					ref.Root == "" && slices.ContainsFunc(row.RawPanes, func(p api.RawPane) bool {
						return p.PaneID == ref.PaneID && (ref.Generation == "" || ref.Generation == p.Generation)
					})) {
					return ObservedSession{Label: peer.Label, Machine: peer.Machine, ObservedAt: peer.ObservedAt.Format(time.RFC3339Nano), Session: row}, nil
				}
			}
			return ObservedSession{}, Failed("TerminalTargetChanged", "not_sent").Error
		}
		return ObservedSession{}, failure
	}
	var wire api.ObservedSession
	if json.Unmarshal(encoded, &wire) != nil || wire.ObservedAt.IsZero() || !in.Matches(wire.Session) {
		return ObservedSession{}, Failed("protocol_error", "not_sent").Error
	}
	row, ok := clientSession(wire.Session, host.Machine)
	if !ok {
		return ObservedSession{}, Failed("protocol_error", "not_sent").Error
	}
	return ObservedSession{Label: host.Label, Machine: host.Machine, ObservedAt: wire.ObservedAt.Format(time.RFC3339Nano), Session: row}, nil
}
