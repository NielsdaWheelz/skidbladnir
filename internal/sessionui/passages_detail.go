package sessionui

import (
	"cmp"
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

func (p *passageView) detailPage() pageContent {
	d := p.detail
	switch {
	case d.plan != nil:
		page := pageContent{title: "proposed plan"}
		if p.detailProblem() == "" {
			if d.plan.export == nil {
				page.empty = "opening proposed plan…"
			} else {
				page.rows = detailTextRows(d.plan.export.Markdown, p.textW)
			}
		}
		return page
	case d.figure != nil:
		return p.figurePage()
	default:
		page := pageContent{title: cmp.Or(d.title, "item details")}
		if p.detailProblem() == "" {
			if d.block == nil {
				page.empty = "opening item details…"
			} else {
				page.rows = detailTextRows(d.block.VisibleText, p.textW)
			}
		}
		return page
	}
}

func detailTextRows(text string, width int) []line {
	var rows []line
	for raw := range strings.SplitSeq(text, "\n") {
		for part := range strings.SplitSeq(ansi.Hardwrap(displaytext.SingleLine(raw), max(1, width-2), true), "\n") {
			rows = append(rows, line{{text: part}})
		}
	}
	return rows
}

func (p *passageView) scrollDetail(step int) {
	d := p.detail
	if d.ledger != nil {
		width := p.textW
		if side := p.ledgerSideWidth(); side != 0 {
			width = side - 2
		}
		page, _ := p.ledgerPage(width)
		last := max(0, len(page.rows)-1)
		d.top = min(max(0, min(d.top, last)+step), last)
		return
	}
	cursor := &d.top
	if d.figure != nil {
		cursor = &d.figure.row
	}
	last := max(0, len(p.detailPage().rows)-1)
	*cursor = min(max(0, min(*cursor, last)+step), last)
}
