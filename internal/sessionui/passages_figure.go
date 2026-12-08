package sessionui

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/workspacehtml"
	"github.com/charmbracelet/x/ansi"
)

type passageFigure struct {
	cancel     context.CancelFunc
	ctx        context.Context
	descriptor api.ReviewFigure
	source     bool
	text       string
	problem    string
	opened     bool
	superseded bool
}

// The mouse press belongs to the label in the last drawn frame.
type passageFigureButton struct {
	detail       *passageDetail
	item         api.ReviewItemDetail
	figure       api.ReviewFigure
	ref          fleetclient.Reference
	conversation api.ReviewConversation
	epoch        string
	x, width     int
}

func (p *passageView) figureLabel(prefix string, item api.ReviewItemDetail, figure api.ReviewFigure) string {
	title := figureTitle(figure)
	offset := ansi.StringWidth(prefix)
	p.figureButton = passageFigureButton{
		detail: p.detail, item: item, figure: figure, ref: p.ref, conversation: *p.latest.Conversation, epoch: p.latest.Epoch,
		x: offset, width: ansi.StringWidth(title),
	}
	return prefix + title
}

func (b passageFigureButton) key() string {
	return fmt.Sprintf("%s\x00%s\x00%s\x00%d", b.item.SourceThreadID, b.item.SourceItemID, b.item.Revision, b.figure.Ordinal)
}

func (p *passageView) pressFigure(button passageFigureButton) tea.Cmd {
	if button != p.figureButton ||
		p.ref != button.ref || p.detail != button.detail || p.latest.Conversation == nil ||
		*p.latest.Conversation != button.conversation || p.latest.Epoch != button.epoch {
		return nil
	}
	if p.detail == nil {
		block := p.selectedDetailBlock()
		if block != nil && *block.Detail == button.item && len(block.Figures) == 1 && block.Figures[0] == button.figure {
			cmd := p.openDetail()
			if cmd != nil && visualDesktopAvailable() {
				p.detail.openPublication = &button
			}
			return cmd
		}
	} else if d := p.detail; d.figure == nil && p.planCurrent() && d.block != nil && d.block.Detail != nil &&
		*d.block.Detail == button.item && d.figureIndex < len(d.block.Figures) && d.block.Figures[d.figureIndex] == button.figure {
		_, cmd := p.figureKey("enter")
		return cmd
	}
	return nil
}

type passageFigureRead struct {
	view       *passageView
	figure     *passageFigure
	data       []byte
	mime       string
	err        error
	closed     bool
	superseded bool
}

func figureCountLabel(figures []api.ReviewFigure) string {
	unit := figures[0].Kind
	for _, f := range figures[1:] {
		if f.Kind != unit {
			unit = "figure"
			break
		}
	}
	if len(figures) > 1 {
		unit += "s"
	}
	return unit
}

func figureTitle(f api.ReviewFigure) string {
	if f.Kind == "html" {
		if label := displaytext.SingleLine(f.Label); label != "" {
			return label
		}
		return "HTML preview"
	}
	name := fmt.Sprintf("%s %d", f.Kind, f.Ordinal+1)
	if label := displaytext.SingleLine(f.Label); label != "" && !strings.EqualFold(name, label) {
		name += " · " + label
	}
	return name
}

func (p *passageView) paintFigureChoice(stage func(int, string)) {
	d := p.detail
	figure := d.block.Figures[d.figureIndex]
	parts := []string{figureTitle(figure)}
	if len(d.block.Figures) > 1 {
		parts = append(parts, "←→ choose")
	}
	if figure.Kind == "diagram" {
		parts = append(parts, "s source")
	}
	if visualDesktopAvailable() {
		if figure.Kind == "html" {
			parts[0] = p.figureLabel("", *d.block.Detail, figure)
			parts = append(parts, "enter open")
		} else {
			parts = append(parts, "v view "+figure.Kind)
		}
	}
	parts = append(parts, "esc back")
	p.paintModalFooter(stage, strings.Join(parts, " · "))
}

func (p *passageView) figureKey(key string) (bool, tea.Cmd) {
	d := p.detail
	if f := d.figure; f != nil {
		switch key {
		case "esc", "ctrl+]":
			f.cancel()
			d.figure, d.top = nil, 0
			return key == "esc", nil
		case "up", "down", "pgup", "pgdown":
			return false, nil
		default:
			return true, nil
		}
	}
	if d.block == nil || len(d.block.Figures) == 0 || !p.planCurrent() {
		return false, nil
	}
	switch key {
	case "left":
		d.figureIndex = max(0, d.figureIndex-1)
	case "right":
		d.figureIndex = min(len(d.block.Figures)-1, d.figureIndex+1)
	case "s", "v", "enter":
		f := d.block.Figures[d.figureIndex]
		if key == "enter" && f.Kind != "html" {
			return false, nil
		}
		if key == "s" && f.Kind != "diagram" || key != "s" && !visualDesktopAvailable() {
			return true, nil
		}
		ctx, cancel := context.WithCancel(p.ctx)
		view := &passageFigure{descriptor: f, source: key == "s", ctx: ctx, cancel: cancel}
		d.figure, d.top = view, 0
		ref, item := p.ref, *d.block.Detail
		return true, func() tea.Msg {
			bytes, mime, superseded, err := p.client.ReviewFigure(ctx, ref, d.conversation, d.epoch, item, f, view.source)
			return passageFigureRead{view: p, figure: view, data: bytes, mime: mime, superseded: superseded, err: err}
		}
	default:
		return false, nil
	}
	return true, nil
}

func (p *passageView) acceptFigure(r passageFigureRead) tea.Cmd {
	f := r.figure
	if p.detail == nil || p.detail.figure != f || !p.planCurrent() {
		f.cancel()
		return nil
	}
	if r.err != nil {
		f.problem = reviewError(r.err)
		f.cancel()
		return nil
	}
	if r.closed {
		f.cancel()
		p.detail.figure = nil
		return nil
	}
	f.superseded = r.superseded
	if f.source {
		f.text, f.opened = string(r.data), true
		return nil
	}
	f.opened = true
	return func() tea.Msg {
		dir, err := os.MkdirTemp("", "skid-figure-*")
		if err == nil {
			defer os.RemoveAll(dir)
			mode := "image"
			extension := strings.TrimPrefix(r.mime, "image/")
			if f.descriptor.Kind == "html" {
				mode, extension = "html-output", "html"
			} else if r.mime == "image/svg+xml" {
				mode, extension = "rendered", "html"
				// The SVG is an image; the desktop viewer never navigates inside it.
				r.data = []byte(`<!doctype html><meta name="viewport" content="width=device-width,initial-scale=1"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src data:"><img alt="Diagram" src="data:image/svg+xml;base64,` + base64.StdEncoding.EncodeToString(r.data) + `">`)
			}
			path := filepath.Join(dir, "figure."+extension)
			err = os.WriteFile(path, r.data, 0600)
			if err == nil && f.ctx.Err() == nil {
				var documentURL string
				if mode == "html-output" {
					var closePreview func()
					documentURL, closePreview, err = workspacehtml.Open(f.ctx, filepath.Base(path), path, nil)
					if err == nil {
						defer closePreview()
					}
				}
				if err == nil {
					err = openLocalVisual(f.ctx, mode, figureTitle(f.descriptor), path, documentURL)
				}
			}
		}
		return passageFigureRead{view: p, figure: f, closed: true, err: err}
	}
}

func (p *passageView) paintFigure(stage func(int, string)) {
	f := p.detail.figure
	title := figureTitle(f.descriptor)
	if f.source {
		title += " · source"
	}
	if f.superseded {
		title += " · earlier revision"
	}
	stage(2, title)
	if p.detailProblem() != "" {
		p.paintModalFooter(stage, "esc back")
		return
	}
	switch {
	case !f.opened:
		stage(4, "loading…")
	case f.source:
		p.paintDetailText(f.text, stage)
	default:
		stage(4, "open in local preview")
	}
	p.paintModalFooter(stage, "↑↓/pgup/pgdn read · esc back")
}
