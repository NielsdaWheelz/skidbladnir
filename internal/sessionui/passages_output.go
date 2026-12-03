package sessionui

import (
	"errors"
	"fmt"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// Keep the displayed offer fixed until the user chooses it, even if a page refresh arrives.
type passageOutputActions struct {
	block    api.ReviewBlock
	target   api.ReviewTarget
	epoch    string
	row, top int
}

func (p *passageView) selectedOutputBlock() *api.ReviewBlock {
	b := p.selectedLiveBlock()
	if b == nil || p.window.WorkID != "" || p.latest.Target == nil || p.child != nil || p.note ||
		len(b.Templates)+len(b.ShellCommands) == 0 {
		return nil
	}
	return b
}

func (a *passageOutputActions) count() int {
	return len(a.block.Templates) + len(a.block.ShellCommands)
}

func (p *passageView) paintOutputActions(stage func(int, string)) {
	a := p.outputActions
	stage(2, fmt.Sprintf("output actions · %d of %d", a.row+1, a.count()))
	var title, text, action string
	if a.row < len(a.block.Templates) {
		t := a.block.Templates[a.row]
		title, text, action = t.Label, t.Text, "ctrl+y use template"
	} else {
		b := a.block.ShellCommands[a.row-len(a.block.Templates)]
		title, text, action = b.Checkout, b.Command, "enter run in terminal"
	}
	lines := wrappedParagraphs([]string{title, "", text}, p.textW)
	room := max(1, p.height-7)
	a.top = min(a.top, max(0, len(lines)-room))
	for i, line := range lines[a.top:min(len(lines), a.top+room)] {
		stage(4+i, line)
	}
	hint := action + " · esc back"
	if a.count() > 1 {
		hint += " · ↑↓ choose"
	}
	if len(lines) > room {
		hint += " · pgup/pgdn read"
	}
	stage(p.height-2, hint)
}

func (p *passageView) outputActionKey(key string) tea.Cmd {
	a := p.outputActions
	switch key {
	case "esc":
		p.outputActions = nil
	case "up", "down":
		step := 1
		if key == "up" {
			step = -1
		}
		a.row, a.top = max(0, min(a.count()-1, a.row+step)), 0
	case "pgup":
		a.top = max(0, a.top-max(1, p.height-7))
	case "pgdown":
		a.top += max(1, p.height-7)
	case "ctrl+y", "enter":
		// Inserting focuses the composer. Repeating its key must never submit the draft.
		template := a.row < len(a.block.Templates)
		if template != (key == "ctrl+y") {
			return nil
		}
		p.outputActions = nil
		current := p.selectedOutputBlock()
		if current != nil && current.ID == a.block.ID && *p.latest.Target == a.target && p.latest.Epoch == a.epoch {
			if template {
				t := a.block.Templates[a.row]
				if slices.Contains(current.Templates, t) {
					return p.useOutputTemplate(t)
				}
			} else {
				b := a.block.ShellCommands[a.row-len(a.block.Templates)]
				if slices.Contains(current.ShellCommands, b) {
					return p.runOutputShell(api.ReviewShellRun{Target: a.target, Epoch: a.epoch, Block: b})
				}
			}
		}
		p.notice = "this output changed · select it again"
	}
	return nil
}

func (p *passageView) runOutputShell(request api.ReviewShellRun) tea.Cmd {
	d := p.newTerminalDrawer()
	d.mode = "running-command"
	return func() tea.Msg {
		event := passageTerminalEvent{view: p, drawer: d}
		target, err := p.client.RunShellBlock(d.ctx, request)
		if err != nil {
			var failure *fleetclient.Failure
			if errors.As(err, &failure) && failure.Dispatch == "not_sent" {
				event.err = err
			} else {
				event.err = fmt.Errorf("command outcome unknown · inspect the host terminals before running again (%w)", err)
			}
			return event
		}
		event.created = &shellChoice{request.Block.Checkout, target}
		return event
	}
}
