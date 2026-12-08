package sessionui

import (
	"context"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// Submit once. The receipt and the inventory that reveals its target can
// arrive independently, and both can outlive the submitting request.
func createAgent(ctx context.Context, client *fleetclient.Client, request fleetclient.Request, label string) fleetclient.Result {
	out := fleetclient.StartResult{Label: label, Machine: request.MachineID.String(), LaunchID: request.ID,
		Creation: "not_sent", Prompt: "not_requested"}
	finish := func() fleetclient.Result { return fleetclient.Result{OK: true, Value: out} }
	if _, scoped := api.ParseOperationKey(request.ID); !scoped {
		if request.Observe {
			out.Failure = fleetclient.Failed("select_original_operation", "not_sent").Error
			return finish()
		}
		caps, err := client.LifecycleCapabilities(ctx, out.Machine)
		if err != nil {
			out.Failure = fleetclient.Failed("host_scope_unavailable", "not_sent").Error
			return finish()
		}
		request.ID = (api.OperationKey{Incarnation: caps.StoreIncarnation, ID: request.ID}).String()
		out.LaunchID = request.ID
	}
	result := client.Execute(ctx, request)
	unresolved := func(result fleetclient.Result) bool {
		if !result.OK {
			return result.Error.Dispatch == "unknown" || request.Observe && !accessRejected(result.Error)
		}
		birth := result.Value.(fleetclient.ManagedLaunch)
		out.NativeArchiveRestored = out.NativeArchiveRestored || birth.NativeArchiveRestored
		switch birth.State {
		case "created", "reattached", "refused":
			return false
		default:
			return true
		}
	}
	if unresolved(result) {
		check, cancel := context.WithTimeout(ctx, fleetclient.Timeout)
		defer cancel()
		request.Observe = true
		for check.Err() == nil {
			result = client.Execute(check, request)
			if !unresolved(result) || !waitLaunchCheck(check) {
				break
			}
		}
	}
	lost := func() fleetclient.Result {
		out.Creation = "unknown"
		out.Failure = fleetclient.Failed("launch_unresolved", "unknown").Error
		if out.NativeArchiveRestored {
			out.Failure.Message = "native archive restored"
		}
		return finish()
	}
	if !result.OK {
		if request.Observe {
			return lost()
		}
		out.Failure = result.Error
		return finish()
	}
	birth := result.Value.(fleetclient.ManagedLaunch)
	out.LaunchReason = birth.Reason
	switch birth.State {
	case "refused":
		if birth.AdmissionFailure != nil {
			return lost()
		}
		out.InspectionRef = birth.InspectionRef
		out.Failure = birth.Refusal()
		return finish()
	case "created", "reattached":
		out.Creation, out.Target, out.Handle = "created", birth.Ref, birth.Handle
		if birth.AdmissionFailure != nil {
			out.Failure = fleetclient.Failed("launch_parent_unconfirmed", "not_sent").Error
			return finish()
		}
		if birth.Ref.IsZero() {
			out.Failure = fleetclient.Failed("native_target_unverified", "not_sent").Error
			return finish()
		}
		if birth.Live != nil {
			observed := fleetclient.ObservedLifecycleLaunch(*birth.Live, request.Name, request.CWD, request.Group.String())
			observed.Label = label
			out.Terminal = &observed
		} else {
			out.Terminal = observeCreatedSession(ctx, client, birth.Ref.Reference, birth.Interface)
		}
		if out.Terminal == nil {
			out.Failure = fleetclient.Failed("launch_open_pending", "not_sent").Error
		}
		return finish()
	default:
		return lost()
	}
}

func waitLaunchCheck(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(time.Second):
		return true
	}
}

func observeCreatedSession(ctx context.Context, client *fleetclient.Client, ref fleetclient.Reference, mode api.LaunchMode) *fleetclient.ObservedSession {
	ctx, cancel := context.WithTimeout(ctx, fleetclient.Timeout)
	defer cancel()
	for ctx.Err() == nil {
		result := client.InventoryMachine(ctx, ref.Machine)
		if result.OK {
			peer := result.Value.(fleetclient.Peer)
			for _, row := range peer.Sessions {
				if row.Ref.Reference != ref {
					continue
				}
				// A native terminal can open as soon as its exact pane
				// generation exists, even while its agent is starting.
				if mode == api.LaunchNative && ref.Generation != "" && row.Open.Kind == "terminal" ||
					mode == api.LaunchManaged && managedSession(row) {
					return &fleetclient.ObservedSession{Label: peer.Label, Machine: peer.Machine,
						ObservedAt: peer.ObservedAt.Format(time.RFC3339Nano), Session: row}
				}
			}
		} else if accessRejected(result.Error) {
			return nil
		}
		if !waitLaunchCheck(ctx) {
			break
		}
	}
	return nil
}
