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
	chooseSource bool
	target       api.ReviewTarget
	epoch        string
	note         bool
	caret        int
	draft        []api.ReviewSegment
	editor       *[]api.ReviewSegment
	path         field
	loading      bool
	list         api.ReviewWorkspace
	row          int
}

type passageWorkspaceResponse struct {
	view   *passageView
	picker *passageWorkspacePicker
	result api.ReviewWorkspace
	err    error
}

func (p *passageView) canReferenceWorkspace() bool {
	return p.workCurrent && p.latest.Target != nil && p.latest.Epoch != "" &&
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
	draft, caret := p.editorText()
	p.sendAfterEdit = nil
	p.workspacePicker = &passageWorkspacePicker{chooseSource: true, target: *p.latest.Target, epoch: p.latest.Epoch,
		note: p.note, caret: *caret, draft: slices.Clone(*draft), editor: draft}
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
	draft, caret := p.editorText()
	p.sendAfterEdit = nil
	p.workspacePicker = &passageWorkspacePicker{
		target: *p.latest.Target, epoch: p.latest.Epoch, note: p.note, caret: *caret,
		draft: slices.Clone(*draft), editor: draft, path: readerQuery("", 4096),
	}
	return p.workspaceRequest(".", "")
}

func (p *passageView) workspaceRequest(directory, selection string) tea.Cmd {
	picker := p.workspacePicker
	picker.loading = true

	in := api.ReviewWorkspaceRequest{
		Target: picker.target, Epoch: picker.epoch, Directory: directory, Path: selection,
	}
	return func() tea.Msg {
		out, err := p.client.ReviewWorkspace(p.ctx, in)
		return passageWorkspaceResponse{p, picker, out, err}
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
			draft, caret := p.editorText()
			p.workspacePicker = nil
			if !p.canAddContext() || *p.latest.Target != picker.target || p.latest.Epoch != picker.epoch ||
				draft != picker.editor || *caret != picker.caret || !slices.EqualFunc(*draft, picker.draft, textedit.SameSegment) {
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
	if input := picker.path.key(tea.Key(key)); input.handled {
		return p.browser.fieldEffect(&picker.path, input)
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
		if picker.path.text() != "" {
			return p.workspaceRequest("", picker.path.text())
		}
		if len(picker.list.Entries) != 0 {
			entry := picker.list.Entries[picker.row]
			if entry.Kind == "directory" && key.String() != "tab" {
				return p.workspaceRequest(entry.Path, "")
			}
			return p.workspaceRequest("", entry.Path)
		}
	}
	return nil
}

func (picker *passageWorkspacePicker) fileToView() string {
	if picker.path.text() != "" {
		return picker.path.text()
	}
	if len(picker.list.Entries) != 0 {
		if entry := picker.list.Entries[picker.row]; entry.Kind == "file" {
			return entry.Path
		}
	}
	return ""
}

func (p *passageView) canInspectWorkspaceFile() bool {
	picker, page := p.workspacePicker, p.latest
	return picker != nil && p.workCurrent && page.Target != nil && *page.Target == picker.target &&
		page.Epoch == picker.epoch && page.Conversation != nil && page.WorkspaceCWD != "" &&
		slices.Contains(page.Capabilities, api.ReviewWorkspaceFileCapability)
}

func (p *passageView) acceptWorkspace(event passageWorkspaceResponse) tea.Cmd {
	picker := p.workspacePicker
	if picker != event.picker {
		return nil
	}
	picker.loading = false
	draft, caret := p.editorText()
	if !p.canReferenceWorkspace() || *p.latest.Target != picker.target || p.latest.Epoch != picker.epoch ||
		p.note != picker.note || p.child != nil || draft != picker.editor || *caret != picker.caret ||
		!slices.EqualFunc(*draft, picker.draft, textedit.SameSegment) {
		p.workspacePicker = nil
		p.fail("draft or workspace changed · reopen workspace references")
		return nil
	}
	if event.err != nil {
		p.fail(reviewError(event.err))
		return nil
	}
	if event.result.Directory != "" && event.result.Insert == "" {
		picker.list, picker.row = event.result, 0
		return nil
	}
	text := event.result.Insert
	if text == "" || strings.ContainsFunc(text, displaytext.IsControl) {
		p.fail("workspace reference unavailable")
		return nil
	}
	left, right := textedit.SplitSegments(*draft, *caret)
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
	return p.insertText(text)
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
	page := pageContent{title: "workspace reference", lead: readerPageField("relative path  ", &picker.path, p.textW, true)}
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
	hints := []string{"esc back", "↑↓ select"}
	switch {
	case picker.path.text() != "":
		hints = append(hints, "enter/tab insert path")
	case len(picker.list.Entries) == 0:
		page.empty = "no workspace entries"
	case picker.list.Entries[picker.row].Kind == "directory":
		hints = append(hints, "enter open folder", "tab insert folder")
	default:
		hints = append(hints, "enter/tab insert file")
	}
	if path := picker.fileToView(); p.canInspectWorkspaceFile() && fs.ValidPath(path) && path != "." {
		hints = append(hints, "ctrl+o view file")
	}
	if picker.list.Parent != "" {
		hints = append(hints, "ctrl+p parent folder")
	}
	return page, strings.Join(hints, " · ")
}
