package agentcli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

func renderOrchestrationStart(c command, start api.OrchestrationStart, stdout, stderr io.Writer) int {
	birth := start.Birth()
	first, prompted := start.FirstInput()
	if c.json {
		if err := json.NewEncoder(stdout).Encode(api.OrchestrationOK(start)); err != nil {
			return 1
		}
	} else {
		fmt.Fprintln(stderr, "launch", birth.Receipt.Phase, "·", birth.Receipt.Operation.String())
		if birth.Receipt.Reason != "" {
			fmt.Fprintln(stderr, displaytext.SingleLine(birth.Receipt.Reason))
		}
		if birth.Saved != nil {
			saved, _ := api.EncodeLifecycleReference(*birth.Saved)
			fmt.Fprintln(stdout, "conversation", saved)
		}
		if birth.Receipt.Target != nil {
			live, _ := api.EncodeLifecycleReference(*birth.Receipt.Target)
			fmt.Fprintln(stdout, "live", live)
		}
		if prompted {
			ref, _ := first.Subject.Ref()
			fmt.Fprintln(stdout, "input", ref)
			fmt.Fprintln(stderr, "first input", first.Admission.Kind(), displaytext.SingleLine(first.Admission.Reason()))
		}
		if task, ok := start.Task(); ok {
			ref, _ := task.Ref()
			fmt.Fprintln(stdout, "task", ref)
		}
	}
	if birth.Receipt.Phase != api.LaunchOpened {
		return 1
	}
	if prompted {
		switch first.Admission.Kind() {
		case "queued", "accepted", "steered":
			return 0
		default:
			return 1
		}
	}
	return 0
}
