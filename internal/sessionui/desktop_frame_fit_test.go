package sessionui

import (
	"fmt"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"slices"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/x/ansi"
)

func TestDesktopFrameSelectionFit(t *testing.T) {
	ref := fleetclient.Reference{Machine: "fixture", ConversationID: "reader"}
	m := model{
		tenant: &passageView{ref: ref},
		client: &fleetclient.Client{},
		peers:  []fleetclient.Peer{{Machine: ref.Machine, Label: "test", OK: true, Sessions: []fleetclient.Session{{Ref: fleetclient.Ref{Reference: ref}, CWD: "/fixture", Revision: "first"}}}},
	}
	m.sessionLineage = projectLineage(m.peers)
	m.side.report = &sideReport{shown: m.shown(), Report: checkout.Report{
		Folder: "/fixture", UnavailableAction: "commit", Push: &checkout.PushOffer{Reason: "push not ready"},
		ReviewCommand: &api.CheckoutPullRequest{Repository: "github.com/fixture/project", Base: "refs/heads/main", Head: "refs/heads/fixture"},
		Repository: &checkout.Repository{
			Branch: "topic", Default: &checkout.Default{Name: "main"},
			Committed: &checkout.Commits{Count: 1, Subjects: []string{"commit subject"}},
		},
	}}
	section := sideSection{heading: sideWords("selections 7", quietRole), total: 7}
	for i := 1; i <= 5; i++ {
		section.rows = append(section.rows, sideWords(fmt.Sprintf("%d  excerpt", i), inkRole))
	}
	for _, tc := range []struct {
		name            string
		rows, focus     int
		want, forbidden []string
	}{
		{"air absorbs section", 34, -1, []string{"selections 7", "1  excerpt", "5  excerpt", "… 2 more", "committed 1"}, nil},
		{"focused seven row floor", 7, 4, []string{"selections 7", "5  excerpt"}, []string{"1  excerpt", "… 6 more"}},
		{"unfocused floor", 7, -1, []string{"selections 7"}, []string{"1  excerpt", "5  excerpt"}},
		{"below minimum", 6, -1, nil, []string{"selections 7", "1  excerpt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := func(rows []line) []string {
				out := make([]string, len(rows))
				for i, row := range rows {
					var b strings.Builder
					for _, part := range row {
						b.WriteString(part.text)
					}
					out[i] = strings.TrimSpace(b.String())
				}
				return out
			}
			current := section
			if tc.rows < 7 {
				current = sideSection{}
			}
			got := text(m.sideLines(tc.rows, current, tc.focus))
			if len(got) != tc.rows {
				t.Fatalf("wanted %d side rows, got %d", tc.rows, len(got))
			}
			for _, wanted := range tc.want {
				if !slices.Contains(got, wanted) {
					t.Errorf("missing %q in %q", wanted, got)
				}
			}
			for _, forbidden := range tc.forbidden {
				if slices.Contains(got, forbidden) {
					t.Errorf("unexpected %q in %q", forbidden, got)
				}
			}
			if tc.rows == 34 {
				without := text(m.sideLines(tc.rows, sideSection{}, -1))
				if slices.Index(got, "committed 1") != slices.Index(without, "committed 1") {
					t.Errorf("selections moved the committed section despite available air")
				}
			}
			if tc.rows == 7 && tc.focus >= 0 {
				for i, want := range []string{"topic", "selections 7", "5  excerpt", "push not ready", "create pull request", "main", "commit"} {
					if !strings.Contains(got[i], want) {
						t.Errorf("row %d should contain %q, got %q", i, want, got[i])
					}
				}
			}
		})
	}
	m.rail.client = &compositor.Client{}
	for _, tc := range []struct{ columns, left, stage, height int }{
		{109, 0, 109, 6}, {110, 29, 81, 6}, {161, 29, 132, 6}, {162, 29, 100, 6}, {200, 29, 138, 6},
	} {
		t.Run(fmt.Sprint(tc.columns), func(t *testing.T) {
			m.rail.state.Columns, m.rail.state.Rows, m.height = tc.columns, 10, 10
			m.rail.state.Stage = compositor.Stage{Left: tc.left, Top: 1, Width: tc.stage, Height: tc.height}
			footer := m.footer()
			if m.onSide(tc.columns-1, 1) != (tc.columns >= 162) || m.onSide(tc.columns-1, footer.hints) {
				t.Fatal("sidebar hit region must stop above the full-width footer")
			}
			lines := make([]line, 10)
			lines[1] = line{{text: "list"}}
			chrome := paintedBrowser{lines: lines, footer: footer}
			m.window(&chrome)
			stage := stagePaint{rows: make([]string, tc.height)}
			stage.rows[0] = strings.Repeat("s", tc.stage)
			rendered := strings.Split(ansi.Strip(m.stageContent(chrome, stage)), "\n")
			body := rendered[1]
			if got := ansi.Cut(body, tc.left, tc.left+tc.stage); got != stage.rows[0] {
				t.Fatalf("stage clipped or overwritten: %q", got)
			}
			if strings.Contains(body, "list") != (tc.left > 0) {
				t.Fatalf("list visibility at %d: %q", tc.columns, body)
			}
			row := rendered[0]
			if strings.Contains(row, "topic") != (tc.columns >= 162) {
				t.Fatalf("sidebar visibility at %d: %q", tc.columns, row)
			}
		})
	}
}
