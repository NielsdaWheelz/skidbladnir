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
	title        string
	conversation api.ReviewConversation
	epoch        string
	block        *api.ReviewBlock
	problem      string
	top          int
}

type passageDetailRead struct {
	view   *passageView
	detail *passageDetail
	block  *api.ReviewBlock
	err    error
}

func (p *passageView) selectedDetail() *api.ReviewItemDetail {
	caret := p.book.caret.block
	if caret != p.book.anchor.block || caret < 0 || caret >= len(p.book.page.Blocks) ||
		!p.workCurrent || p.window.Conversation == nil || p.latest.Conversation == nil ||
		*p.window.Conversation != *p.latest.Conversation || p.window.Epoch != p.latest.Epoch || !api.ValidUUID(p.window.Epoch) {
		return nil
	}
	return p.book.page.Blocks[caret].Detail
}

func (p *passageView) openDetail() tea.Cmd {
	selected := p.selectedDetail()
	if selected == nil {
		return nil
	}
	detail := &passageDetail{conversation: *p.window.Conversation, epoch: p.window.Epoch}
	request := pageRequest(p.ref, "conversation", nil, "")
	request.Conversation, request.Epoch, request.Detail = &detail.conversation, detail.epoch, selected
	p.detail = detail
	return func() tea.Msg {
		var page api.ReviewPage
		err := p.client.Review(p.ctx, p.ref.Machine, http.MethodPost, "/v1/review-pages", request, &page)
		result := passageDetailRead{view: p, detail: detail, err: err}
		if err != nil {
			return result
		}
		if page.Session != p.ref.SessionRef() || page.Conversation == nil ||
			*page.Conversation != detail.conversation || page.Epoch != detail.epoch || len(page.Blocks) != 1 ||
			page.Blocks[0].Detail == nil || *page.Blocks[0].Detail != *selected {
			result.err = errors.New("selected item changed")
			return result
		}
		result.block = &page.Blocks[0]
		return result
	}
}

func (p *passageView) paintDetail(stage func(int, string)) {
	detail := p.detail
	if detail.title != "" {
		stage(2, detail.title)
	} else {
		stage(2, "item details")
	}
	switch {
	case p.latest.Conversation == nil || *p.latest.Conversation != detail.conversation || p.latest.Epoch != detail.epoch:
		stage(4, "conversation changed")
	case detail.problem != "":
		stage(4, displaytext.SingleLine(detail.problem))
	case detail.block == nil:
		stage(4, "opening item details…")
	default:
		var lines []string
		for line := range strings.SplitSeq(detail.block.VisibleText, "\n") {
			lines = append(lines, strings.Split(ansi.Hardwrap(displaytext.SingleLine(line), p.textW, true), "\n")...)
		}
		height := max(1, p.height-6)
		detail.top = min(detail.top, max(0, len(lines)-height))
		for i, line := range lines[detail.top:min(len(lines), detail.top+height)] {
			stage(4+i, line)
		}
	}
	stage(p.height-2, "↑↓/pgup/pgdn read · esc back")
}
