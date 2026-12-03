package sessionui

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
	"github.com/charmbracelet/x/ansi"
)

type workspaceMarkdownEdit struct {
	target                api.ReviewTarget
	revision, key, source string
	tasks                 []markdownTask
	row                   int
}

type workspaceMarkdownResult struct {
	view     *passageView
	file     *checkoutDiff
	edit     *workspaceMarkdownEdit
	contents string
	edited   bool
	err      error
}

func (m *checkoutDiff) markdownPath() string {
	if m.request.Kind != "workspace-file" || m.request.File == nil || m.workspace == "" || !filepath.IsLocal(m.request.File.Path) {
		return ""
	}
	path := m.request.File.Path
	if m.request.Worktree != "" {
		var err error
		path, err = filepath.Rel(m.workspace, filepath.Join(m.request.Worktree, path))
		if err != nil || !filepath.IsLocal(path) {
			return ""
		}
	}
	return path
}

func (p *passageView) canWriteMarkdown() bool {
	m := p.diff
	if m == nil || m.markdownPath() == "" || !p.workCurrent || p.localUnavailable || p.latest.Target == nil || p.latest.WorkspaceCWD != m.workspace || p.latest.Epoch != m.request.Epoch {
		return false
	}
	return slices.ContainsFunc(p.latest.AvailableActions, func(a api.ReviewAvailableAction) bool {
		return a.Operation == api.WorkspaceMarkdownSave && a.Target == "" && a.Reason == ""
	})
}

func (p *passageView) selectedMarkdownReceipt() *passageWorkReceipt {
	r, m := p.local.WorkReceipt, p.diff
	if r == nil || m == nil || r.Action.Operation != api.WorkspaceMarkdownSave || p.latest.Target == nil || r.Target != *p.latest.Target || r.Epoch != m.request.Epoch {
		return nil
	}
	var path, workspace string
	if json.Unmarshal(r.Action.Arguments["workspace"], &workspace) == nil && workspace == m.workspace && json.Unmarshal(r.Action.Arguments["path"], &path) == nil && path == m.markdownPath() {
		return r
	}
	return nil
}

func (m *checkoutDiff) paintMarkdown(lines []string) {
	pin := m.book.page.FilePreview
	if m.request.Kind != "workspace-file" || pin == nil || pin.Kind != "markdown" {
		return
	}
	if edit := m.markdown; edit != nil && len(edit.tasks) != 0 {
		clear(lines)
		lines[0] = " checklist · " + displaytext.SingleLine(m.request.File.Path)
		height := len(lines) - 3
		from := max(0, edit.row-height+1)
		for i := from; i < min(len(edit.tasks), from+height); i++ {
			t := edit.tasks[i]
			box := "[ ]"
			if t.Checked {
				box = "[x]"
			}
			label := fmt.Sprintf(" %s  line %d  %s", box, t.Line, displaytext.SingleLine(t.Label))
			if i == edit.row {
				label = ansi.Style{}.Reverse(true).Styled(label)
			}
			lines[2+i-from] = label
		}
		lines[len(lines)-1] = " ↑/↓ select · space toggle task · esc back"
		return
	}
	status := m.markdownStatus
	switch {
	case m.markdownPending:
		status = "save pending · r check receipt"
	case pin.Length > workdir.TextPreviewLimit:
		status = "read only · larger than 1 MiB"
	case !m.markdownWriter:
		status = "read only"
	}
	if status != "" {
		lines[1] = " current working copy · " + displaytext.SingleLine(status)
	}
	if m.unsavedMarkdown != nil && m.notice == "" {
		lines[len(lines)-1] = " c copy unsaved edit · esc back"
	} else if m.markdownWriter && !m.markdownPending && pin.Length <= workdir.TextPreviewLimit && m.notice == "" && m.copied == "" {
		hints := " e edit markdown · t checklist"
		existing := strings.TrimSpace(lines[len(lines)-1])
		if existing != "" {
			hints += " · " + existing
		}
		lines[len(lines)-1] = hints
	}
}

func (p *passageView) markdownClick(msg tea.MouseClickMsg) tea.Cmd {
	m, edit := p.diff, p.diff.markdown
	if msg.Button != tea.MouseLeft || edit == nil || len(edit.tasks) == 0 || msg.Y < 2 || msg.Y >= m.height-1 {
		return nil
	}
	row := max(0, edit.row-(m.height-3)+1) + msg.Y - 2
	if row >= len(edit.tasks) {
		return nil
	}
	edit.row = row
	if msg.X >= 1 && msg.X <= 3 {
		_, cmd := p.markdownKey("space")
		return cmd
	}
	return nil
}

func (p *passageView) markdownKey(key string) (bool, tea.Cmd) {
	m := p.diff
	if edit := m.markdown; edit != nil {
		switch key {
		case "esc", "q", "ctrl+c":
			m.markdown, m.notice = nil, ""
		case "up":
			edit.row = max(0, edit.row-1)
		case "down":
			edit.row = max(0, min(len(edit.tasks)-1, edit.row+1))
		case "space", "enter":
			if len(edit.tasks) > 0 {
				t := edit.tasks[edit.row]
				mark := "x"
				if t.Checked {
					mark = " "
				}
				return true, p.saveMarkdown(edit, edit.source[:t.Offset]+mark+edit.source[t.Offset+1:])
			}
		}
		return true, nil
	}
	if key == "r" {
		if r := p.selectedMarkdownReceipt(); r != nil {
			return true, p.workRequest(r, false)
		}
	}
	if key == "c" && m.unsavedMarkdown != nil {
		cmd := viewerCopy(p.ctx, *m.unsavedMarkdown)
		if cmd == nil {
			m.notice = "clipboard unavailable"
		} else {
			m.notice = "copied unsaved edit"
		}
		return true, cmd
	}
	pin := m.book.page.FilePreview
	if (key != "e" && key != "t") || pin == nil || pin.Kind != "markdown" || pin.Length < 0 || pin.Length > workdir.TextPreviewLimit || !p.canWriteMarkdown() {
		return false, nil
	}
	if p.local.WorkReceipt != nil || p.workBusy {
		m.notice = "a control is pending · r checks its receipt"
		return true, nil
	}
	edit := &workspaceMarkdownEdit{target: *p.latest.Target, revision: pin.Revision, key: key}
	m.markdown, m.notice = edit, "reading markdown…"
	request, snapshot := m.request, *pin
	return true, func() tea.Msg {
		var out bytes.Buffer
		err := m.client.WorkspacePreview(m.ctx, m.ref, request, snapshot, true, &out)
		return workspaceMarkdownResult{view: p, file: m, edit: edit, contents: out.String(), err: err}
	}
}

func (p *passageView) finishMarkdown(r workspaceMarkdownResult) tea.Cmd {
	m := p.diff
	if m != r.file || m.markdown != r.edit {
		return nil
	}
	edit := r.edit
	m.notice = ""
	if r.err != nil || !utf8.ValidString(r.contents) || strings.ContainsRune(r.contents, 0) {
		m.markdown = nil
		m.notice = "markdown requires complete UTF-8 text without nulls"
		if r.err != nil {
			m.notice = reviewError(r.err)
		}
		return nil
	}
	if !p.visible() || !p.canWriteMarkdown() || *p.latest.Target != edit.target || m.book.page.FilePreview == nil || edit.revision != m.book.page.FilePreview.Revision {
		m.markdown, m.notice = nil, "workspace changed · reopen the file"
		if r.edited {
			m.unsavedMarkdown = &r.contents
		}
		return nil
	}
	if r.edited {
		if r.contents == edit.source {
			m.markdown = nil
			return nil
		}
		return p.saveMarkdown(edit, r.contents)
	}
	edit.source = r.contents
	if edit.key == "t" {
		edit.tasks = markdownTasks(edit.source)
		if len(edit.tasks) == 0 {
			m.markdown, m.notice = nil, "no checklist tasks in this file"
		}
		return nil
	}
	dir, err := os.MkdirTemp("", "skid-markdown-*")
	if err != nil {
		m.markdown, m.notice = nil, reviewError(err)
		return nil
	}
	path := filepath.Join(dir, filepath.Base(m.request.File.Path))
	if err := os.WriteFile(path, []byte(edit.source), 0600); err != nil {
		_ = os.RemoveAll(dir)
		m.markdown, m.notice = nil, reviewError(err)
		return nil
	}
	editor := cmp.Or(os.Getenv("VISUAL"), os.Getenv("EDITOR"), "vi")
	cmd := exec.CommandContext(p.ctx, "sh", "-c", "exec "+editor+" \"$1\"", "skid-markdown", path)
	return tea.Exec(&markdownTerminalEditor{Cmd: cmd}, func(err error) tea.Msg {
		defer os.RemoveAll(dir)
		var raw []byte
		if err == nil {
			var file *os.File
			file, err = os.Open(path)
			if err == nil {
				defer file.Close()
				raw, err = io.ReadAll(io.LimitReader(file, api.WorkspaceMarkdownWireLimit+1))
				if len(raw) > api.WorkspaceMarkdownWireLimit {
					err = fmt.Errorf("edited markdown exceeds the %d byte request limit", api.WorkspaceMarkdownWireLimit)
				}
			}
		}
		return workspaceMarkdownResult{view: p, file: m, edit: edit, edited: true, contents: string(raw), err: err}
	})
}

func (p *passageView) saveMarkdown(edit *workspaceMarkdownEdit, contents string) tea.Cmd {
	m := p.diff
	m.markdown = nil
	if !p.canWriteMarkdown() || edit.target != *p.latest.Target || m.book.page.FilePreview == nil || m.book.page.FilePreview.Revision != edit.revision {
		m.unsavedMarkdown, m.notice = &contents, "workspace changed · reopen the file"
		return nil
	}
	arguments := api.ReviewArguments{}
	for key, value := range map[string]string{"path": m.markdownPath(), "workspace": m.workspace, "revision": edit.revision, "contents": contents} {
		arguments[key], _ = json.Marshal(value)
	}
	cmd := p.startWorkControl(edit.target, m.request.Epoch, api.ReviewAction{Operation: api.WorkspaceMarkdownSave, Arguments: arguments})
	if cmd == nil {
		m.unsavedMarkdown, m.notice = &contents, p.workNotice
	}
	return cmd
}

func (p *passageView) finishMarkdownSave(pending *passageWorkReceipt, result passageWorkResult) tea.Cmd {
	m := p.diff
	if p.local.WorkReceipt != nil {
		m.notice = p.workNotice
		return nil
	}
	switch result.receipt.State {
	case "applied":
		m.markdownStatus, m.unsavedMarkdown = "saved", nil
	default:
		var contents string
		if json.Unmarshal(pending.Action.Arguments["contents"], &contents) == nil {
			m.unsavedMarkdown = &contents
		}
		m.markdownStatus = "save " + result.receipt.State + " · " + displaytext.SingleLine(result.receipt.Reason)
	}
	m.book = capturedPage(api.ReviewPage{})
	return m.fetch("")
}

// The direct managed reader wraps its physical input to cancel outstanding reads.
// Hand the editor the actual tty and reacquire the reader before Bubble Tea resumes.
type markdownTerminalEditor struct {
	*exec.Cmd
	reader *readerTerminal
}

func (e *markdownTerminalEditor) SetStdin(input io.Reader) {
	if t, ok := input.(*readerTerminal); ok {
		e.reader, e.Stdin = t, t.input
	} else {
		e.Stdin = input
	}
}

func (e *markdownTerminalEditor) SetStdout(out io.Writer) { e.Stdout = out }
func (e *markdownTerminalEditor) SetStderr(out io.Writer) { e.Stderr = out }

func (e *markdownTerminalEditor) Run() error {
	if e.reader == nil {
		return e.Cmd.Run()
	}
	err := e.reader.Close()
	if err == nil {
		err = e.Cmd.Run()
	}
	return errors.Join(err, e.reader.acquireInput())
}
