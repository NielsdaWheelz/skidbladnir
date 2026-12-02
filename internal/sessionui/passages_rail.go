package sessionui

import (
	"net/http"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
)

type passageCheckout struct {
	view    *passageView
	report  *checkout.Report
	diff    *api.ReviewPage
	request api.ReviewPageRequest
	err     error
}

func (p *passageView) readCheckout() tea.Cmd {
	if p.width < compositor.WideColumns || p.gitReading {
		return nil
	}
	ref := p.ref
	p.gitReading = true
	return func() tea.Msg {
		result := p.client.Checkout(p.ctx, ref)
		if !result.OK {
			return passageCheckout{view: p, err: result.Error}
		}
		report := result.Value.(checkout.Report)
		return passageCheckout{view: p, report: &report}
	}
}

func (p *passageView) gitDiff(file api.ReviewFile) tea.Cmd {
	if p.checkout == nil {
		return nil
	}
	req := pageRequest(p.ref, "diff", &file, "")
	req.Worktree = p.checkout.Folder
	machine := p.ref.Machine
	return func() tea.Msg {
		var page api.ReviewPage
		err := p.client.Review(p.ctx, machine, http.MethodPost, "/v1/review-pages", req, &page)
		return passageCheckout{view: p, diff: &page, request: req, err: err}
	}
}

func (p *passageView) acceptCheckout(message passageCheckout) {
	if message.view != p {
		return
	}
	if message.diff != nil {
		if message.err != nil {
			p.notice = reviewError(message.err)
			return
		}
		p.diff = &checkoutDiff{ctx: p.ctx, client: p.client, ref: p.ref, request: message.request,
			book: capturedPage(*message.diff), width: p.width, height: p.height}
		return
	}
	p.gitReading = false
	if message.report != nil {
		p.checkout = message.report
	}
}
