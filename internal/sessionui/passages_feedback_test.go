package sessionui

import (
	tea "charm.land/bubbletea/v2"
	"errors"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestReaderErrorAboveFooter(t *testing.T) {
	for _, width := range []int{32, 80} {
		m := &model{standalone: true, width: width, height: 14, ground: ground{noColor: true}, cursor: -1}
		p := &passageView{width: width, height: 11, ground: &m.ground, triage: &m.triage, browser: m}
		m.tenant = p
		p.latest.Activity = "offline"
		p.focus = passageEditor
		m.settleBar()
		if m.chatPaint.rows != nil {
			t.Fatal("settling the bar painted the reader")
		}
		quiet := strings.Split(ansi.Strip(m.View().Content), "\n")
		if strings.TrimSpace(quiet[p.height]) != "" {
			t.Fatalf("quiet status: %q", quiet[p.height])
		}
		p.fail("source offline")
		m.settleBar()
		failed := strings.Split(ansi.Strip(m.View().Content), "\n")
		if strings.Join(quiet[:p.height], "\n") != strings.Join(failed[:p.height], "\n") {
			t.Fatal("feedback moved reader content")
		}
		check := func(want string) {
			t.Helper()
			m.settleBar()
			screen := ansi.Strip(m.View().Content)
			rows := strings.Split(screen, "\n")
			if len(rows) != m.height || strings.TrimSpace(rows[len(rows)-3]) != want || strings.TrimSpace(rows[len(rows)-1]) == "" || strings.Count(screen, want) != 1 {
				t.Fatalf("width %d: expected %q once just above the footer, got:\n%s", width, want, screen)
			}
		}
		check("error · source offline")
		p.inputHistory = &passageInputHistory{}
		check("error · source offline")
		p.inputHistory = nil
		p.detail = &passageDetail{problem: "item unavailable"}
		p.fail("close refused")
		check("error · close refused  +1")
		m.status.begin()
		check("error · item unavailable")
		p.detail = nil
		p.receipt("copied")
		check("copied")
		m.tenant = nil
		if got := m.statusPresentation().row; len(got) != 1 || got[0].text != "copied" {
			t.Fatalf("result lost after teardown: %v", got)
		}
	}
}

func TestReaderReceiptAfterNavigation(t *testing.T) {
	m := &model{cursor: -1, width: 80, height: 24}
	p := &passageView{browser: m, ground: &m.ground, triage: &m.triage}
	m.tenant = p
	op := m.status.begin()
	m.tenant = nil
	p.Update(passageControlAnswer{op, p, errors.New("control unavailable")})
	if got := m.status.result(); got != (statusFailure{"control unavailable"}) {
		t.Fatalf("missing original result: %v", got)
	}
	m.status.begin()
	m.receipt("newer command finished")
	p.Update(passageControlAnswer{op, p, errors.New("old result")})
	if got := m.status.result(); got != (statusReceipt{"newer command finished"}) {
		t.Fatalf("stale result replaced the foreground: %v", got)
	}
}

func TestReaderIssuesRevisitsEveryEmbeddedView(t *testing.T) {
	m := &model{standalone: true, width: 65, height: 16, cursor: -1, ground: ground{noColor: true}}
	p := &passageView{width: 65, height: 13, browser: m, ground: &m.ground, triage: &m.triage, latestFailure: "source unavailable"}
	m.tenant = p
	for _, diff := range []*checkoutDiff{nil, {owner: p, width: p.width, height: p.height, ground: p.ground, request: api.ReviewPageRequest{Kind: "workspace-diff"}, loadError: "comparison unavailable", basePicker: &diffBasePicker{refs: []string{"selected"}}}} {
		p.diff = diff
		issue := "source unavailable"
		if diff != nil {
			issue = diff.loadError
		}
		m.settleBar()
		normal := m.View().Content
		m.Update(tea.KeyPressMsg{Code: tea.KeyF2})
		if pg := m.page(); pg == nil || pg.previous != p || m.chat() != nil {
			t.Fatal("issues did not retire the exact reader")
		}
		if lines := strings.Split(m.View().Content, "\n"); len(lines) != m.height || !strings.Contains(lines[pageTitle], "current issues") ||
			!strings.Contains(lines[pageBody], issue) || !strings.Contains(lines[m.height-1], "esc back") {
			t.Fatalf("missing issue page: %v", lines)
		}
		m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		if after := m.View().Content; m.chat() != p || p.diff != diff || after != normal {
			t.Fatalf("issues page did not revisit the reader intact\nwant %q\n got %q", normal, after)
		}
	}
}
