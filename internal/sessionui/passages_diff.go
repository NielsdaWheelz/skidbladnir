package sessionui

import (
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (p *passageView) canReadDiff(kind string) bool {
	page := p.latest
	return page.Session == p.ref.SessionRef() && page.Conversation != nil && api.ValidUUID(page.Epoch) &&
		slices.Contains(page.Capabilities, kind) && (kind != "workspace-diff" || p.workCurrent && page.WorkspaceCWD != "")
}

func hasWorkEdits(work api.ReviewWork) bool {
	switch work.Kind {
	case "turn", "agent", "child", "subagent":
		return work.ID != ""
	default:
		return false
	}
}

func (p *passageView) openPassageDiff(kind string, selected api.ReviewWork) tea.Cmd {
	if !p.canReadDiff(kind) {
		return nil
	}
	req := pageRequest(p.ref, kind, nil, "")
	req.Epoch, req.Conversation = p.latest.Epoch, p.latest.Conversation
	if kind == "workspace-diff" {
		req.WorkspaceCWD = p.latest.WorkspaceCWD
	} else {
		req.Latest = true
		switch selected.Kind {
		case "turn":
			req.Turn = selected.ID
			if selected.ParentID != "" && selected.ParentID != req.Conversation.Thread {
				req.WorkID = selected.ParentID
			}
		case "agent", "child", "subagent":
			req.WorkID = selected.ID
		}
	}
	p.diff = &checkoutDiff{
		ctx: p.ctx, client: p.client, ref: p.ref, request: req, width: p.width, height: p.height,
		book: capturedPage(api.ReviewPage{TabLabel: p.latest.TabLabel}),
	}
	return p.diff.fetch("")
}

func (p *passageView) recheckDiff() {
	if p.diff == nil || p.diff.request.Epoch == "" {
		return
	}
	req, page := p.diff.request, p.latest
	if !p.canReadDiff(req.Kind) || page.Epoch != req.Epoch || *page.Conversation != *req.Conversation ||
		req.Kind == "workspace-diff" && page.WorkspaceCWD != req.WorkspaceCWD {
		p.diff = nil
		p.notice = "diff scope changed · reopen"
	}
}
