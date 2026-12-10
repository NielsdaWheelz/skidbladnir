package sessionui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	content, start, top, end := m.quotaView(capacity, width)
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
