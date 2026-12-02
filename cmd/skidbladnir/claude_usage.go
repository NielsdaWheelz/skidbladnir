package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/appdir"
	"github.com/NielsdaWheelz/skidbladnir/internal/claudeusage"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/quota"
)

// The managed Claude formatter calls this locally, including outside tmux.
func writeClaudeUsage(out, diagnostics io.Writer) error {
	configDir := os.Getenv("CLAUDE_CONFIG_DIR")
	report := quota.ReadClaudeCache(configDir)
	if report.Account == "" {
		return nil
	}
	// The formatter stays local even when every fleet gateway is offline.
	state, historyErr := appdir.State()
	if historyErr == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		defer cancel()
		report, historyErr = claudeusage.Remember(ctx, state, report)
		if local, err := fleet.ReadLocal(state); err == nil {
			home, _ := os.UserHomeDir()
			if configDir == "" && home != "" {
				configDir = filepath.Join(home, ".claude")
			}
			key := agentruntime.MatchProfile(agentruntime.ResolveProfiles(local.Settings, home), agentruntime.ProviderClaude,
				map[string]string{"CLAUDE_CONFIG_DIR": configDir})
			if key != "" {
				bindings, err := quota.LoadBindings(state)
				if err != nil {
					fmt.Fprintln(diagnostics, "claude usage binding unavailable")
				}
				_, conflict := quota.BoundAccount(quota.CurrentBindings(local, bindings), api.QuotaProfile{Key: string(key), Provider: "Claude"})
				if conflict {
					_, err := fmt.Fprintln(out, "account conflict")
					return err
				}
			}
		}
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
