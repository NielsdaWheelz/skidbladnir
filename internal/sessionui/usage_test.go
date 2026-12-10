package sessionui

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"io"
	"maps"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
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

// y spends the reset enter asked about or nothing: a change to what was shown
// between the two refuses with "reset offer changed". Each change passes every
// check but the one it names.
func TestQuotaResetSpendsWhatWasShown(t *testing.T) {
	now := time.Date(2026, 12, 9, 15, 10, 0, 0, time.UTC)
	expires := now.Add(21 * 24 * time.Hour)
	view := api.QuotaProfileView{QuotaProfile: api.QuotaProfile{Key: "personal", Provider: "Codex"}, State: api.QuotaReady,
		AccountLabel: "me@example.com", WorkspaceLabel: "Personal", Plan: "pro",
		BankedCount: new(2), CountAt: now.Add(-3 * time.Minute), WindowsAt: now.Add(-2 * time.Minute)}
	twin := view
	twin.Key = "twin"
	for _, c := range []struct {
		name    string
		refused bool
		change  func(m *model, route *api.QuotaResetRoute)
	}{
		{"unchanged", false, func(*model, *api.QuotaResetRoute) {}},
		{"profile", true, func(m *model, _ *api.QuotaResetRoute) { m.quotaDetails.key = "twin" }},
		{"account labels", true, func(m *model, _ *api.QuotaResetRoute) { m.usage[0].WorkspaceLabel = "Solid" }},
		{"count", true, func(m *model, route *api.QuotaResetRoute) { route.Count, m.usage[0].BankedCount = 3, new(3) }},
		{"order", true, func(_ *model, route *api.QuotaResetRoute) { route.Order.Digest = "later" }},
		{"machine", true, func(_ *model, route *api.QuotaResetRoute) { route.Machine = "macbook" }},
		{"seat", true, func(_ *model, route *api.QuotaResetRoute) { route.Seat = "seat-other" }},
		{"grant", true, func(_ *model, route *api.QuotaResetRoute) { route.Grants = route.Grants[:1] }},
	} {
		t.Run(c.name, func(t *testing.T) {
			type request struct {
				method, path, machine string
				body                  []byte
			}
			requests := make(chan request, 4)
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				requests <- request{r.Method, r.URL.Path, r.Header.Get("Skidbladnir-Machine"), body}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(api.QuotaRedeemResult{Version: api.QuotaProtocol, Outcome: "reset"})
			}))
			defer peer.Close()
			client := fleetclient.New(t.TempDir(), fleet.Local{Name: "macbook", Machine: "macbook", FleetID: "fleet", ConfigRevision: 7, Bearer: "fleet-bearer",
				Machines: []fleet.Machine{{Machine: "macbook", Name: "macbook"}, {Machine: "desktop", Name: "desktop", Origin: peer.URL}}})
			m := &model{ctx: t.Context(), client: client, now: now, cursor: -1, width: 120, height: 50,
				rail: rail{client: &compositor.Client{}, state: compositor.State{Columns: 120, Rows: 50, Focused: true}}}
			m.usageFleet, m.usageRevision = client.QuotaConfigRevision()
			m.initRoster()
			m.usage = []api.QuotaProfileView{view, twin}
			route := &api.QuotaResetRoute{Machine: "desktop", AccountScope: "codex-personal", Seat: "seat-personal", Count: 2,
				Order: api.QuotaOrder{At: now.Add(-3 * time.Minute), Detail: true, Origin: "desktop", Digest: "shown"},
				Grants: []api.QuotaGrant{
					{ID: "weekly", Type: "weekly_limit_reset", Title: "weekly limit reset", ExpiresAt: &expires},
					{ID: "five-hour", Type: "five_hour_limit_reset", Title: "5-hour limit reset"},
				}}
			shown := *route
			m.fold = fold{kind: foldUsage}
			m.quotaDetails = m.quotaDetails.at("personal")
			m.quotaDetails.offer = offerReady{preparation: api.QuotaPreparation{View: view, Route: route}, marked: &route.Grants[1]}

			m.onKey(tea.KeyPressMsg{Code: tea.KeyEnter})
			asked, ok := m.quotaDetails.review.(reviewAsking)
			if !ok {
				t.Fatalf("enter asks about the marked reset: review %#v", m.quotaDetails.review)
			}
			c.change(m, route)
			command := m.onKey(tea.KeyPressMsg{Code: 'y', Text: "y"})

			if c.refused {
				if settled, _ := m.status.slot.(statusSettled); command != nil || settled.outcome != (statusFailure{"reset offer changed"}) {
					t.Errorf("y refuses with reset offer changed and sends nothing: status %#v, command %v", m.status.slot, command != nil)
				}
				if m.quotaDetails.review != (reviewNone{}) {
					t.Errorf("a refusal ends the question: review %#v", m.quotaDetails.review)
				}
				return
			}
			sending, ok := m.quotaDetails.review.(reviewSending)
			if !ok || command == nil || sending.quotaConfirmation != asked.quotaConfirmation {
				t.Fatalf("y sends the confirmation enter asked about: review %#v, command %v", m.quotaDetails.review, command != nil)
			}
			input := sending.input
			if sending.machine != shown.Machine || sending.id != (quotaReceiptKey{"fleet", "personal"}) || input.AccountScope != shown.AccountScope ||
				input.Seat != shown.Seat || *input.Count != shown.Count || input.Order.Compare(shown.Order) != 0 || !input.Grant.Equal(shown.Grants[1]) || input.RequestID == "" {
				t.Errorf("the confirmation is what was shown, the marked grant on its route: %+v to %s", input, sending.machine)
			}
			if message, _ := command().(quotaRedeemMsg); message.failure != nil {
				t.Fatalf("the redeem failed: %+v", message.failure)
			}
			want, _ := json.Marshal(asked.input)
			select {
			case r := <-requests:
				if r.method != http.MethodPost || r.path != api.QuotaProfilesPath+"/personal/redeem" || r.machine != asked.machine || !bytes.Equal(r.body, want) {
					t.Errorf("the request is the confirmation: %s %s to %s\n got %s\nwant %s", r.method, r.path, r.machine, r.body, want)
				}
			default:
				t.Errorf("y sent no request")
			}
			if len(requests) != 0 {
				t.Errorf("y sent more than one request")
			}
		})
	}
}

// enter asks only while the cursor's block is shown whole: a block taller than
// the body, scrolled to its end, leaves its marked reset unseen and is refused.
func TestQuotaResetAsksOnlyWithItsBlockWhole(t *testing.T) {
	now := time.Date(2026, 12, 9, 15, 10, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { instant := now.Add(d); return &instant }
	view := api.QuotaProfileView{QuotaProfile: api.QuotaProfile{Key: "personal", Provider: "Codex"}, State: api.QuotaReady,
		AccountLabel: "me@example.com", WorkspaceLabel: "Personal", Plan: "pro", BankedCount: new(2), CountAt: now.Add(-3 * time.Minute),
		FiveHour: &api.QuotaWindow{UsedPercent: 38, ResetsAt: at(2 * time.Hour)}, SevenDay: &api.QuotaWindow{UsedPercent: 81, ResetsAt: at(124 * time.Hour)},
		WindowsAt: now.Add(-2 * time.Minute), Meters: []api.QuotaMeter{{Label: "GPT-5.3-Codex-Spark", MeasuredAt: now.Add(-2 * time.Minute),
			Windows: []api.QuotaMeterWindow{{DurationMinutes: 300, ResetsAt: at(5 * time.Hour)}, {DurationMinutes: 10080, ResetsAt: at(146 * time.Hour)}}}}}
	client := fleetclient.New(t.TempDir(), fleet.Local{Name: "macbook", Machine: "macbook", FleetID: "fleet", ConfigRevision: 7, Bearer: "fleet-bearer",
		Machines: []fleet.Machine{{Machine: "macbook", Name: "macbook"}, {Machine: "desktop", Name: "desktop", Origin: "http://127.0.0.1:9"}}})
	m := &model{ctx: t.Context(), client: client, now: now, cursor: -1, width: 120, height: 12,
		rail: rail{client: &compositor.Client{}, state: compositor.State{Columns: 120, Rows: 12, Focused: true}}}
	m.usageFleet, m.usageRevision = client.QuotaConfigRevision()
	m.initRoster()
	m.usage = []api.QuotaProfileView{view}
	route := &api.QuotaResetRoute{Machine: "desktop", AccountScope: "codex-personal", Seat: "seat-personal", Count: 2,
		Order:  api.QuotaOrder{At: now.Add(-3 * time.Minute), Detail: true, Origin: "desktop", Digest: "shown"},
		Grants: []api.QuotaGrant{{ID: "weekly", Type: "weekly_limit_reset", Title: "weekly limit reset"}, {ID: "five-hour", Type: "five_hour_limit_reset", Title: "5-hour limit reset"}}}
	m.fold = fold{kind: foldUsage}
	m.quotaDetails = m.quotaDetails.at("personal")
	m.quotaDetails.offer = offerReady{preparation: api.QuotaPreparation{View: view, Route: route}, marked: &route.Grants[0]}

	for range 4 {
		m.onKey(tea.KeyPressMsg{Code: tea.KeyPgDown})
	}
	m.onKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	capacity, width := m.usageSize()
	content, start, top, end := m.usageView(capacity, width)
	if _, shown := usageShownRange(start, len(content), capacity-1); start <= top || shown < end {
		t.Fatalf("the block [%d, %d) is shown from its end: lines [%d, %d) of %d", top, end, start, shown, len(content))
	}
	if _, asking := m.quotaDetails.review.(reviewAsking); !asking || m.statusCanConfirm() {
		t.Errorf("enter asks and the status row refuses: review %#v, can confirm %v", m.quotaDetails.review, m.statusCanConfirm())
	}
	if command := m.onKey(tea.KeyPressMsg{Code: 'y', Text: "y"}); command != nil {
		t.Errorf("y sends nothing while the block is not whole")
	}
}

// The quota view at every width from 23 cells: no line is wider than the body,
// every gauge starts in the legend's column, and only the cursor's account is
// the cursor's block.
func TestQuotaLinesFit(t *testing.T) {
	now := time.Date(2026, 12, 9, 15, 10, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	at := func(d time.Duration) *time.Time { instant := now.Add(d); return &instant }
	share := func(remaining float64) *float64 { return &remaining }
	account := func(key, provider string) api.QuotaProfileView {
		return api.QuotaProfileView{QuotaProfile: api.QuotaProfile{Key: key, Provider: provider}, State: api.QuotaReady,
			AccountLabel: key + "@example.com", WorkspaceLabel: "Workspace", Plan: "pro"}
	}
	claudeWindow := func(used float64, resets *time.Time, read time.Time) api.ClaudeWindow {
		return api.ClaudeWindow{Usage: &api.ClaudeAmount{UsedPercent: used, FetchedAt: read}, Reset: &api.ClaudeReset{ResetsAt: resets, FetchedAt: read}}
	}

	personal := account("personal", "Codex")
	personal.FiveHour, personal.SevenDay, personal.WindowsAt = &api.QuotaWindow{UsedPercent: 38, ResetsAt: at(2 * time.Hour)}, &api.QuotaWindow{UsedPercent: 81, ResetsAt: at(124 * time.Hour)}, ago(2*time.Minute)
	personal.Meters = []api.QuotaMeter{{Label: "GPT-5.3-Codex-Spark-with-a-long-meter-name", MeasuredAt: ago(2 * time.Minute), Windows: []api.QuotaMeterWindow{
		{DurationMinutes: 300, ResetsAt: at(5 * time.Hour)}, {DurationMinutes: 10080, UsedPercent: 4, ResetsAt: at(146 * time.Hour)}}}}
	personal.BankedCount, personal.CountAt, personal.ExpiryKnown, personal.NextExpiry, personal.ExpiryAt = new(2), ago(3*time.Hour), true, at(400*24*time.Hour), ago(3*time.Hour)

	long := account("a-very-long-profile-name-29ch", "Codex")
	long.FiveHour, long.SevenDay, long.WindowsAt = &api.QuotaWindow{UsedPercent: 100, ResetsAt: at(41 * time.Minute)}, &api.QuotaWindow{UsedPercent: 100, ResetsAt: at(-12 * time.Minute)}, ago(3*time.Hour)
	long.BankedCount, long.CountAt = new(1), ago(time.Minute)

	unknown := account("unknown", "Codex")
	unknown.FiveHour, unknown.WindowsAt = &api.QuotaWindow{UsedPercent: 12}, ago(time.Minute)

	fable := account("claude-work", "Claude")
	fable.ClaudeUsage = &api.QuotaClaudeView{FiveHour: claudeWindow(20, at(3*time.Hour), ago(4*time.Minute)),
		SevenDay: claudeWindow(86, at(78*time.Hour), ago(4*time.Minute)), FableSevenDay: claudeWindow(45, at(78*time.Hour), ago(4*time.Minute))}

	cleared := account("claude-cleared-with-a-name", "Claude")
	cleared.ClaudeUsage = &api.QuotaClaudeView{
		FiveHour:      api.ClaudeWindow{Usage: &api.ClaudeAmount{UsedPercent: 38, FetchedAt: ago(2 * time.Hour)}, Reset: &api.ClaudeReset{FetchedAt: ago(2 * time.Hour)}},
		SevenDay:      api.ClaudeWindow{Reset: &api.ClaudeReset{ResetsAt: at(30 * time.Hour), FetchedAt: ago(time.Minute)}},
		FableSevenDay: claudeWindow(9, at(-12*time.Minute), ago(time.Minute))}

	agy := account("agy", "Antigravity")
	agy.WorkspaceLabel = ""
	agy.AntigravityUsage = &api.AntigravityUsage{SnapshotAt: ago(9 * time.Minute), Buckets: []api.AntigravityBucket{
		{ID: "claude-fable", RemainingFraction: share(0.2), ResetsAt: at(26 * time.Hour), ObservedAt: ago(9 * time.Minute)},
		{ID: "gemini-3-pro-and-a-bucket-name-past-any-line", RemainingAmount: share(1500), ResetsAt: at(3 * time.Hour), ObservedAt: ago(9 * time.Minute)},
		{ID: "gemini-3-flash", Disabled: new(true), ObservedAt: ago(9 * time.Minute)},
		{ID: "gemini-unread", ObservedAt: ago(9 * time.Minute)}}}

	unread := account("unread", "Codex")
	conflict := api.QuotaProfileView{QuotaProfile: api.QuotaProfile{Key: "work-conflicting", Provider: "Codex"}, State: api.QuotaAccountConflict}
	spare := api.QuotaProfileView{QuotaProfile: api.QuotaProfile{Key: "spare", Provider: "Codex"}, State: api.QuotaUnavailable}

	monthly := personal
	monthly.Key = "monthly"
	monthly.Meters = []api.QuotaMeter{{Label: "codex", MeasuredAt: ago(time.Minute), Windows: []api.QuotaMeterWindow{{DurationMinutes: 43200, UsedPercent: 4, ResetsAt: at(26 * 24 * time.Hour)}}}}

	grants := []api.QuotaGrant{
		{ID: "weekly", Type: "weekly_limit_reset", Title: "weekly limit reset", Description: "resets your weekly usage now and every window it covers", ExpiresAt: at(400 * 24 * time.Hour)},
		{ID: "bare", Type: "five_hour_limit_reset"},
	}
	blankDescription, blankTitle := grants[0], grants[0]
	blankDescription.Description, blankTitle.Title = " ", " "
	for _, grant := range []api.QuotaGrant{blankDescription, blankTitle} {
		o := offerReady{preparation: api.QuotaPreparation{Route: &api.QuotaResetRoute{Count: 1, Grants: []api.QuotaGrant{grant}}}, marked: &grant}
		expiry := usageDate(*grant.ExpiresAt, now.Local(), true)
		for _, width := range []int{23, 80} {
			lines := newQuotaGrid(nil, width).resets(o, now)
			if !slices.ContainsFunc(lines, func(l line) bool {
				return slices.ContainsFunc(l, func(s span) bool { return s.text == expiry })
			}) {
				t.Fatalf("width %d, title %q, description %q: missing expiry %q", width, grant.Title, grant.Description, expiry)
			}
		}
	}

	offers := []offer{offerNone{}, offerReading{}, offerFailed{},
		offerReady{preparation: api.QuotaPreparation{Route: &api.QuotaResetRoute{Count: 2, Grants: grants}}, marked: &grants[1]}}

	base := []api.QuotaProfileView{personal, long, unknown, fable, cleared, agy, unread, conflict, spare}
	for _, world := range [][]api.QuotaProfileView{base, append(slices.Clone(base), monthly)} {
		m := model{now: now, usage: world}
		rows := m.usageRows()
		for width := 23; width <= 200; width++ {
			for _, cursor := range append(slices.Collect(func(yield func(string) bool) {
				for _, view := range world {
					yield(view.Key)
				}
			}), "") {
				for _, o := range offers {
					blocks := quotaLines(rows, cursor, o, width, false, now)
					where := fmt.Sprintf("width %d, cursor %q, offer %T", width, cursor, o)
					column := -1
					for i, b := range blocks {
						if want := i > 0 && rows[i-1].profile.Key == cursor; b.cursor != want {
							t.Fatalf("%s: block %d is the cursor's: %v", where, i, b.cursor)
						}
						for _, l := range b.lines {
							var text strings.Builder
							for _, s := range l {
								text.WriteString(s.text)
							}
							if l.width() > width {
								t.Fatalf("%s: %q is %d cells", where, text.String(), l.width())
							}
							cells := []rune(text.String())
							first := slices.IndexFunc(cells, func(r rune) bool { return strings.ContainsRune("━╾─┷┵┴╌═╧", r) })
							switch {
							case column < 0:
								column = first
							case first >= 0 && first < column:
								t.Fatalf("%s: %q draws a gauge left of the legend's column %d", where, text.String(), column)
							case first >= 0 && strings.Contains(text.String(), "%") && cells[column] == ' ':
								t.Fatalf("%s: %q starts its gauge right of the legend's column %d", where, text.String(), column)
							}
						}
					}
				}
			}
		}
	}
}

// gaugeCells draws the band's and the page's gauges.
func TestGaugeCells(t *testing.T) {
	hour := time.Hour
	for _, c := range []struct {
		name         string
		left, usable int
		until        time.Duration
		plain        bool
		want         string
	}{
		{"whole cells", 50, -1, 0, false, "━━━━━─────"},
		{"a half cell", 55, -1, 0, false, "━━━━━╾────"},
		{"1% keeps a half cell", 1, -1, 0, false, "╾─────────"},
		{"full", 100, -1, 0, false, "━━━━━━━━━━"},
		{"empty", 0, -1, 0, false, "──────────"},
		{"the stem in the heavy cells", 50, -1, 3 * hour, false, "━━┷━━─────"},
		{"the stem in the half cell", 55, -1, 6 * hour, false, "━━━━━┵────"},
		{"the stem in the light cells", 20, -1, 7 * hour, false, "━━────┴───"},
		{"the stem in the last cell", 50, -1, 10 * hour, false, "━━━━━────┴"},
		{"no stem once passed", 50, -1, -hour, false, "━━━━━─────"},
		{"the plain ground", 55, -1, 3 * hour, true, "══╧═══────"},
		{"an unknown amount keeps its stem", -1, -1, 3 * hour, false, "  ┴       "},
		{"the dashed usable cells", 80, 30, 0, false, "━━━╌╌╌╌╌──"},
		{"one dashed cell when rounding erases the excess", 52, 50, 0, false, "━━━━╌─────"},
	} {
		track, _, _ := gaugeCells(c.left, c.usable, c.until, 10*hour, 10, c.plain, inkRole)
		var got strings.Builder
		for _, cell := range track {
			got.WriteString(cell.text)
		}
		if got.String() != c.want {
			t.Errorf("%s: %q, want %q", c.name, got.String(), c.want)
		}
	}
}

// counted totals the machines of the filter that answered for the first
// answer's window and marks every other machine of the filter.
func TestCountedTotals(t *testing.T) {
	base := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	for seed := range uint64(2000) {
		r := rand.New(rand.NewPCG(seed, 0))
		window := func() api.UsageHistory {
			p := api.UsageHistory{Days: 7, From: base, Until: base.AddDate(0, 0, 7), TimeZone: "UTC"}
			for i := range 3 {
				p.Periods = append(p.Periods, api.UsageHistoryRow{Label: base.AddDate(0, 0, 6-i).Format(time.DateOnly)})
			}
			switch r.IntN(10) {
			case 0:
				p.Days = 30
			case 1:
				p.From = p.From.Add(time.Hour)
			case 2:
				p.Until = p.Until.Add(time.Hour)
			case 3:
				p.TimeZone = "Europe/Paris"
			case 4:
				p.Periods[r.IntN(3)].Label = "2026-11-01"
			}
			return p
		}
		totals := func() api.UsageHistoryTotals {
			n := func() int64 { return r.Int64N(1000) }
			t := api.UsageHistoryTotals{Input: n(), Output: n(), CacheRead: n(), CacheWrite: n(), Reasoning: n(), Tokens: n(),
				Sessions: int(n()), Records: int(n()), Reported: int(n()), Unpriced: int(n()), PremiumUSD: float64(n())}
			if r.IntN(3) > 0 {
				t.CostUSD = new(float64(n()))
			}
			return t
		}
		var machines []fleetclient.Machine
		sources := map[string]source{"outside": sourceReady{page: window()}}
		for i := range 1 + r.IntN(4) {
			machine := fleetclient.Machine{Label: fmt.Sprint("m", i), Handle: fmt.Sprint("h", i)}
			machines = append(machines, machine)
			switch r.IntN(4) {
			case 0:
				sources[machine.Handle] = sourceReading{}
			case 1:
				sources[machine.Handle] = sourceFailed{fmt.Errorf("down")}
			default:
				p := window()
				p.Totals = totals()
				for i := range p.Periods {
					p.Periods[i].Totals = totals()
				}
				for _, model := range [][2]string{{"Codex", "gpt"}, {"Claude", "opus"}, {"Codex", "auto"}, {"Claude", "auto"}} {
					if r.IntN(2) == 0 {
						p.Models = append(p.Models, api.UsageHistoryRow{Provider: model[0], Label: model[1], Totals: totals()})
					}
				}
				sources[machine.Handle] = sourceReady{page: p}
			}
		}

		v := spendView{selected: machines, sources: sources}
		if r.IntN(2) == 0 {
			v.account = spendAccount{machines[r.IntN(len(machines))], api.UsageHistoryAccount{ID: "work"}}
		}

		// The sums use addUsage: the property is which machines and rows add.
		page, marks := counted(v.sources, v.counting())
		var want api.UsageHistoryTotals
		var first *api.UsageHistory
		periods := make([]api.UsageHistoryTotals, 3)
		models := map[[2]string]api.UsageHistoryTotals{}
		filter := map[string]bool{}
		for _, machine := range machines {
			if v.account.ID != "" && machine != v.account.machine {
				continue
			}
			filter[machine.Handle] = true
			mark, marked := marks[machine.Handle]
			ready, ok := sources[machine.Handle].(sourceReady)
			if !ok {
				if _, reading := sources[machine.Handle].(sourceReading); reading && mark != "reading…" || !reading && mark != "no answer" {
					t.Fatalf("seed %d: %s did not answer and is marked %q", seed, machine.Handle, mark)
				}
				continue
			}
			p := ready.page
			if first == nil {
				first = &p
			}
			same := p.Days == first.Days && p.From.Equal(first.From) && p.Until.Equal(first.Until) && p.TimeZone == first.TimeZone &&
				slices.EqualFunc(p.Periods, first.Periods, func(a, b api.UsageHistoryRow) bool { return a.Label == b.Label })
			if !same {
				if mark != "not counted" {
					t.Fatalf("seed %d: %s answered for another window and is marked %q", seed, machine.Handle, mark)
				}
				continue
			}
			if marked {
				t.Fatalf("seed %d: %s is counted and marked %q", seed, machine.Handle, mark)
			}
			addUsage(&want, p.Totals)
			for i, row := range p.Periods {
				addUsage(&periods[i], row.Totals)
			}
			for _, row := range p.Models {
				sum := models[[2]string{row.Provider, row.Label}]
				addUsage(&sum, row.Totals)
				models[[2]string{row.Provider, row.Label}] = sum
			}
		}
		for handle, mark := range marks {
			if !filter[handle] {
				t.Fatalf("seed %d: %s is outside the filter and marked %q", seed, handle, mark)
			}
		}
		if !reflect.DeepEqual(page.Totals, want) {
			t.Fatalf("seed %d: totals %+v, want the counted machines' %+v", seed, page.Totals, want)
		}
		for i, row := range page.Periods {
			if !reflect.DeepEqual(row.Totals, periods[i]) {
				t.Fatalf("seed %d: period %d totals %+v, want %+v", seed, i, row.Totals, periods[i])
			}
		}
		if len(page.Models) != len(models) {
			t.Fatalf("seed %d: %d models, want %d", seed, len(page.Models), len(models))
		}
		for i, row := range page.Models {
			if sum := models[[2]string{row.Provider, row.Label}]; !reflect.DeepEqual(row.Totals, sum) {
				t.Fatalf("seed %d: %s %s totals %+v, want %+v", seed, row.Provider, row.Label, row.Totals, sum)
			}
			if i == 0 {
				continue
			}
			previous := page.Models[i-1].Totals
			if previous.CostUSD == nil && row.Totals.CostUSD != nil ||
				previous.CostUSD != nil && row.Totals.CostUSD != nil && *previous.CostUSD < *row.Totals.CostUSD ||
				previous.CostUSD == nil && row.Totals.CostUSD == nil && previous.Tokens < row.Totals.Tokens {
				t.Fatalf("seed %d: models are not ordered by cost, the unpriced last by tokens: %+v", seed, page.Models)
			}
		}
	}
}

// A count keeps three significant digits where rounding carries into the next
// unit, and a cost that rounds to $100 drops its cents.
func TestUsageNumbers(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{usageSignificant(1_500), "1.50K"}, {usageSignificant(9_996), "10.0K"}, {usageSignificant(99_996), "100K"},
		{usageSignificant(999_500), "1.00M"}, {usageSignificant(92_400_000), "92.4M"}, {usageSignificant(999_999_999), "1.00B"},
		{spendDollars(18.66, false), "$18.66"}, {spendDollars(99.994, false), "$99.99"}, {spendDollars(99.995, false), "$100"},
		{spendDollars(18_139.5, false), "$18,140"}, {spendDollars(32_625, true), "$32,625.00"}, {spendDollars(0.004, false), "<$0.01"},
	} {
		if c.got != c.want {
			t.Errorf("%q, want %q", c.got, c.want)
		}
	}
}

// For every width from 23 up no line of the spend view, its price fold in each
// state included, is wider than the width and no word is cut but a label,
// which ends in "…".
func TestSpendLinesFit(t *testing.T) {
	asOf := time.Date(2026, 12, 9, 15, 10, 0, 0, time.UTC)
	today := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	long := fleetclient.Machine{Label: "a-machine-with-a-label-past-any-cell", Handle: "long"}
	macbook, devServer := fleetclient.Machine{Label: "macbook", Handle: "macbook"}, fleetclient.Machine{Label: "dev-server", Handle: "dev-server"}
	labels := []string{long.Label, "a-model-name-past-the-label-cell", "gpt-5.3-codex-spark", "work-account-with-a-long-label"}
	row := func(provider, label string, tokens int64, cost float64) api.UsageHistoryRow {
		t := api.UsageHistoryTotals{Input: tokens / 2, Output: tokens / 4, Reasoning: tokens / 8, CacheRead: tokens / 8, CacheWrite: tokens / 8,
			Tokens: tokens, Sessions: 3, Records: 390_000, Reported: 300_000, PremiumUSD: 74.4}
		if cost < 0 {
			t.Unpriced = 7_500
		} else {
			t.CostUSD = &cost
		}
		return api.UsageHistoryRow{Provider: provider, Label: label, Totals: t}
	}
	page := func(days int, rows ...api.UsageHistoryRow) api.UsageHistory {
		p := api.UsageHistory{Days: days, TimeZone: "UTC", Models: rows, PriceOverrides: map[string]api.UsagePrice{"gpt-5.5-codex": {}},
			Accounts: []api.UsageHistoryAccount{{ID: "w", Provider: "Codex", Label: labels[3]}}, Incomplete: []string{"w"}}
		if days == 1 {
			until := asOf.Truncate(time.Minute)
			p.From, p.Until = until.Add(-24*time.Hour), until
			for i := range 24 {
				p.Periods = append(p.Periods, api.UsageHistoryRow{Label: until.Add(-time.Duration(i+1) * time.Hour).Format("2006-01-02 15:04 -07:00")})
			}
		} else {
			p.From, p.Until = today.AddDate(0, 0, 1-days), today.AddDate(0, 0, 1)
			for i := range days {
				p.Periods = append(p.Periods, api.UsageHistoryRow{Label: today.AddDate(0, 0, -i).Format(time.DateOnly)})
			}
		}
		retained := p.From.Add(time.Duration(days) * 9 * time.Hour)
		p.RetainedFrom = &retained
		for i, r := range rows {
			addUsage(&p.Totals, r.Totals)
			addUsage(&p.Periods[min(i*3, len(p.Periods)-1)].Totals, r.Totals)
		}
		return p
	}
	rows := []api.UsageHistoryRow{row("Codex", "gpt-5.5-codex", 35_040_000_000, 32_625), row("Codex", "auto", 412_000_000, 96.4),
		row("Claude", "auto", 88_000_000, 0.004), row("Claude", labels[1], 3_100_000, 4.12), row("Codex", labels[2], 92_400_000, -1)}
	var views []spendView
	for _, days := range []int{1, 30, 90} {
		fleet := []fleetclient.Machine{macbook, devServer, long}
		views = append(views,
			spendView{days: days, fleet: fleet, selected: fleet, sources: map[string]source{
				"macbook": sourceReady{page: page(days, rows...)}, "dev-server": sourceReady{page: page(days, rows[3:]...)}, "long": sourceReading{}}},
			spendView{days: days, fleet: fleet, selected: fleet, provider: "Claude", sources: map[string]source{
				"macbook": sourceReady{page: page(days, rows[2:4]...)}, "dev-server": sourceFailed{fmt.Errorf("down")}, "long": sourceReady{page: page(7, rows[2:4]...)}}},
			spendView{days: days, fleet: fleet, selected: fleet[2:], machine: "long", provider: "Codex", sources: map[string]source{"long": sourceReady{page: page(days, rows[4])}}},
			spendView{days: days, fleet: fleet, selected: fleet, account: spendAccount{long, api.UsageHistoryAccount{ID: "w", Provider: "Codex", Label: labels[3]}},
				sources: map[string]source{"macbook": sourceReady{page: page(days)}, "dev-server": sourceReady{page: page(days)}, "long": sourceReady{page: page(days, rows[0])}}},
			spendView{days: days, fleet: fleet, selected: fleet, sources: map[string]source{
				"macbook": sourceReady{page: page(days)}, "dev-server": sourceFailed{fmt.Errorf("down")}, "long": sourceReady{page: page(days)}}},
			spendView{days: days, fleet: fleet, selected: fleet, sources: map[string]source{
				"macbook": sourceFailed{fmt.Errorf("down")}, "dev-server": sourceFailed{fmt.Errorf("down")}, "long": sourceReading{}}})
	}
	// The price fold under the cursor's model row, in each of its states, and
	// what each must draw in the cursor's block at every width.
	targets := []fleetclient.Machine{macbook, devServer, long}
	allRead := map[string]map[string]api.UsagePrice{"macbook": nil, "dev-server": nil, "long": nil}
	folds := []struct {
		fold  priceFold
		shows []string
	}{
		{priceClosed{}, nil},
		// Input shared, output mixed, and the caret alone in an emptied cache read.
		{priceEditing{priceDraft{model: "gpt-5.5-codex", targets: targets, originals: allRead, fields: [4]string{"1.25"}, mixed: [4]bool{1: true}, touched: [4]bool{2: true}, field: 2}},
			[]string{"usd per million tokens", "saves to", "input 1.25", "output mixed", "cache read ▏"}},
		// long's prices were not read: every field reads unread but the typed one.
		{priceEditing{priceDraft{model: "gpt-5.5-codex", targets: targets, originals: map[string]map[string]api.UsagePrice{"macbook": nil, "dev-server": nil},
			fields: [4]string{"12.5"}, touched: [4]bool{true}}},
			[]string{"usd per million tokens", "saves to", "input 12.5▏", "output unread"}},
		{priceWriting{&priceSave{draft: priceDraft{model: "gpt-5.5-codex", targets: targets}, prepared: map[string]api.UsagePriceChange{"dev-server": {}},
			results: map[string]error{"macbook": nil, "dev-server": &fleetclient.Failure{Dispatch: "not_sent", HTTPStatus: 503, Message: "machine unavailable"}}}},
			[]string{"usd per million tokens", "saves to", "macbook saved", "dev-server rejected", "saving…"}},
		{priceWriting{&priceSave{draft: priceDraft{model: "gpt-5.5-codex", clear: true, targets: targets}, prepared: map[string]api.UsagePriceChange{"long": {}},
			results: map[string]error{"macbook": fmt.Errorf("could not read current prices: machine unavailable"), "long": fmt.Errorf("price acknowledgement differs from request")}}},
			[]string{"clear price", "saves to", "macbook not sent", "dev-server saving…", "unconfirmed"}},
	}

	for i, v := range views {
		v.asOf, v.cursor = asOf, "model Codex gpt-5.5-codex"
		for j, fold := range folds {
			v.price = fold.fold
			// Every word but a label's fits whole at 67 cells, narrow, and at 200, wide.
			words := map[string]bool{}
			for _, width := range []int{67, 200} {
				for _, b := range spendLines(v, width) {
					for _, l := range b.lines {
						for _, word := range strings.Fields(usageLineText(l)) {
							words[word] = true
						}
					}
				}
			}
			for width := 23; width <= 200; width++ {
				var cursor []string
				for _, b := range spendLines(v, width) {
					for _, l := range b.lines {
						if l.width() > width {
							t.Fatalf("view %d, fold %d, width %d: %q is %d cells", i, j, width, usageLineText(l), l.width())
						}
						for _, word := range strings.Fields(usageLineText(l)) {
							cut, ok := strings.CutSuffix(word, "…")
							if !words[word] && !(ok && slices.ContainsFunc(labels, func(label string) bool { return strings.HasPrefix(label, cut) })) {
								t.Fatalf("view %d, fold %d, width %d: %q cuts the word %q", i, j, width, usageLineText(l), word)
							}
						}
						if b.cursor {
							cursor = append(cursor, strings.Fields(usageLineText(l))...)
						}
					}
				}
				for _, want := range fold.shows {
					if !strings.Contains(strings.Join(cursor, " "), want) {
						t.Fatalf("view %d, fold %d, width %d: the cursor's block %q does not show %q", i, j, width, strings.Join(cursor, " "), want)
					}
				}
			}
		}
	}
}

func usageLineText(l line) string {
	var text strings.Builder
	for _, s := range l {
		text.WriteString(s.text)
	}
	return text.String()
}

type walkRequest struct {
	machine, method string
	url             *url.URL
	body            []byte
}

type walkSave struct {
	model   string
	clear   bool
	targets []string
	saved   map[string]bool
	bodies  map[string][]byte
}

type usageWalk struct {
	t        *testing.T
	seed     int
	r        *rand.Rand
	m        *model
	local    fleet.Local
	width    int
	steps    []string
	hits     map[string]int
	pending  []tea.Msg
	sleepers []chan tea.Msg
	traffic  []walkRequest

	profiles  []api.QuotaProfileView
	pages     map[string]api.UsageHistory
	prices    map[string]map[string]api.UsagePrice
	skewed    string
	failWrite string

	read    map[string]source
	editRow string
	targets []string
	saves   map[*priceSave]*walkSave
}

func TestUsageWalk(t *testing.T) {
	hits := map[string]int{}
	for seed := 1; seed <= 200; seed++ {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := &usageWalk{t: t, seed: seed, r: rand.New(rand.NewPCG(uint64(seed), 0)), hits: hits}
				defer func() {
					if p := recover(); p != nil {
						w.fail("walk: panic %v\n%s", p, debug.Stack())
					}
				}()
				time.Sleep(time.Duration(w.r.IntN(365*24)) * time.Hour)
				ctx, cancel := context.WithCancel(t.Context())
				defer func() {
					cancel()
					// Keep the bubble's clock running until parked UI timers return.
					for _, done := range w.sleepers {
						<-done
					}
				}()
				w.world(ctx)
				w.run()
			})
		})
	}
	for _, event := range []string{"stale history", "stale price", "stale offer", "stale redeem", "retry bytes", "random retry", "random stale price", "random window mismatch",
		"clear sent", "filtered save", "account filter", "provider filter", "narrow price",
		"key list", "scroll", "marked machine", "reply closed fold"} {
		t.Logf("%s: %d", event, hits[event])
		if hits[event] == 0 {
			t.Errorf("walk: never observed %s", event)
		}
	}
}

func (w *usageWalk) fail(format string, args ...any) {
	w.t.Helper()
	w.t.Fatalf("%s\nseed %d, step %d: %s", fmt.Sprintf(format, args...), w.seed, len(w.steps), strings.Join(w.steps, " → "))
}

func (w *usageWalk) world(ctx context.Context) {
	now := time.Now().UTC()
	w.local = fleet.Local{Machine: "browser", FleetID: "walk", ConfigRevision: 1, Bearer: "walk", LocalBearer: "walk"}
	w.pages, w.prices = map[string]api.UsageHistory{}, map[string]map[string]api.UsagePrice{}
	w.saves = map[*priceSave]*walkSave{}
	machines, profiles, models := 1+w.r.IntN(3), w.r.IntN(4), w.r.IntN(5)
	if w.seed <= 12 {
		machines, profiles, models = 3, 3, 4
	}
	// At most 12 records. Token counts are whole thousands or millions in
	// large worlds, and costs are integral cents away from rounding ties.
	for i := range profiles {
		profile := api.QuotaProfileView{QuotaProfile: api.QuotaProfile{Key: fmt.Sprint("account-", i), Provider: "Codex"},
			State: api.QuotaReady, BankedCount: new(2), CountAt: now, WindowsAt: now,
			SevenDay: &api.QuotaWindow{UsedPercent: float64(20 + w.r.IntN(60))}}
		profile.AccountLabel = profile.Key
		if i == 1 {
			profile.WindowsAt = now.Add(-3 * time.Hour)
		}
		if i == 2 {
			profile.State = api.QuotaUnavailable
		}
		w.profiles = append(w.profiles, profile)
	}
	for i := range machines {
		id, label := fmt.Sprint("machine-", i), fmt.Sprint("machine-", i)
		if i == 1 && w.seed%2 == 0 {
			label += "-long-label-for-saving-and-reading"
		}
		w.local.Machines = append(w.local.Machines, fleet.Machine{Machine: id, Name: label, Origin: "http://" + id + ".walk"})
		w.prices[id] = map[string]api.UsagePrice{}
		p := api.UsageHistory{}
		for _, profile := range w.profiles {
			p.Accounts = append(p.Accounts, api.UsageHistoryAccount{ID: profile.Key, Label: profile.AccountLabel, Provider: "Codex"})
		}
		for j, name := range []string{"  shared  ", "  shared  ", "visit", "office"}[:models] {
			if j == 2 && i != 1 {
				continue
			}
			provider := "Codex"
			if j == 1 || j == 3 {
				provider = "Claude"
			}
			n := int64(1 + w.r.IntN(3))
			if w.seed%3 == 0 {
				n *= 1000
			}
			if w.seed%3 == 1 {
				n *= 1000000
			}
			total := api.UsageHistoryTotals{Tokens: 6 * n, Input: 3 * n, Output: n, Reasoning: n, CacheRead: n, CacheWrite: n, Records: 1, Sessions: 1}
			if j == 3 {
				total.Unpriced = 1
			} else if w.seed%3 == 0 {
				total.CostUSD = new(1234.25 + float64(i+j))
			} else {
				total.CostUSD = new(0.25 + float64(i+j))
				total.Reported = 1
			}
			if j != 3 && (j == 0 || (i+j)%2 == 0) {
				w.prices[id][strings.TrimSpace(name)] = api.UsagePrice{Input: new(2.0), Output: new(3.0), CacheRead: new(1.0)}
			}
			p.Models = append(p.Models, api.UsageHistoryRow{Provider: provider, Label: name, Totals: total})
		}
		w.pages[id] = p
	}
	if machines > 1 && w.seed > 12 && w.seed%4 == 1 {
		w.skewed = "machine-1"
	}
	// No test in this package runs in parallel. New clones the transport.
	previous := http.DefaultTransport
	http.DefaultTransport = &http.Transport{DialContext: w.dial}
	client := fleetclient.New(w.t.TempDir(), w.local)
	http.DefaultTransport = previous
	w.width = 95
	w.m = &model{ctx: ctx, client: client, now: now, zone: time.UTC, cursor: -1, width: 100, height: 50,
		ground: ground{noColor: true}, rail: rail{client: &compositor.Client{}, state: compositor.State{Columns: 100, Rows: 50, Focused: true}}}
	w.m.usageFleet, w.m.usageRevision = client.QuotaConfigRevision()
	w.m.initRoster()
	for i, p := range w.m.peers {
		w.m.peers[i].OK = true
		*w.m.inventoryLanes[i] = inventoryLane{route: client.CurrentRoute(p.Machine), watch: &currentWatch{}}
	}
}

func (w *usageWalk) dial(_ context.Context, _, address string) (net.Conn, error) {
	near, far := net.Pipe()
	go func() {
		defer far.Close()
		request, err := http.ReadRequest(bufio.NewReader(far))
		if err != nil {
			return
		}
		answer := httptest.NewRecorder()
		w.serve(answer, request, address)
		_ = answer.Result().Write(far)
	}()
	return near, nil
}

func (w *usageWalk) serve(out http.ResponseWriter, req *http.Request, address string) {
	id, path := req.Header.Get("Skidbladnir-Machine"), req.URL.Path
	write := func(code int, data any) {
		out.Header().Set("Content-Type", "application/json")
		out.WriteHeader(code)
		_ = json.NewEncoder(out).Encode(data)
	}
	if req.Header.Get("Authorization") != "Bearer walk" || id != w.local.Machine && address != id+".walk:80" {
		write(403, api.Error{Code: "InvalidRequest", Message: "wrong walk route"})
		return
	}
	body, _ := io.ReadAll(req.Body)
	w.traffic = append(w.traffic, walkRequest{id, req.Method, req.URL, body})
	switch {
	case path == api.QuotaProfilesPath:
		write(200, api.QuotaProfiles{Version: api.QuotaProtocol, FleetID: w.local.FleetID, ConfigRevision: 1,
			Profiles: append([]api.QuotaProfileView{}, w.profiles...)})
	case strings.HasSuffix(path, "/prepare"):
		key := strings.TrimSuffix(strings.TrimPrefix(path, api.QuotaProfilesPath+"/"), "/prepare")
		for _, p := range w.profiles {
			if p.Key == key {
				host := w.local.Machines[0].Machine
				write(200, api.QuotaPreparation{Version: api.QuotaProtocol, FleetID: w.local.FleetID, ConfigRevision: 1, View: p,
					Route: &api.QuotaResetRoute{Machine: host, AccountScope: key, Seat: "walk", Count: 2,
						Order:  api.QuotaOrder{At: time.Now(), Origin: host, Detail: true, Digest: key},
						Grants: []api.QuotaGrant{{ID: "week", Type: "weekly_limit_reset", Title: "weekly reset"}, {ID: "short", Type: "five_hour_limit_reset", Title: "short reset"}}}})
				return
			}
		}
		write(404, api.Error{Code: "ProfileUnknown"})
	case strings.HasSuffix(path, "/redeem"):
		write(200, api.QuotaRedeemResult{Version: api.QuotaProtocol, Outcome: "reset"})
	case path == api.UsageHistoryPath:
		q := req.URL.Query()
		days, _ := strconv.Atoi(q.Get("days"))
		at, _ := time.Parse(time.RFC3339Nano, q.Get("at"))
		if at.IsZero() {
			at = time.Now().UTC()
		}
		p := w.pages[id]
		p.Days, p.TimeZone, p.Until = days, q.Get("timeZone"), at.Truncate(time.Minute)
		p.From = p.Until.AddDate(0, 0, -days)
		if id == w.skewed {
			p.From = p.From.Add(-time.Hour)
		}
		p.Models = slices.DeleteFunc(slices.Clone(p.Models), func(row api.UsageHistoryRow) bool {
			return q.Get("provider") != "" && row.Provider != q.Get("provider") || q.Get("account") != "" && row.Provider != "Codex"
		})
		for _, row := range p.Models {
			addUsage(&p.Totals, row.Totals)
		}
		p.PriceOverrides = maps.Clone(w.prices[id])
		w.bumpPrices(id)
		if id == "machine-1" && w.seed > 12 && w.seed%4 == 0 {
			write(503, api.Error{Code: "Unavailable", Message: "walk unavailable"})
		} else {
			write(200, p)
		}
	case path == api.UsagePricePath:
		var change api.UsagePriceChange
		if json.Unmarshal(body, &change) != nil {
			write(400, api.Error{Code: "InvalidRequest"})
			return
		}
		if id == w.failWrite {
			w.failWrite = ""
			w.bumpPrices(id)
			write(503, api.Error{Code: "Unavailable", Message: "walk write failed"})
			return
		}
		if change.Price == nil {
			delete(w.prices[id], change.Model)
		} else if w.prices[id] != nil {
			w.prices[id][change.Model] = *change.Price
		}
		w.bumpPrices(id)
		write(200, change)
	case path == "/v1/notifications/state":
		write(200, map[string][]int{"machines": {}})
	default:
		write(400, api.Error{Code: "InvalidRequest", Message: path})
	}
}

func (w *usageWalk) bumpPrices(id string) {
	for key, p := range w.prices[id] {
		n := 1.0
		if p.CacheRead != nil {
			n += *p.CacheRead
		}
		p.CacheRead = &n
		w.prices[id][key] = p
	}
}

func (w *usageWalk) machines() []string {
	var targets []string
	for _, host := range w.local.Machines {
		if w.m.spend.machine == "" || w.m.spend.machine == host.Machine {
			targets = append(targets, host.Machine)
		}
	}
	return targets
}

func (w *usageWalk) snapshot() []string {
	m := w.m
	lines := []string{"status: " + usageLineText(m.statusPresentation().row)}
	if m.fold.kind == foldUsage {
		page, _ := m.usageLines(m.usageSize())
		for _, l := range page {
			lines = append(lines, "page: "+usageLineText(l))
		}
	}
	lines = append(lines, fmt.Sprintf("page state: %v %+v", m.fold.kind, m.fold.usage),
		fmt.Sprintf("quota: %s, generation %d, %T, %T, %#v", m.quotaDetails.key, m.quotaDetails.generation,
			m.quotaDetails.offer, m.quotaDetails.review, m.quotaDetails))
	if v := m.spend; v != nil {
		lines = append(lines, fmt.Sprintf("spend: generation %d, %T, %#v", v.generation, v.price, *v))
		if writing, ok := v.price.(priceWriting); ok {
			lines = append(lines, fmt.Sprintf("price save: %#v", *writing.save))
		}
	}
	return lines
}

func (w *usageWalk) step(label string, msg tea.Msg) {
	w.steps = append(w.steps, label)
	time.Sleep(time.Millisecond)
	m := w.m
	var generation uint64
	var price priceFold
	if m.spend != nil {
		generation, price = m.spend.generation, m.spend.price
	}
	writing, _ := price.(priceWriting)
	stale := ""
	switch p := msg.(type) {
	case spendMsg:
		if m.pageSpend() == nil || generation != p.generation {
			stale = "history"
		} else {
			w.read[p.machine] = p.source
		}
	case priceMsg:
		if m.pageSpend() == nil || writing.save != p.save {
			stale = "price"
		} else if p.err == nil {
			w.saves[p.save].saved[p.machine.Handle] = true
		}
	case quotaPrepareMsg:
		if m.fold.kind != foldUsage || m.quotaDetails.generation != p.generation {
			stale = "offer"
		}
	case quotaRedeemMsg:
		sending, ok := m.quotaDetails.review.(reviewSending)
		if !ok || sending.input.RequestID != p.confirm.input.RequestID {
			stale = "redeem"
		}
	}
	var before []string
	if stale != "" {
		before = w.snapshot()
		w.hits["stale "+stale]++
		if w.seed > 12 && stale == "price" {
			w.hits["random stale price"]++
		}
	}
	_, cmd := m.Update(msg)
	if stale != "" {
		after := w.snapshot()
		for i := range max(len(before), len(after)) {
			a, b := "<absent>", "<absent>"
			if i < len(before) {
				a = before[i]
			}
			if i < len(after) {
				b = after[i]
			}
			if a != b {
				common := 0
				for common < min(len(a), len(b)) && a[common] == b[common] {
					common++
				}
				start := max(0, common-24)
				w.fail("stale: %s reply changed line %d at byte %d from %.120q to %.120q", stale, i, common, a[start:], b[start:])
			}
		}
	}
	advanced, reads := false, 0
	if v := m.spend; v != nil {
		advanced = v.generation != generation
		if advanced {
			w.read = map[string]source{}
		}
		if _, wasEditing := price.(priceEditing); !wasEditing {
			if _, editing := v.price.(priceEditing); editing {
				w.editRow, w.targets = v.cursor, w.machines()
			}
		}
		if next, ok := v.price.(priceWriting); ok && w.saves[next.save] == nil {
			row, targets := w.editRow, w.targets
			if label == "x" {
				row, targets = v.cursor, w.machines()
			}
			parts := strings.SplitN(row, " ", 3)
			if len(parts) != 3 || parts[0] != "model" {
				w.fail("request: price save has no model row: %q", row)
			}
			w.saves[next.save] = &walkSave{model: strings.TrimSpace(parts[2]), clear: label == "x", targets: targets,
				bodies: map[string][]byte{}, saved: map[string]bool{}}
			actual := make([]string, 0, len(next.save.draft.targets))
			for _, host := range next.save.draft.targets {
				actual = append(actual, host.Handle)
			}
			if !slices.Equal(actual, targets) {
				w.fail("request: price targets %v, want %v", actual, targets)
			}
			if v.machine != "" {
				w.hits["filtered save"]++
			}
			if w.seed > 12 && w.r.IntN(2) == 0 {
				w.failWrite = targets[w.r.IntN(len(targets))]
			}
		}
		if p, ok := msg.(priceMsg); ok && stale == "" {
			save := w.saves[p.save]
			_, closed := v.price.(priceClosed)
			if closed != (len(save.saved) == len(save.targets)) {
				w.fail("request: price fold closed=%t with %d of %d saved", closed, len(save.saved), len(save.targets))
			}
			outcome := "price saved"
			if save.clear {
				outcome = "price cleared"
			}
			if shown := usageLineText(m.statusPresentation().row); strings.Contains(shown, outcome) != closed {
				w.fail("request: receipt %q while closed=%t, expected %q on close", shown, closed, outcome)
			}
		}
		if _, wasOpen := price.(priceClosed); !wasOpen && price != nil {
			if _, closed := v.price.(priceClosed); closed {
				switch msg.(type) {
				case spendMsg, priceMsg:
					w.hits["reply closed fold"]++
				}
			}
		}
	}

	seen := map[string]bool{}
	for cmds := []tea.Cmd{cmd}; len(cmds) > 0; {
		c := cmds[0]
		cmds = cmds[1:]
		if c == nil {
			continue
		}
		start := len(w.traffic)
		done := make(chan tea.Msg, 1)
		go func() { done <- c() }()
		synctest.Wait()
		var reply tea.Msg
		select {
		case reply = <-done:
		default:
			w.sleepers = append(w.sleepers, done)
			continue // Asleep on a timer. The walk advances the clock itself.
		}
		reqs := w.traffic[start:]
		switch p := reply.(type) {
		case tea.BatchMsg:
			cmds = append(cmds, p...)
			continue
		case spendMsg:
			v := m.spend
			if !advanced || v.generation != generation+1 || p.generation != v.generation || len(reqs) != 1 {
				w.fail("request: history reply %d with %d requests at generation %d → %d", p.generation, len(reqs), generation, v.generation)
			}
			r := reqs[0]
			q := r.url.Query()
			account := ""
			if v.account.machine.Handle == p.machine {
				account = v.account.ID
			}
			at, _ := time.Parse(time.RFC3339Nano, q.Get("at"))
			if r.machine != p.machine || r.method != http.MethodGet || r.url.Path != api.UsageHistoryPath ||
				q.Get("days") != strconv.Itoa(v.days) || q.Get("provider") != v.provider || q.Get("account") != account ||
				!at.Equal(v.asOf) || q.Get("timeZone") != v.asOf.Location().String() {
				w.fail("request: %s history %s, want days=%d provider=%q account=%q at=%s", r.machine, r.url, v.days, v.provider, account, v.asOf)
			}
			if seen[p.machine] || !slices.Contains(w.machines(), p.machine) {
				w.fail("request: unexpected or duplicate history for %s", p.machine)
			}
			seen[p.machine], reads = true, reads+1
		case priceMsg:
			w.checkPrice(p, reqs)
		case usageMsg, quotaPrepareMsg, quotaRedeemMsg:
		default:
			continue
		}
		w.pending = append(w.pending, reply)
	}
	w.failWrite = ""
	if advanced && reads != len(w.machines()) {
		w.fail("request: generation changed with %d of %d history reads", reads, len(w.machines()))
	}
	w.check()
}

func (w *usageWalk) checkPrice(p priceMsg, reqs []walkRequest) {
	s := w.saves[p.save]
	id := p.machine.Handle
	if s == nil || !slices.Contains(s.targets, id) {
		w.fail("request: price message for unselected machine %q", id)
	}
	if s.saved[id] {
		w.fail("never rebuilt: saved machine %s retried", id)
	}
	var body []byte
	for _, r := range reqs {
		if r.method != http.MethodPut {
			continue
		}
		if r.machine != id || body != nil {
			w.fail("request: unexpected price write to %s", r.machine)
		}
		body = r.body
	}
	if first := s.bodies[id]; first != nil {
		if !bytes.Equal(first, body) {
			w.fail("never rebuilt: %s retry %s differs from %s", id, body, first)
		}
		w.hits["retry bytes"]++
		if w.seed > 12 {
			w.hits["random retry"]++
		}
	} else if body != nil {
		s.bodies[id] = body
	}
	if body != nil {
		var change api.UsagePriceChange
		if json.Unmarshal(body, &change) != nil || change.Model != s.model || (change.Price == nil) != s.clear {
			w.fail("request: price body %s, want model %q clear=%t", body, s.model, s.clear)
		}
		if s.clear {
			w.hits["clear sent"]++
		}
	}
}

func (w *usageWalk) check() {
	m := w.m
	if m.fold.kind != foldUsage {
		return
	}
	capacity, width := m.usageSize()
	if width != w.width {
		w.fail("fit: body width %d, pane gives %d", width, w.width)
	}
	lines, raised := m.usageLines(capacity, width)
	for _, l := range lines {
		if l.width() > w.width {
			w.fail("fit: %d cells at %d: %q", l.width(), w.width, usageLineText(l))
		}
		if text := usageLineText(l); strings.HasPrefix(text, "↑ ") || strings.HasPrefix(text, "↓ ") {
			w.hits["scroll"]++
		}
	}
	if m.fold.usage.showKeys {
		w.hits["key list"]++
		i := 2
		for _, entry := range visibleBindings(m.usageKeyTable()) {
			indent := len([]rune(entry.show)) + 1
			for j, text := range wrapped(entry.label, max(1, width-indent)) {
				if i >= len(lines) || strings.HasPrefix(usageLineText(lines[i]), "↓ ") {
					return
				}
				want := entry.show + " " + text
				if j > 0 {
					want = strings.Repeat(" ", indent) + text
				}
				if got := usageLineText(lines[i]); got != want {
					w.fail("fit: key list line %q, want %q", got, want)
				}
				i++
			}
		}
		return
	}
	// The key list replaces the body. Manual page scrolling can leave the
	// cursor's block offscreen until a resize or a cursor action.
	if m.fold.usage.spend {
		v := m.spend
		blocks := spendLines(*v, width)
		at := slices.IndexFunc(blocks, func(b usageBlock) bool { return b.row != "" && b.row == v.cursor })
		if at < 0 {
			at = slices.IndexFunc(blocks, func(b usageBlock) bool { return b.row != "" })
		}
		if at >= 0 && v.cursor != blocks[at].row &&
			!slices.ContainsFunc(w.machines(), func(id string) bool { return w.read[id] == nil }) {
			w.fail("cursor: settled cursor %q, drawn on %q", v.cursor, blocks[at].row)
		}
		w.checkCursor(blocks, raised, at, capacity)
		if _, closed := v.price.(priceClosed); !closed {
			if width < 68 {
				w.hits["narrow price"]++
			}
			if at < 0 || blocks[at].price == nil || blocks[at].row != v.cursor ||
				!strings.Contains(walkText(blocks[at].lines[1:]), "saves to") {
				w.fail("cursor: price fold lacks its row %q", v.cursor)
			}
		}
		w.checkTotals(blocks)
	} else {
		at := slices.IndexFunc(m.usage, func(p api.QuotaProfileView) bool { return p.Key == m.quotaDetails.key })
		if len(m.usage) > 0 && at < 0 {
			w.fail("cursor: quota account %q absent", m.quotaDetails.key)
		}
		if at >= 0 {
			at++
		}
		w.checkCursor(m.quotaBlocks(width), raised, at, capacity)
	}
}

func (w *usageWalk) checkCursor(blocks []usageBlock, raised []bool, at, capacity int) {
	for i, b := range blocks {
		if b.cursor != (at == i) {
			w.fail("cursor: block %d (%q) selected=%t, want block %d", i, b.row, b.cursor, at)
		}
		for _, l := range b.lines {
			if l.width() > w.width {
				w.fail("fit: block %q has %d cells at %d: %q", b.row, l.width(), w.width, usageLineText(l))
			}
		}
	}
	if at >= 0 && w.m.fold.usage.scrolled != [2]int{capacity, w.width} && !slices.Contains(raised, true) {
		w.fail("cursor: block %d (%q) scrolled off the drawn page", at, blocks[at].row)
	}
}

func walkText(lines []line) string {
	var fields []string
	for _, l := range lines {
		fields = append(fields, strings.Fields(usageLineText(l))...)
	}
	return strings.Join(fields, " ")
}

func (w *usageWalk) checkTotals(blocks []usageBlock) {
	v := w.m.spend
	scope := walkText(blocks[0].lines)
	var filter string
	switch {
	case v.account.ID != "":
		w.hits["account filter"]++
		filter = "only " + v.account.Label + " on " + v.account.machine.Label
	case v.machine != "":
		for _, host := range w.local.Machines {
			if host.Machine == v.machine {
				filter = "only " + host.Name
			}
		}
	}
	for _, word := range strings.Fields(filter) {
		if len(word) > w.width {
			word = word[:w.width-1] + "…"
		}
		if !strings.Contains(scope, word) {
			w.fail("totals: range %q omits %q", scope, filter)
		}
	}
	if v.provider != "" {
		w.hits["provider filter"]++
		if v.account.ID == "" && !strings.Contains(scope, "only "+strings.ToLower(v.provider)) {
			w.fail("totals: range %q omits provider %q", scope, v.provider)
		}
	}
	type sums struct {
		values                    [6]int64
		records, unpriced, priced int
		reported, cents           int
	}
	add := func(sum sums, row api.UsageHistoryTotals) sums {
		for i, n := range [...]int64{row.Tokens, row.Input, row.Output, row.Reasoning, row.CacheRead, row.CacheWrite} {
			sum.values[i] += n
		}
		sum.records, sum.unpriced, sum.reported = sum.records+row.Records, sum.unpriced+row.Unpriced, sum.reported+row.Reported
		if row.CostUSD != nil {
			sum.priced++
			sum.cents += int(math.Round(100 * *row.CostUSD))
		}
		return sum
	}
	count := func(n int64) string {
		if n < 1000 {
			return strconv.FormatInt(n, 10)
		}
		return usageSignificant(float64(n))
	}
	cost := func(n sums, total bool) string {
		switch {
		case n.records == 0:
			return "—"
		case n.priced == 0:
			return "no price"
		}
		prefix := ""
		if n.reported < n.records-n.unpriced {
			prefix = "≈"
		}
		return prefix + spendDollars(float64(n.cents)/100, total)
	}
	cells := func(tokens, dollars string) []string {
		if w.width >= 68 && dollars != "" {
			return []string{tokens, dollars}
		}
		return []string{cmp.Or(dollars, tokens)}
	}
	want := map[string][]string{}
	models := map[string]sums{}
	hosts := w.machines()
	if v.account.ID != "" {
		hosts = []string{v.account.machine.Handle}
	}
	var window *api.UsageHistory
	var all sums
	marks, reading := 0, false
	for _, id := range hosts {
		var host sums
		mark := ""
		switch s := w.read[id].(type) {
		case sourceReady:
			p := s.page
			if window == nil {
				window = &p
			}
			if p.Days != window.Days || p.TimeZone != window.TimeZone || !p.From.Equal(window.From) || !p.Until.Equal(window.Until) {
				mark = "not counted"
				if w.seed > 12 {
					w.hits["random window mismatch"]++
				}
				break
			}
			for _, row := range p.Models {
				key := "model " + row.Provider + " " + row.Label
				host, all, models[key] = add(host, row.Totals), add(all, row.Totals), add(models[key], row.Totals)
			}
		case sourceFailed:
			mark = "no answer"
		default:
			mark, reading = "reading…", true
		}
		tokens := "—"
		if host.records != 0 {
			tokens = count(host.values[0])
		}
		if mark != "" {
			marks++
			want["machine "+id] = cells("", mark)
		} else {
			want["machine "+id] = cells(tokens, cost(host, false))
		}
	}
	summary := "no usage in this range"
	switch {
	case all.records != 0:
		number := count(all.values[0])
		if w.width >= 68 && len(blocks[1].lines) == 1 {
			number = groupedDigits(int(all.values[0]))
		}
		sessions := "sessions"
		if all.records == 1 {
			sessions = "session"
		}
		summary = fmt.Sprintf("%s %s tokens %d %s", cost(all, true), number, all.records, sessions)
		if reading {
			summary += " reading…"
		}
	case reading:
		summary = "reading…"
	case marks == len(hosts):
		summary = "no answer"
	}
	if got := strings.ReplaceAll(walkText(blocks[1].lines), " · ", " "); got != summary {
		w.fail("totals: summary %q, want %q", got, summary)
	}
	if len(hosts) <= 1 || all.records == 0 && marks == 0 {
		clear(want)
	} else if all.records != 0 && marks > 0 {
		w.hits["marked machine"]++
	}
	for key, total := range models {
		want[key] = cells(count(total.values[0]), cost(total, false))
	}
	if all.records != 0 {
		for i, kind := range []string{"input", "output", "  of it reasoning", "cache read", "cache write"} {
			want["kind "+kind] = cells(count(all.values[i+1]), "")
		}
	}
	var notes []string
	for _, b := range blocks {
		if b.row == "" {
			notes = append(notes, walkText(b.lines))
			continue
		}
		if strings.HasPrefix(b.row, "period ") {
			continue
		}
		values := want[b.row]
		l := b.lines[0]
		if len(values) == 0 || len(l) < 2+len(values) || !slices.EqualFunc(l[2:2+len(values)], values,
			func(s span, want string) bool { return strings.TrimSpace(s.text) == want }) {
			w.fail("totals: row %q draws %q, want cells %q", b.row, usageLineText(l), values)
		}
		delete(want, b.row)
	}
	if len(want) != 0 {
		w.fail("totals: missing rows %v", want)
	}
	if all.unpriced > 0 {
		note := fmt.Sprintf("cost leaves out %d of %d records", all.unpriced, all.records)
		if !strings.Contains(strings.Join(notes, " "), note) {
			w.fail("totals: missing %q", note)
		}
	}
}

func (w *usageWalk) press(keys string) {
	for _, name := range strings.Fields(keys) {
		k := tea.KeyPressMsg{}
		if prefix, rest, ok := strings.Cut(name, "+"); ok {
			name = rest
			k.Mod = map[string]tea.KeyMod{"ctrl": tea.ModCtrl, "shift": tea.ModShift}[prefix]
		}
		k.Code = map[string]rune{"left": tea.KeyLeft, "right": tea.KeyRight, "up": tea.KeyUp, "down": tea.KeyDown,
			"pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown, "enter": tea.KeyEnter, "tab": tea.KeyTab,
			"esc": tea.KeyEscape, "backspace": tea.KeyBackspace}[name]
		if k.Code == 0 {
			k.Code = []rune(name)[0]
			if k.Mod == 0 {
				k.Text = name
			}
			if name == "U" {
				k.Code, k.ShiftedCode, k.Mod = 'u', 'U', tea.ModShift
			}
		}
		w.step(k.String(), k)
	}
}

func (w *usageWalk) resize(width, height int) {
	w.width = width
	columns := width + rowNameStart + 1
	w.m.width, w.m.rail.state.Columns = columns, columns
	w.m.height, w.m.rail.state.Rows = height, height
	w.step(fmt.Sprintf("resize %dx%d", width, height), struct{}{})
}

func walkReply(msg tea.Msg) string {
	switch p := msg.(type) {
	case spendMsg:
		return fmt.Sprintf("history %s/%d", p.machine, p.generation)
	case priceMsg:
		return fmt.Sprintf("price %s/%t", p.machine.Handle, p.err == nil)
	case usageMsg:
		return "profiles"
	case quotaPrepareMsg:
		return fmt.Sprintf("offer %d", p.generation)
	case quotaRedeemMsg:
		return "redeem"
	}
	return fmt.Sprintf("%T", msg)
}

func (w *usageWalk) land(i int) tea.Msg {
	p := w.pending[i]
	w.pending = slices.Delete(w.pending, i, i+1)
	w.step(walkReply(p), p)
	return p
}

func (w *usageWalk) reply(prefix string) tea.Msg {
	i := slices.IndexFunc(w.pending, func(msg tea.Msg) bool { return strings.HasPrefix(walkReply(msg), prefix) })
	if i < 0 {
		w.fail("walk: no pending %s reply", prefix)
	}
	return w.land(i)
}

func (w *usageWalk) drain() {
	for len(w.pending) > 0 {
		w.land(w.r.IntN(len(w.pending)))
	}
}

func (w *usageWalk) modelRow(id string) {
	for range 10 {
		if w.m.spend.cursor == id {
			return
		}
		w.press("down")
	}
	w.fail("cursor: could not reach %q", id)
}

func (w *usageWalk) run() {
	w.press("U")
	if w.seed <= 12 {
		w.reply("profiles")
		w.reply("offer ")
		w.resize(24, 17)
		w.press("? ?")
		w.resize(95, 36)
		w.press("tab enter y")
		redeem := w.reply("redeem")
		w.reply("offer ")
		w.press("enter y")
		w.step("duplicate redeem", redeem)
		w.reply("redeem")
		w.press("down")
		w.reply("offer ")
		w.profiles = []api.QuotaProfileView{w.profiles[2], w.profiles[0]}
		w.press("ctrl+r")
		w.drain()

		w.skewed = "machine-1"
		w.press("right")
		w.reply("history machine-1/")
		w.modelRow("model Codex visit")
		w.press("enter")
		w.reply("history machine-0/")
		w.drain()
		w.skewed = ""
		generation := w.m.spend.generation
		w.press("2 3")
		w.reply(fmt.Sprintf("history machine-0/%d", generation+1))
		w.reply(fmt.Sprintf("history machine-0/%d", generation+2))
		w.modelRow("model Codex   shared  ")
		w.press("enter")
		w.resize(23, 16)
		w.press("ctrl+u")
		w.step("type a long input price", tea.PasteMsg{Content: strings.Repeat("7", 32)})
		w.failWrite = "machine-1"
		w.press("enter")
		stalePrice := w.reply("price machine-0/")
		w.reply("price machine-1/")
		w.reply("price machine-2/")
		w.press("enter")
		w.reply("price machine-1/")
		w.step("old price reply after close", stalePrice)
		w.drain()

		w.resize(95, 28)
		w.press("m")
		w.drain()
		w.modelRow("model Codex   shared  ")
		w.press("x")
		w.step("old price reply during clear", stalePrice)
		w.drain()
		w.modelRow("model Codex   shared  ")
		w.press("enter 8 tab 7 enter")
		w.drain()
		w.press("m m m p")
		w.drain()
		w.press("a")
		w.drain()
	} else {
		w.press("right")
	}
	keys := strings.Fields("left right up down j k pgup pgdown 1 2 3 4 m p a enter x y n 7 . , tab shift+tab backspace ctrl+u ctrl+r esc ? q")
	for range 36 {
		m := w.m
		switch {
		case m.fold.kind != foldUsage:
			w.press("U")
		case len(w.pending) > 0 && w.r.IntN(3) == 0:
			w.land(w.r.IntN(len(w.pending)))
		case w.r.IntN(8) == 0:
			w.resize(23+w.r.IntN(178), minimumHeight+9+w.r.IntN(30))
		case w.r.IntN(10) == 0:
			w.press(strings.Repeat([]string{"down ", "up "}[w.r.IntN(2)], 12))
		default:
			key := keys[w.r.IntN(len(keys))]
			if m.fold.usage.spend && !m.fold.usage.showKeys {
				switch price := m.spend.price.(type) {
				case priceWriting:
					if w.seed > 12 && w.r.IntN(6) == 0 {
						key = "esc"
					} else if len(price.save.results) == len(price.save.draft.targets) && w.r.IntN(4) != 0 {
						key = "enter"
					} else if w.r.IntN(4) != 0 {
						i := slices.IndexFunc(w.pending, func(msg tea.Msg) bool {
							p, ok := msg.(priceMsg)
							return ok && p.save == price.save
						})
						if i >= 0 {
							w.land(i)
							continue
						}
					}
				case priceClosed:
					if strings.HasPrefix(m.spend.cursor, "model ") && w.r.IntN(3) == 0 {
						key = []string{"enter", "x"}[w.r.IntN(2)]
					}
				}
			}
			w.press(key)
		}
	}
}
