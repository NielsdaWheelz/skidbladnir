package sessionui

import (
	"context"
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// The transcript cursor already binds the item bytes across a split. This
// window adds a reader-side check that the page stays on the selected row.
type ledgerOutputWindow struct {
	blocks       []api.ReviewBlock
	older, newer string
}

type ledgerOutputRead struct {
	view   *passageView
	detail *ledgerInspector
	window ledgerOutputWindow
	copy   bool
	text   string
	err    error
}

func ledgerOutputParts(b api.ReviewBlock) [2]*api.ReviewByteRange {
	if b.Step == nil || b.Role != api.ReviewWorkRow {
		return [2]*api.ReviewByteRange{}
	}
	if b.Step.Output != nil || b.Step.Diff != nil {
		return [2]*api.ReviewByteRange{b.Step.Output, b.Step.Diff}
	}
	return [2]*api.ReviewByteRange{b.Step.Body}
}

func (w ledgerOutputWindow) edge(older bool) (api.ReviewBlock, string, bool) {
	if len(w.blocks) == 0 {
		return api.ReviewBlock{}, "", false
	}
	block, cursor := w.blocks[len(w.blocks)-1], w.newer
	if older {
		block, cursor = w.blocks[0], w.older
	}
	if block.Role != api.ReviewWorkRow || block.Step == nil {
		partial := block.MoreInItem
		if older {
			partial = block.StartByte > 0
		}
		return block, cursor, partial
	}
	for _, extent := range ledgerOutputParts(block) {
		if extent == nil {
			continue
		}
		if older && block.StartByte > extent.StartByte ||
			!older && block.StartByte+len(block.VisibleText) < extent.EndByte {
			return block, cursor, true
		}
	}
	return block, cursor, false
}

func ledgerNeighbor(ctx context.Context, client *fleetclient.Client, scope transcriptScope, req api.ReviewPageRequest, w ledgerOutputWindow, older bool) (ledgerOutputWindow, error) {
	edge, cursor, partial := w.edge(older)
	if !partial || cursor == "" {
		return ledgerOutputWindow{}, errors.New("output outside the retained window")
	}
	req.Cursor = cursor
	page, err := transcriptRead(ctx, client, scope, req)
	if err != nil {
		return ledgerOutputWindow{}, err
	}
	out := ledgerOutputWindow{older: page.OlderCursor, newer: page.NewerCursor}
	joined := false
	for _, b := range page.Blocks {
		if b.ID == edge.ID && b.Source == edge.Source && b.WorkID == edge.WorkID && b.Role == edge.Role {
			if len(b.VisibleText) == 0 {
				continue
			}
			parts, expected := ledgerOutputParts(b), ledgerOutputParts(edge)
			for i, part := range parts {
				want := expected[i]
				if (part == nil) != (want == nil) || part != nil && *part != *want {
					return ledgerOutputWindow{}, errors.New("output source changed")
				}
			}
			joined = joined || older && b.StartByte+len(b.VisibleText) == edge.StartByte ||
				!older && b.StartByte == edge.StartByte+len(edge.VisibleText)
			out.blocks = append(out.blocks, b)
			continue
		}
		// A call and its independently placed result can share a typed row.
		sibling := b.Source
		sibling.Item, sibling.ItemKind, sibling.Cutoff = edge.Source.Item, edge.Source.ItemKind, edge.Source.Cutoff
		if b.Step != nil && edge.Step != nil && b.Step.ID == edge.Step.ID && b.WorkID == edge.WorkID &&
			sibling == edge.Source {
			out.blocks = append(out.blocks, b)
		}
	}
	if !joined {
		return ledgerOutputWindow{}, errors.New("output source changed")
	}
	out.blocks = capturedPage(api.ReviewPage{Blocks: out.blocks}).page.Blocks
	return out, nil
}

func (p *passageView) readLedgerOutput(older, copyAll bool) tea.Cmd {
	r := p.detail.ledger
	w := r.output
	if r.reading {
		return nil
	}
	_, _, before := w.edge(true)
	_, _, after := w.edge(false)
	if copyAll && !before && !after {
		return p.browser.status.copy(p.ctx, w.text(), "inspector section")
	}
	if !copyAll && (older && !before || !older && !after) {
		return nil
	}
	r.reading, r.problem = true, ""
	request := p.transcriptRequest(r.scope)
	return func() tea.Msg {
		result := ledgerOutputRead{view: p, detail: r, copy: copyAll}
		if !copyAll {
			result.window, result.err = ledgerNeighbor(p.ctx, p.client, r.scope, request, w, older)
			return result
		}
		var prefix, suffix [][]api.ReviewBlock
		for _, back := range []bool{true, false} {
			at := w
			var cycle transcriptCursorCycle
			for {
				_, cursor, partial := at.edge(back)
				if !partial {
					break
				}
				next, err := ledgerNeighbor(p.ctx, p.client, r.scope, request, at, back)
				if err != nil {
					result.err = err
					return result
				}
				_, nextCursor, remains := next.edge(back)
				if remains && cycle.repeated(cursor, nextCursor) {
					result.err = errors.New("output cursor repeated")
					return result
				}
				if back {
					prefix = append(prefix, next.blocks)
				} else {
					suffix = append(suffix, next.blocks)
				}
				at = next
			}
		}
		var blocks []api.ReviewBlock
		for i := len(prefix) - 1; i >= 0; i-- {
			blocks = append(blocks, prefix[i]...)
		}
		blocks = append(blocks, w.blocks...)
		for _, next := range suffix {
			blocks = append(blocks, next...)
		}
		result.text = (ledgerOutputWindow{blocks: capturedPage(api.ReviewPage{Blocks: blocks}).page.Blocks}).text()
		return result
	}
}

func ledgerTextPart(b api.ReviewBlock, part *api.ReviewByteRange) string {
	if part == nil {
		return ""
	}
	lo, hi := max(0, part.StartByte-b.StartByte), min(len(b.VisibleText), part.EndByte-b.StartByte)
	if lo >= hi {
		return ""
	}
	return b.VisibleText[lo:hi]
}

func (w ledgerOutputWindow) text() string {
	var body []string
	for _, b := range w.blocks {
		if b.Step == nil || b.Role != api.ReviewWorkRow {
			body = append(body, b.VisibleText)
			continue
		}
		for _, extent := range ledgerOutputParts(b) {
			if text := ledgerTextPart(b, extent); text != "" {
				body = append(body, text)
			}
		}
	}
	return strings.Join(body, "\n")
}
