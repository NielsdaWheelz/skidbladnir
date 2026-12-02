package sessionui

import (
	"cmp"
	"context"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// A managed launch owns its UUID from the first submission. After an uncertain
// write, check the recorded birth and its exact returned pane without repeating it.
func createAgent(ctx context.Context, client *fleetclient.Client, request fleetclient.Request, label string) fleetclient.Result {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out := fleetclient.StartResult{Label: label, Machine: request.MachineID.String(), LaunchID: request.ID,
		Creation: "not_sent", Prompt: "not_requested"}
	finish := func() fleetclient.Result { return fleetclient.Result{OK: true, Value: out} }
	result := client.Execute(ctx, request)
	unresolved := func(result fleetclient.Result) bool {
		if !result.OK {
			return result.Error.Dispatch == "unknown"
		}
		switch result.Value.(fleetclient.ManagedLaunch).State {
		case "created", "reattached", "refused":
			return false
		default:
			return true
		}
	}
	if !request.Observe && unresolved(result) {
		request.Observe = true
		result = client.Execute(ctx, request)
	}
	lost := func() fleetclient.Result {
		out.Creation = "unknown"
		out.Failure = fleetclient.Failed("launch_unresolved", "unknown").Error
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
	switch birth.State {
	case "refused":
		if birth.AdmissionFailure != nil {
			return lost()
		}
		out.InspectionRef = birth.InspectionRef
		out.Failure = &fleetclient.Failure{Code: "launch_refused", Dispatch: "not_sent", Message: cmp.Or(birth.Message, birth.Reason)}
		return finish()
	case "created", "reattached":
		if birth.AdmissionFailure != nil {
			return lost()
		}
		info := client.Execute(ctx, fleetclient.Request{Operation: "info", Ref: birth.Ref.Reference})
		if !info.OK {
			return lost()
		}
		observed := info.Value.(fleetclient.ObservedSession)
		if observed.Session.Ref.Reference != birth.Ref.Reference || observed.Session.Agent == nil {
			return lost()
		}
		out.Creation, out.Target, out.Handle, out.Terminal = "created", birth.Ref, birth.Handle, &observed
		return finish()
	default:
		return lost()
	}
}
