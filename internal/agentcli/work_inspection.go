package agentcli

import (
	"fmt"
	"io"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

func printWorkInspection(w io.Writer, in api.ReviewWorkInspection) {
	write := func(label, text string) {
		if text == "" {
			return
		}
		fmt.Fprintln(w, label)
		for _, line := range strings.Split(text, "\n") {
			fmt.Fprintln(w, displaytext.SingleLine(line))
		}
	}
	for _, row := range in.Work {
		label := row.Kind + " " + row.Label + " · " + row.State + " · " + row.ID
		if row.ParentID != "" {
			label += " · parent " + row.ParentID
		}
		fmt.Fprintln(w, displaytext.SingleLine(label))
		write("progress", row.Detail)
		write("output", row.Output)
	}
	write("run script", in.Script)
	write("workflow result", in.Result)
	write("workflow error", in.Error)
	if len(in.Logs) != 0 {
		write("workflow log", strings.Join(in.Logs, "\n"))
	}
	if len(in.Omissions) != 0 {
		write("unavailable", strings.Join(in.Omissions, "\n"))
	}
}
