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
		len(b.Templates)+len(b.ShellCommands)+len(b.LinkedFiles) == 0 {
		return nil
	}
	return b
}

func (a *passageOutputActions) count() int {
	return len(a.block.Templates) + len(a.block.ShellCommands) + len(a.block.LinkedFiles)
}

func (p *passageView) paintOutputActions(stage func(int, string)) {
	a := p.outputActions
	heading := fmt.Sprintf("output actions · %d of %d", a.row+1, a.count())
	if a.count() > 1 && len(a.block.LinkedFiles) > 0 {
		heading += " · ↑↓"
	}
	stage(2, heading)
	var title, text, action string
	if a.row < len(a.block.Templates) {
		t := a.block.Templates[a.row]
		title, text, action = t.Label, t.Text, "ctrl+y use template"
	} else if a.row >= len(a.block.Templates)+len(a.block.ShellCommands) {
		link := a.block.LinkedFiles[a.row-len(a.block.Templates)-len(a.block.ShellCommands)]
		title, text, action = "linked file", link.Label, "enter inspect file"
	} else {
		b := a.block.ShellCommands[a.row-len(a.block.Templates)]
		title, text, action = b.Checkout, b.Command, "enter run in terminal"
	}
	paragraphs := []string{title, "", text}
	if a.block.LinkedFileNotice != "" {
		paragraphs = append(paragraphs, "", a.block.LinkedFileNotice)
	}
	lines := wrappedParagraphs(paragraphs, p.textW)
	room := max(1, p.height-7)
	a.top = min(a.top, max(0, len(lines)-room))
	for i, line := range lines[a.top:min(len(lines), a.top+room)] {
		stage(4+i, line)
	}
	hint := action + " · esc back"
	if a.count() > 1 && len(a.block.LinkedFiles) == 0 {
		hint += " · ↑↓ choose"
	}
	if len(lines) > room {
		hint += " · pgup/pgdn read"
	}
	p.paintModalFooter(stage, hint)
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
			if i := a.row - len(a.block.Templates) - len(a.block.ShellCommands); i >= 0 {
				link := a.block.LinkedFiles[i]
				if current.Detail != nil && a.block.Detail != nil && *current.Detail == *a.block.Detail && slices.Contains(current.LinkedFiles, link) {
					req := pageRequest(p.ref, "conversation", nil, "")
					req.Conversation, req.Epoch, req.Detail = p.window.Conversation, p.window.Epoch, current.Detail
					var cmd tea.Cmd
					p.linkedFile, cmd = newLinkedFile(p.ctx, p.client, fleetclient.LinkedFileSource{Machine: p.ref.Machine, Live: &req, Link: link})
					return cmd
				}
			} else if template {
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
		p.fail("this output changed · select it again")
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

func (p *passageView) linkCurrent(v *linkedFileView) bool {
	q := v.source.Live
	b := p.selectedLiveBlock()
	return q != nil && q.Detail != nil && b != nil && b.Detail != nil && *q.Detail == *b.Detail &&
		p.ref.Machine == v.source.Machine && p.latest.Epoch == q.Epoch && *p.latest.Conversation == *q.Conversation && slices.Contains(b.LinkedFiles, v.source.Link)
}
