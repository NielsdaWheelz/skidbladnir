package sessionui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

func closeProgress(plan *api.ClosePlan, receipt fleetclient.CloseReceipt, hosts map[string]string) []string {
	if plan == nil || len(plan.Members) == 0 {
		return nil
	}
	lines := make([]string, len(plan.Members))
	counts := make(map[string]int, len(plan.Members))
	for i, member := range plan.Members {
		address := member.Target.Address
		name := displaytext.SingleLine(cmp.Or(member.Name, string(address.Instance)))
		host := displaytext.SingleLine(cmp.Or(hosts[address.Host], address.Host))
		lines[i] = name + " on " + host
		counts[lines[i]]++
	}
	for i, label := range lines {
		if counts[label] > 1 {
			lines[i] += " · " + string(plan.Members[i].Target.Address.Instance)
		}
	}
	closed, terminals := receipt.Ended(), receipt.TerminalOnly()
	for i, member := range plan.Members {
		state := "not confirmed closed"
		if slices.Contains(closed, member.Target) {
			state = "closed"
		} else if slices.Contains(terminals, member.Target) {
			state = "terminal closed · conversation exit unconfirmed"
		} else if reason, ok := receipt.Refusal(member.Target); ok {
			state = "close not sent"
			if reason != "" {
				state += " · " + strings.ReplaceAll(reason, "_", " ")
			}
		}
		lines[i] += " · " + state
	}
	for _, omitted := range plan.Omitted {
		host := displaytext.SingleLine(cmp.Or(hosts[omitted.At.Host], omitted.At.Host))
		lines = append(lines, fmt.Sprintf("%s · %d unresolved family links left alone", host, omitted.Count))
	}
	return lines
}
