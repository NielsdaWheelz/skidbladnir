package sessionui

import (
	"io/fs"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

type passageWorkspacePicker struct {
	pin          composerPin
	chooseSource bool
	loading      bool
	list         api.ReviewWorkspace
	row          int
}

type passageWorkspaceResponse struct {
	view    *passageView
	picker  *passageWorkspacePicker
	request api.ReviewWorkspaceRequest
	result  api.ReviewWorkspace
	err     error
}

func (p *passageView) canReferenceWorkspace() bool {
	return p.workCurrent && p.latest.Target != nil && p.latest.Epoch != "" && p.latest.WorkspaceCWD != "" &&
		slices.Contains(p.latest.Capabilities, api.ReviewWorkspaceCapability)
}

func (p *passageView) canAddContext() bool {
	return !p.localUnavailable && p.child == nil && (p.canReferenceWorkspace() || p.canReferenceThreads())
}

func (p *passageView) openContext() tea.Cmd {
	p.browser.status.begin()
	if !p.canAddContext() {
		p.fail("context unavailable for this draft")
		return nil
	}
	p.sendAfterEdit = nil
	p.workspacePicker = &passageWorkspacePicker{chooseSource: true, pin: p.pinComposer()}
	if !p.canReferenceWorkspace() {
		p.workspacePicker.row = 1
	}

	return nil
}

func (p *passageView) openWorkspacePicker() tea.Cmd {
	p.browser.status.begin()
	if !p.canReferenceWorkspace() || p.localUnavailable {
		p.fail("workspace references unavailable in this conversation")
		return nil
	}
	p.sendAfterEdit = nil
	p.workspacePicker = &passageWorkspacePicker{pin: p.pinComposer()}
	return p.workspaceRequest(".", "")
}

func (p *passageView) workspaceRequest(directory, selection string) tea.Cmd {
	picker := p.workspacePicker
	picker.loading = true

	in := api.ReviewWorkspaceRequest{
		Target: picker.pin.target, Epoch: picker.pin.epoch, Directory: directory, Path: selection,
	}
	return func() tea.Msg {
		out, err := p.client.ReviewWorkspace(p.ctx, in)
		return passageWorkspaceResponse{p, picker, in, out, err}
	}
}

func (p *passageView) workspaceKey(key tea.KeyPressMsg) tea.Cmd {
	picker := p.workspacePicker
	if picker.chooseSource {
		switch key.String() {
		case "esc", "ctrl+c":
			p.workspacePicker = nil
		case "up", "down", "tab", "shift+tab":
			if p.canReferenceWorkspace() && p.canReferenceThreads() {
				picker.row = 1 - picker.row
			}
		case "enter":
			p.workspacePicker = nil
			if !p.canAddContext() || !picker.pin.current(p) {
				p.fail("draft or conversation changed · reopen add context")
				return nil
			}
			if picker.row == 1 {
				return p.openThreadPicker()
			}
			return p.openWorkspacePicker()
		}
		return nil
	}
	switch key.String() {
	case "esc", "ctrl+c":
		p.workspacePicker = nil
	case "up":
		picker.row = max(picker.row-1, 0)
	case "down":
		picker.row = max(0, min(picker.row+1, len(picker.list.Entries)-1))
	case "ctrl+p":
		if !picker.loading && picker.list.Parent != "" {
			return p.workspaceRequest(picker.list.Parent, "")
		}
	case "ctrl+o":
		if picker.loading || !p.canInspectWorkspaceFile() {
			return nil
		}
		path := picker.fileToView()
		if !fs.ValidPath(path) || path == "." {
			p.fail("select a workspace file")
			return nil
		}
		return p.openWorkspaceFile(path, "", nil)
	case "enter", "tab":
		if picker.loading {
			return nil
		}
		var path string
		if len(picker.list.Entries) != 0 {
			entry := picker.list.Entries[picker.row]
			if entry.Kind == "directory" && key.String() == "enter" {
				return p.workspaceRequest(entry.Path, "")
			}
			path = entry.Path
		} else if key.String() == "enter" {
			return nil
		}
		p.askWorkspaceAdd(picker, path)
	}
	return nil
}

func (p *passageView) askWorkspaceAdd(picker *passageWorkspacePicker, path string) {
	input := newBarField(path)
	input.accept = func(text string) bool { return len(text) <= 4096 && validReaderQuery(text) }
	options := make([]barOption, 0, len(picker.list.Entries))
	for _, entry := range picker.list.Entries {
		options = append(options, barOption{key: entry.Path, label: entry.Path})
	}
	q := &question{verb: "add", slot: &slot{kind: textSlot, input: input, placeholder: "relative path"}}
	q.check = func(*model) barFacts {
		if p.workspacePicker != picker || !p.canReferenceWorkspace() || !picker.pin.current(p) {
			return barFacts{ended: statusFailure{"draft or workspace changed · reopen workspace references"}}
		}
		facts := barFacts{options: options, grant: picker.pin.epoch}
		text := input.text()
		if text == "" || !fs.ValidPath(strings.TrimSuffix(strings.TrimPrefix(text, "./"), "/")) && text != "./" {
			facts.why = "enter a workspace-relative path"
		}
		return facts
	}
	q.perform = func(m *model) tea.Cmd {
		m.status.begin()
		return p.workspaceRequest("", input.text())
	}
	p.askInBar(q)
}

func (picker *passageWorkspacePicker) fileToView() string {
	if len(picker.list.Entries) != 0 {
		if entry := picker.list.Entries[picker.row]; entry.Kind == "file" {
			return entry.Path
		}
	}
	return ""
}

func (p *passageView) canInspectWorkspaceFile() bool {
	picker, page := p.workspacePicker, p.latest
	return picker != nil && picker.pin.current(p) && page.Conversation != nil &&
		slices.Contains(page.Capabilities, api.ReviewWorkspaceFileCapability)
}

func (p *passageView) acceptWorkspace(event passageWorkspaceResponse) tea.Cmd {
	picker := p.workspacePicker
	if picker != event.picker {
		return nil
	}
	picker.loading = false
	if !p.canReferenceWorkspace() || !picker.pin.current(p) {
		p.workspacePicker = nil
		p.fail("draft or workspace changed · reopen workspace references")
		return nil
	}
	if event.err != nil {
		p.fail(reviewError(event.err))
		return nil
	}
	if event.request.Path == "" {
		if event.result.Directory != event.request.Directory || event.result.Insert != "" || event.result.Entries == nil {
			p.fail("workspace listing unavailable")
			return nil
		}
		picker.list, picker.row = event.result, 0
		return nil
	}
	text := event.result.Insert
	if text == "" || !validReaderQuery(text) || event.result.Directory != "" || event.result.Parent != "" || event.result.Entries != nil {
		p.fail("workspace reference unavailable")
		return nil
	}
	draft, caret := picker.pin.draft, picker.pin.caret
	left, right := textedit.SplitSegments(draft, caret)
	if len(left) != 0 {
		if last := left[len(left)-1].Text; last != nil {
			r, _ := utf8.DecodeLastRuneInString(*last)
			if !unicode.IsSpace(r) {
				text = " " + text
			}
		} else {
			text = " " + text
		}
	}
	if len(right) != 0 {
		if first := right[0].Text; first != nil {
			r, _ := utf8.DecodeRuneInString(*first)
			if !unicode.IsSpace(r) {
				text += " "
			}
		} else {
			text += " "
		}
	}
	p.workspacePicker = nil
	return p.changeEditor(caret, caret, []api.ReviewSegment{{Text: &text}})
}

func (p *passageView) workspacePage() (pageContent, string) {
	picker := p.workspacePicker
	if picker.chooseSource {
		page := pageContent{title: "add context"}
		for i, label := range []string{"file reference", "conversation reference"} {
			if i == 0 && !p.canReferenceWorkspace() || i == 1 && !p.canReferenceThreads() {
				label += " · unavailable"
			}
			page.rows = append(page.rows, line{{text: label}})
		}
		return page, "↑↓ choose · enter open · esc back"
	}
	page := pageContent{title: "workspace reference"}
	if picker.list.Directory != "" {
		page.title += " · " + displaytext.SingleLine(picker.list.Directory)
	}
	for _, row := range picker.list.Entries {
		name := row.Path
		if row.Kind == "directory" {
			name += "/"
		}
		page.rows = append(page.rows, line{{text: displaytext.SingleLine(name)}})
	}
	if picker.loading {
		page.empty = "reading workspace…"
		return page, "esc back"
	}
	hints := []string{"esc back", "↑↓ select", "tab add path"}
	switch {
	case len(picker.list.Entries) == 0:
		page.empty = "no workspace entries"
	case picker.list.Entries[picker.row].Kind == "directory":
		hints = append(hints, "enter open folder")
	default:
		hints = append(hints, "enter add file")
	}
	if path := picker.fileToView(); p.canInspectWorkspaceFile() && fs.ValidPath(path) && path != "." {
		hints = append(hints, "ctrl+o view file")
	}
	if picker.list.Parent != "" {
		hints = append(hints, "ctrl+p parent folder")
	}
	return page, strings.Join(hints, " · ")
}
