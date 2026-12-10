package sessionui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

// The session report describes the enrolled account's measured allowance.
// Its reader names the account in its own form above these lines.
func ConversationUsageLines(view api.QuotaProfileView, now time.Time) []string {
	if view.State != api.QuotaReady {
		return []string{"allowance unavailable for this account"}
	}
	if view.Provider == "Claude" {
		if view.ClaudeUsage == nil {
			return []string{"allowance unavailable for this account"}
		}
		return claudeQuotaText(nil, view.ClaudeUsage, now)
	}
	return codexQuotaWindows(nil, view, now)
}

func codexQuotaWindows(lines []string, view api.QuotaProfileView, now time.Time) []string {
	appendWindow := func(label string, used float64, reset *time.Time, at time.Time) {
		text := fmt.Sprintf("%s · %d%% left · %s · %s", label, percentLeft(used), quotaDeadline(reset, now), quotaAge(now.Sub(at)))
		if !slices.Contains(lines, text) {
			lines = append(lines, text)
		}
	}
	if view.FiveHour != nil {
		appendWindow("5h", view.FiveHour.UsedPercent, view.FiveHour.ResetsAt, view.WindowsAt)
	}
	if view.SevenDay != nil {
		appendWindow("7d", view.SevenDay.UsedPercent, view.SevenDay.ResetsAt, view.WindowsAt)
	}
	for _, meter := range view.Meters {
		label := meter.Label
		if label == "codex" {
			label = ""
		} else if label != "" {
			label += " "
		}
		for _, window := range meter.Windows {
			appendWindow(label+quotaDuration(window.DurationMinutes), window.UsedPercent, window.ResetsAt, meter.MeasuredAt)
		}
	}
	return lines
}

func claudeQuotaText(lines []string, reading *api.QuotaClaudeView, now time.Time) []string {
	for _, entry := range []struct {
		label  string
		window api.ClaudeWindow
	}{{"5h", reading.FiveHour}, {"7d", reading.SevenDay}, {"fable 7d", reading.FableSevenDay}} {
		window := entry.window
		if window.Usage == nil && window.Reset == nil {
			continue
		}
		amount, reset := "amount unavailable", "refill time unavailable"
		if window.Usage != nil {
			amount = fmt.Sprintf("%d%% left · %s", percentLeft(window.Usage.UsedPercent), quotaAge(now.Sub(window.Usage.FetchedAt)))
		}
		if window.Reset != nil {
			reset = "refill cleared"
			if window.Reset.ResetsAt != nil {
				reset = quotaDeadline(window.Reset.ResetsAt, now)
			}
			reset += " · " + quotaAge(now.Sub(window.Reset.FetchedAt))
		}
		lines = append(lines, entry.label+" · "+amount+" · "+reset)
	}
	return lines
}

func quotaLocalTime(instant time.Time) string {
	return instant.Local().Format("2006-01-02 15:04:05.999999999 -07:00 MST")
}

func quotaDeadline(reset *time.Time, reference time.Time) string {
	if reset == nil {
		return "refill time unavailable"
	}
	when := quotaLocalTime(*reset)
	if !reset.After(reference) {
		return "refill passed · " + when
	}
	return "refills " + when + " · in " + displaytext.Countdown(reset.Sub(reference), reference)
}

func quotaAge(age time.Duration) string {
	if age < time.Minute {
		return "<1m old"
	}
	return displaytext.Countdown(age, time.Time{}) + " old"
}

func quotaDuration(minutes int) string {
	switch {
	case minutes > 0 && minutes%(24*60) == 0:
		return fmt.Sprintf("%dd", minutes/(24*60))
	case minutes > 0 && minutes%60 == 0:
		return fmt.Sprintf("%dh", minutes/60)
	case minutes > 0:
		return fmt.Sprintf("%dm", minutes)
	default:
		return "unknown window"
	}
}

func quotaAccount(account, workspace, plan string) string {
	var labels []string
	for _, label := range []string{account, workspace, plan} {
		if label != "" && !slices.Contains(labels, label) {
			labels = append(labels, label)
		}
	}
	if len(labels) == 0 {
		return "account details unavailable"
	}
	return strings.Join(labels, " · ")
}
