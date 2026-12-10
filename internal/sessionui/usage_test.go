package sessionui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/color"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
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
	text := func(l line) string {
		var text strings.Builder
		for _, s := range l {
			text.WriteString(s.text)
		}
		return text.String()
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
						for _, word := range strings.Fields(text(l)) {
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
							t.Fatalf("view %d, fold %d, width %d: %q is %d cells", i, j, width, text(l), l.width())
						}
						for _, word := range strings.Fields(text(l)) {
							cut, ok := strings.CutSuffix(word, "…")
							if !words[word] && !(ok && slices.ContainsFunc(labels, func(label string) bool { return strings.HasPrefix(label, cut) })) {
								t.Fatalf("view %d, fold %d, width %d: %q cuts the word %q", i, j, width, text(l), word)
							}
						}
						if b.cursor {
							cursor = append(cursor, strings.Fields(text(l))...)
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
