package sessionui

import (
	"errors"
	"net/http"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
)

type passageDetail struct {
	ledger          *ledgerInspector
	openPublication *passageFigureButton
	figureIndex     int
	figure          *passageFigure
	title           string
	conversation    api.ReviewConversation
	epoch           string
	block           *api.ReviewBlock
	plan            *passagePlan
	problem         string
	top             int
}

type passageDetailRead struct {
	view   *passageView
	detail *passageDetail
	block  *api.ReviewBlock
	export *api.ReviewPlanExport
	err    error
}

func (p *passageView) selectedLiveBlock() *api.ReviewBlock {
	caret := p.book.caret.block
	if caret != p.book.anchor.block || caret < 0 || caret >= len(p.book.page.Blocks) ||
		!p.workCurrent || p.window.Conversation == nil || p.latest.Conversation == nil ||
		*p.window.Conversation != *p.latest.Conversation || p.window.Epoch != p.latest.Epoch || !api.ValidUUID(p.window.Epoch) {
		return nil
	}
	return &p.book.page.Blocks[caret]
}

func (p *passageView) selectedDetailBlock() *api.ReviewBlock {
	block := p.selectedLiveBlock()
	if block == nil || block.Detail == nil {
		return nil
	}
	return block
}

func (p *passageView) openDetail() tea.Cmd {
	p.browser.status.begin()
	block := p.selectedDetailBlock()
	if block == nil {
		return nil
	}
	ref, selected := p.ref, *block.Detail
	detail := &passageDetail{conversation: *p.window.Conversation, epoch: p.window.Epoch}
	request := pageRequest(ref, "conversation", nil, "")
	request.Conversation, request.Epoch, request.Detail = &detail.conversation, detail.epoch, &selected
	p.detail = detail
	if block.IsProposedPlan() {
		detail.plan = &passagePlan{selected: selected}

		return func() tea.Msg {
			export, err := p.client.ReviewPlanExport(p.ctx, ref, detail.conversation, detail.epoch, selected)
			return passageDetailRead{view: p, detail: detail, export: &export, err: err}
		}
	}
	return func() tea.Msg {
		var page api.ReviewPage
		err := p.client.Review(p.ctx, ref.Machine, http.MethodPost, "/v1/review-pages", request, &page)
		result := passageDetailRead{view: p, detail: detail, err: err}
		if err != nil {
			return result
		}
		if page.Session != ref.SessionRef() || page.Conversation == nil ||
			*page.Conversation != detail.conversation || page.Epoch != detail.epoch || len(page.Blocks) != 1 ||
			page.Blocks[0].Detail == nil || *page.Blocks[0].Detail != selected {
			result.err = errors.New("selected item changed")
			return result
		}
		result.block = &page.Blocks[0]
		return result
	}
}

func (p *passageView) detailProblem() string {
	d := p.detail
	if d.figure != nil && d.figure.problem != "" {
		return d.figure.problem
	}
	if d.problem != "" {
		return d.problem
	}
	if p.latest.Conversation == nil || *p.latest.Conversation != d.conversation || p.latest.Epoch != d.epoch ||
		(d.plan != nil || d.figure != nil) && !p.workCurrent {
		return "conversation changed"
	}
	if d.ledger != nil && d.ledger.target != nil && (p.latest.Target == nil || *p.latest.Target != *d.ledger.target) {
		return "conversation changed"
	}
	return ""
}

func (p *passageView) paintDetail(stage func(int, string)) {
	detail := p.detail
	if detail.ledger != nil {
		p.paintLedgerInspector(p.textW, p.height, stage)
		return
	}
	if detail.plan != nil {
		p.paintPlan(stage)
		return
	}
	if detail.figure != nil {
		p.paintFigure(stage)
		return
	}
	if detail.title != "" {
		stage(2, detail.title)
	} else {
		stage(2, "item details")
	}
	if p.detailProblem() == "" {
		if detail.block == nil {
			stage(4, "opening item details…")
		} else {
			p.paintDetailText(detail.block.VisibleText, stage)
		}
	}
	if detail.block != nil && len(detail.block.Figures) > 0 && p.planCurrent() {
		p.paintFigureChoice(stage)
	} else {
		p.paintModalFooter(stage, "↑↓/pgup/pgdn read · esc back")
	}
}

func (p *passageView) paintDetailText(text string, stage func(int, string)) {
	var lines []string
	for line := range strings.SplitSeq(text, "\n") {
		lines = append(lines, strings.Split(ansi.Hardwrap(displaytext.SingleLine(line), p.textW, true), "\n")...)
	}
	height := max(1, p.height-6)
	p.detail.top = min(p.detail.top, max(0, len(lines)-height))
	for i, line := range lines[p.detail.top:min(len(lines), p.detail.top+height)] {
		stage(4+i, line)
	}
}
