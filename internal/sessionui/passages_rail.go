package sessionui

import (
	"context"
	"net/http"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type passageCheckout struct {
	view       *passageView
	generation uint64
	report     *checkout.Report
	diff       *api.ReviewPage
	request    api.ReviewPageRequest
	err        error
}

func (p *passageView) readCheckout() tea.Cmd {
	if p.width < compositor.WideColumns || p.gitTargetMissing {
		return nil
	}
	ref, client := p.ref, p.client
	return p.gitLane.read(p.ctx, true, func(ctx context.Context, generation uint64) tea.Msg {
		reply := passageCheckout{view: p, generation: generation}
		result := client.Checkout(ctx, ref)
		if result.OK {
			report := result.Value.(checkout.Report)
			reply.report = &report
		} else {
			reply.err = result.Error
		}
		return reply
	})
}

// A hidden view may never receive its cancelled flight's reply. Release it here;
// generation still distinguishes its late answer when the same view reopens.
func (p *passageView) retireCheckout() {
	p.gitLane.fence()
	p.gitLane.flight, p.gitLane.trailing = 0, false
	p.gitReview++
	p.checkout, p.gitFiles, p.gitHeadingY, p.gitShelfWidth = nil, nil, -1, 0
	p.gitError, p.gitReadAt = "", time.Time{}
}

func (p *passageView) checkoutReview(file *api.ReviewFile) tea.Cmd {
	if p.checkout == nil || p.checkout.Repository == nil {
		return nil
	}
	req := checkoutRequest(p.ref, p.checkout.Folder, file, "uncommitted", "")
	p.gitReview++
	id, ctx, client, machine := p.gitReview, p.ctx, p.client, p.ref.Machine
	return func() tea.Msg {
		var page api.ReviewPage
		err := client.Review(ctx, machine, http.MethodPost, "/v1/review-pages", req, &page)
		return passageCheckout{view: p, generation: id, diff: &page, request: req, err: err}
	}
}

func (p *passageView) acceptCheckout(message passageCheckout) tea.Cmd {
	if message.view != p {
		return nil
	}
	if message.diff != nil {
		if message.generation != p.gitReview {
			return nil
		}
		if message.err != nil {
			p.notice = reviewError(message.err)
			return nil
		}
		p.diff = &checkoutDiff{ctx: p.ctx, client: p.client, ref: p.ref, request: message.request,
			book: capturedPage(*message.diff), width: p.width, height: p.height}
		return nil
	}
	if _, current := p.gitLane.land(message.generation); !current {
		return nil
	}
	if message.report == nil || p.checkout != nil && message.report.Folder != p.checkout.Folder {
		p.gitReview++
		p.gitFiles, p.gitHeadingY, p.gitShelfWidth = nil, -1, 0
	}
	p.checkout, p.gitReadAt, p.gitError = message.report, time.Now(), ""
	if message.err != nil {
		p.gitError = "checkout unavailable"
	}
	if p.gitLane.trailing {
		return p.readCheckout()
	}
	return nil
}

// Inventory can announce a different worktree or active pane while the passage
// view is open. Its editor and conversation still belong to the original pane.
func (p *passageView) observeCheckoutTarget(peer fleetclient.Peer) tea.Cmd {
	if p.ref.Machine != peer.Machine {
		return nil
	}
	for _, row := range peer.Sessions {
		if row.Ref.Reference == p.ref && peer.OK {
			if row.CWD != p.cwd || p.gitTargetMissing {
				p.retireCheckout()
				p.cwd, p.gitTargetMissing = row.CWD, false
				return p.readCheckout()
			}
			return nil
		}
	}
	p.checkoutTargetGone()
	return nil
}

func (p *passageView) checkoutTargetGone() {
	if !p.gitTargetMissing {
		p.retireCheckout()
		p.gitError, p.gitTargetMissing = "checkout unavailable", true
	}
}
