package sessionui

import (
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/colorprofile"
)

// The band and the summary line keep the bytes captured from the baseline, the
// two refill heads aside.
func TestUsageBand(t *testing.T) {
	now := time.Date(2026, 12, 9, 15, 10, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	at := func(d time.Duration) *time.Time { instant := now.Add(d); return &instant }
	count := func(n int) *int { return &n }
	// Built in the local zone, the band's date reads the same on every host.
	expiry := time.Date(2026, 12, 30, 12, 0, 0, 0, time.Local)
	profile := func(key, provider, state string) api.QuotaProfileView {
		return api.QuotaProfileView{QuotaProfile: api.QuotaProfile{Key: key, Label: key, Provider: provider}, State: state}
	}

	personal := profile("personal", "Codex", api.QuotaReady)
	personal.FiveHour = &api.QuotaWindow{UsedPercent: 38, ResetsAt: at(2*time.Hour + 13*time.Minute)}
	personal.SevenDay = &api.QuotaWindow{UsedPercent: 20, ResetsAt: at(124 * time.Hour)}
	personal.WindowsAt = ago(2 * time.Minute)
	personal.BankedCount, personal.CountAt = count(2), ago(3*time.Minute)
	personal.ExpiryKnown, personal.NextExpiry, personal.ExpiryAt = true, &expiry, ago(3*time.Minute)

	work := profile("work", "Codex", api.QuotaReady)
	work.FiveHour = &api.QuotaWindow{UsedPercent: 100, ResetsAt: at(41 * time.Minute)}
	work.SevenDay = &api.QuotaWindow{UsedPercent: 44, ResetsAt: at(95 * time.Hour)}
	work.WindowsAt = ago(30 * time.Second)
	work.BankedCount, work.CountAt, work.ExpiryKnown, work.ExpiryAt = count(0), ago(time.Minute), true, ago(time.Minute)

	stale := profile("stale", "Codex", api.QuotaReady)
	stale.FiveHour = &api.QuotaWindow{UsedPercent: 10, ResetsAt: at(-2 * time.Hour)}
	stale.SevenDay = &api.QuotaWindow{UsedPercent: 50, ResetsAt: at(96 * time.Hour)}
	stale.WindowsAt = ago(3 * time.Hour)
	stale.BankedCount, stale.CountAt = count(1), ago(3*time.Hour)
	stale.ExpiryKnown, stale.NextExpiry, stale.ExpiryAt = true, at(-time.Hour), ago(3*time.Hour)

	fable := profile("claude-research-work", "Claude", api.QuotaReady)
	fable.ClaudeUsage = &api.QuotaClaudeView{
		FiveHour:      api.ClaudeWindow{Usage: &api.ClaudeAmount{UsedPercent: 20, FetchedAt: ago(4 * time.Minute)}, Reset: &api.ClaudeReset{ResetsAt: at(3 * time.Hour), FetchedAt: ago(4 * time.Minute)}},
		SevenDay:      api.ClaudeWindow{Usage: &api.ClaudeAmount{UsedPercent: 86, FetchedAt: ago(4 * time.Minute)}, Reset: &api.ClaudeReset{ResetsAt: at(78 * time.Hour), FetchedAt: ago(4 * time.Minute)}},
		FableSevenDay: api.ClaudeWindow{Usage: &api.ClaudeAmount{UsedPercent: 45, FetchedAt: ago(4 * time.Minute)}, Reset: &api.ClaudeReset{ResetsAt: at(78 * time.Hour), FetchedAt: ago(4 * time.Minute)}},
	}

	cleared := profile("claude-research-home", "Claude", api.QuotaReady)
	cleared.ClaudeUsage = &api.QuotaClaudeView{
		FiveHour:      api.ClaudeWindow{Usage: &api.ClaudeAmount{UsedPercent: 70, FetchedAt: ago(2 * time.Minute)}, Reset: &api.ClaudeReset{FetchedAt: ago(2 * time.Minute)}},
		SevenDay:      api.ClaudeWindow{Reset: &api.ClaudeReset{ResetsAt: at(30 * time.Hour), FetchedAt: ago(2 * time.Minute)}},
		FableSevenDay: api.ClaudeWindow{Reset: &api.ClaudeReset{FetchedAt: ago(2 * time.Minute)}},
	}

	conflict := profile("shared", "Codex", api.QuotaAccountConflict)
	conflict.BankedCount, conflict.CountAt = count(3), ago(5*time.Minute)

	// A passed weekly refill quiets a fresh gauge.
	faded := profile("faded", "Codex", api.QuotaReady)
	faded.FiveHour = &api.QuotaWindow{UsedPercent: 30, ResetsAt: at(time.Hour)}
	faded.SevenDay = &api.QuotaWindow{UsedPercent: 41, ResetsAt: at(-10 * time.Minute)}
	faded.WindowsAt = ago(time.Minute)

	// 1% left keeps a half cell; 70h is exactly ten cells of a 24-cell gauge.
	tiny := profile("tiny", "Codex", api.QuotaReady)
	tiny.SevenDay = &api.QuotaWindow{UsedPercent: 99, ResetsAt: at(70 * time.Hour)}
	tiny.WindowsAt = ago(time.Minute)

	// Rounding erases fable's excess over twice the week; its passed refill
	// quiets the underline.
	edge := profile("claude-research-edge", "Claude", api.QuotaReady)
	edge.ClaudeUsage = &api.QuotaClaudeView{
		SevenDay:      api.ClaudeWindow{Usage: &api.ClaudeAmount{UsedPercent: 90, FetchedAt: ago(time.Minute)}, Reset: &api.ClaudeReset{ResetsAt: at(50 * time.Hour), FetchedAt: ago(time.Minute)}},
		FableSevenDay: api.ClaudeWindow{Usage: &api.ClaudeAmount{UsedPercent: 79, FetchedAt: ago(time.Minute)}, Reset: &api.ClaudeReset{ResetsAt: at(-10 * time.Minute), FetchedAt: ago(time.Minute)}},
	}

	fleet := []api.QuotaProfileView{personal, work, stale, fable, cleared, conflict, profile("old", "Codex", api.QuotaUnavailable),
		profile("agy", "Antigravity", api.QuotaReady), faded, tiny, edge}
	// Without a claude profile the band drops its fable column and fits 69 cells.
	codex := slices.DeleteFunc(slices.Clone(fleet), func(view api.QuotaProfileView) bool { return view.Provider == "Claude" })
	// A count this wide shortens both refill columns at 69 cells.
	crowded := slices.Clone(codex)
	crowded[2].BankedCount = count(123456789012345)

	full := ground{profile: colorprofile.TrueColor, pigments: plainPigments,
		ink: color.NRGBA{0xE6, 0xE1, 0xD6, 0xff}, base: color.NRGBA{0x1C, 0x1B, 0x19, 0xff}}
	full.settle(true)
	if full.raise == nil {
		t.Fatalf("fixture ground did not raise: %s", full.note)
	}
	focus := func(key string) []browserRow {
		return []browserRow{{key: browserRowKey{kind: browserSession}, owner: &fleetclient.Row{Session: fleetclient.Session{
			Execution: &fleetclient.ExecutionContext{Agent: &api.ContextAgent{Profile: key}}}}}}
	}

	for _, world := range []struct {
		name     string
		profiles []api.QuotaProfileView
	}{{"fleet", fleet}, {"codex", codex}, {"crowded", crowded}} {
		for _, paint := range []struct {
			name   string
			ground ground
		}{{"full", full}, {"plain", ground{pigments: plainPigments}}} {
			var out strings.Builder
			for _, width := range []int{69, 78, 100, 120} {
				for _, c := range []struct{ limit, frame int }{{20, -1}, {20, 9}, {20, 30}, {5, -1}} {
					m := model{now: now, usage: world.profiles, ground: paint.ground, rows: focus("personal")}
					if c.frame >= 0 {
						m.reveal = now.Add(-time.Duration(c.frame) * revealFrame)
					}
					lines, demand := m.usageBand(c.limit, width)
					fmt.Fprintf(&out, "band · width %d · limit %d · frame %d\n", width, c.limit, c.frame)
					for _, l := range lines {
						out.WriteString(m.renderLine(l) + "\n")
					}
					out.WriteString("demand")
					for _, d := range demand {
						fmt.Fprintf(&out, " %s@%s", d.key, d.expiredAt.Format(time.RFC3339))
					}
					out.WriteString("\n")
				}
			}
			// The summary line shows where the band does not fit.
			for _, key := range []string{"personal", "stale", "shared", "claude-research-edge"} {
				m := model{now: now, usage: world.profiles, ground: paint.ground, rows: focus(key)}
				for _, room := range []int{12, 20, 24, 28, 40, 60, 69, 78, 100, 120} {
					for _, keep := range []bool{false, true} {
						fmt.Fprintf(&out, "summary · focus %s · room %d · keep %t\n%s\n", key, room, keep, m.renderLine(m.weeklyQuota(room, keep)))
					}
				}
			}
			path := filepath.Join("testdata", "usage_band_"+world.name+"_"+paint.name+".golden")
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if out.String() == string(want) {
				continue
			}
			got, golden := strings.Split(out.String(), "\n"), strings.Split(string(want), "\n")
			i := 0
			for i < len(got) && i < len(golden) && got[i] == golden[i] {
				i++
			}
			t.Errorf("%s:%d differs from the baseline\n got %q\nwant %q", path, i+1, got[min(i, len(got)-1)], golden[min(i, len(golden)-1)])
		}
	}
}
