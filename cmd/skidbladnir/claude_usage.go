package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/claudeusage"
	"github.com/NielsdaWheelz/skidbladnir/internal/install"
	"github.com/NielsdaWheelz/skidbladnir/internal/quota"
)

// The managed Claude formatter calls this locally, including outside tmux.
func writeClaudeUsage(out, diagnostics io.Writer) error {
	report := quota.ReadClaudeCache(os.Getenv("CLAUDE_CONFIG_DIR"))
	if report.Account == "" {
		return nil
	}
	// The formatter stays local even when every fleet gateway is offline.
	dirs, historyErr := install.Paths()
	if historyErr == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		defer cancel()
		report, historyErr = claudeusage.Remember(ctx, dirs.State, report)
	}
	if historyErr != nil {
		fmt.Fprintln(diagnostics, "claude usage history unavailable")
	}
	now := time.Now()
	var parts []string
	for _, item := range []struct {
		label  string
		window api.ClaudeWindow
	}{
		{"5h", report.FiveHour},
		{"7d", report.SevenDay},
		{"fable", report.FableSevenDay},
	} {
		if amount := item.window.Usage; amount != nil {
			label := item.label + " " + strconv.Itoa(int(amount.UsedPercent)) + "%"
			if age := claudeusage.StaleAge(now.Sub(amount.FetchedAt)); age != "" {
				label += " (" + age + " old)"
			}
			parts = append(parts, label)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	_, err := fmt.Fprintln(out, strings.Join(parts, " · "))
	return err
}
