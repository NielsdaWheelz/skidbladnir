package sessionui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

func TestCheckoutErrorStaysAboveFooter(t *testing.T) {
	m := &checkoutDiff{ground: &ground{noColor: true}, width: 42, height: 8,
		request: api.ReviewPageRequest{Kind: "workspace-diff"}}
	if rows := strings.Split(m.View().Content, "\n"); strings.TrimSpace(rows[m.height-2]) != "" {
		t.Fatal("checkout overwrote its reserved row")
	}
	m.Update(passageClipboardResult{statusOperation: m.status.beginEffect(), subject: "diff", err: errors.New("clipboard unavailable")})
	for _, picker := range []*diffBasePicker{nil, {refs: []string{"automatic"}}} {
		m.basePicker = picker
		rows := strings.Split(m.View().Content, "\n")
		if len(rows) != m.height || strings.TrimSpace(rows[m.height-2]) != "error · could not copy diff" {
			t.Fatalf("missing checkout error above footer: %q", rows)
		}
		if picker != nil && !strings.Contains(rows[m.height-1], "esc back") {
			t.Fatal("the error covered the comparison controls")
		}
	}
}

func TestCheckoutIssuesPreserveComparison(t *testing.T) {
	picker := &diffBasePicker{refs: []string{"one", "two"}, query: readerQuery("two", 0)}
	m := &checkoutDiff{ground: &ground{noColor: true}, width: 48, height: 9, basePicker: picker, loadError: "comparison unavailable", request: api.ReviewPageRequest{Kind: "workspace-diff"}}
	before := m.View().Content
	if !strings.Contains(before, "f2 issues") {
		t.Fatalf("issues shortcut unavailable: %s", before)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyF2})
	if !strings.Contains(m.View().Content, "current issues") {
		t.Fatal("missing issue body")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.basePicker != picker || m.View().Content != before {
		t.Fatal("issues changed the active picker")
	}
}

func TestBrowserCheckoutPopupHints(t *testing.T) {
	m := model{width: 80, height: 24, cursor: -1, ctx: t.Context(), ground: ground{noColor: true},
		client: fleetclient.New(t.TempDir(), fleet.Local{Name: "desktop", Machine: "desktop"})}
	m.rail.state.Stage = compositor.Stage{Width: 80, Height: 21}
	m.rebuild()
	keys := func() string {
		m.settleBar()
		rows := strings.Split(m.View().Content, "\n")
		return strings.TrimSpace(rows[m.footer().hints])
	}
	before := keys()
	if before == "" || m.openDiff(fleetclient.Reference{}, api.ReviewPageRequest{}) == nil {
		t.Fatal("fixture cannot start a checkout fetch with browser hints")
	}
	if !m.paneModal() {
		t.Fatal("checkout fetch released pane navigation")
	}
	if got := keys(); got != before {
		t.Fatalf("checkout fetch changed the browser hints: %q", got)
	}
	m.Update(diffFetched{})
	if got := keys(); got != "esc back" {
		t.Fatalf("popup hints: %q", got)
	}
	m.Update(diffClosed{})
	if got := keys(); got != before {
		t.Fatalf("browser hints did not return after popup close: %q", got)
	}

	operation := m.status.begin()
	m.openDiff(fleetclient.Reference{}, api.ReviewPageRequest{})
	m.rail.state.Stage.Height = 4
	_, command := m.Update(diffFetched{operation: operation})
	if command != nil || m.side.popup != popupNone || keys() == "esc back" {
		t.Fatal("a stage too small for the popup dispatched it or painted its hints")
	}
	if got := m.status.result(); got != (statusFailure{"enlarge to show changes"}) {
		t.Fatalf("small-stage refusal: %v", got)
	}
}
