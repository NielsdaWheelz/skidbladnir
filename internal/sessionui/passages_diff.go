package sessionui

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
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
	p.browser.status.begin()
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
	p.diff = &checkoutDiff{owner: p, ground: p.ground,
		ctx: p.ctx, client: p.client, ref: p.ref, request: req, width: p.width, height: p.height, workspace: p.latest.WorkspaceCWD,
		book: capturedPage(api.ReviewPage{TabLabel: p.latest.TabLabel}),
	}
	if kind == "workspace-diff" && p.stateDir != "" {
		id := sha256.Sum256([]byte(strings.Join([]string{p.ref.Machine, req.Conversation.Provider, req.Conversation.Account, req.Conversation.Thread, req.WorkspaceCWD}, "\x00")))
		p.diff.basePref = filepath.Join(p.stateDir, "checkout-comparison", hex.EncodeToString(id[:]))
		if saved, err := privatefile.ReadAll(p.diff.basePref); err == nil && api.ValidDiffBase(string(saved)) && string(saved) != "list" {
			p.diff.request.DiffBase = string(saved)
		}
	}
	return p.diff.fetch("")
}

func (p *passageView) recheckDiff() {
	if p.diff != nil && p.diff.fileEpoch != "" && (p.diff.fileEpoch != p.latest.Epoch || !p.workCurrent || p.diff.workspace != p.latest.WorkspaceCWD) {
		p.diff = nil
		p.fail("diff scope changed · reopen")
	}
	if p.diff == nil || p.diff.request.Epoch == "" {
		return
	}
	req, page := p.diff.request, p.latest
	kind := req.Kind
	if kind == "workspace-file" {
		kind = api.ReviewWorkspaceFileCapability
	}
	if !p.canReadDiff(kind) || page.Epoch != req.Epoch || *page.Conversation != *req.Conversation ||
		req.WorkspaceCWD != "" && (!p.workCurrent || page.WorkspaceCWD != req.WorkspaceCWD) {
		if p.diff.visualCancel != nil {
			p.diff.visualCancel()
		}
		p.fail("diff scope changed · reopen")
		if q := p.diff.quote; q != nil && q.text != "" {
			p.keptCodeNote = q.text
			p.appendResult(" · note kept for the next lines")
		}
		p.diff = nil
	}
}

func (m *checkoutDiff) selectedFile() (api.ReviewSource, bool) {
	if len(m.book.page.Blocks) == 0 {
		return api.ReviewSource{}, false
	}
	b := m.book.page.Blocks[m.book.top.block]
	if m.request.Kind == "edits" {
		if m.workspace == "" || len(b.EditFiles) == 0 || m.editPath >= len(b.EditFiles) {
			return api.ReviewSource{}, false
		}
		path := b.EditFiles[m.editPath]
		if filepath.IsAbs(path) {
			var err error
			path, err = filepath.Rel(m.workspace, path)
			if err != nil {
				return api.ReviewSource{}, false
			}
		}
		return api.ReviewSource{NewPath: path}, filepath.IsLocal(path) && path != "."
	}
	s := b.Source
	// A committed change can already be clean against HEAD. Open its current
	// working file under the verified workspace instead of the dirty-file route.
	if s.Scope == "branch" && s.NewPath != "" {
		rel, err := filepath.Rel(m.workspace, filepath.Join(s.Worktree, s.NewPath))
		if err != nil || !filepath.IsLocal(rel) {
			return api.ReviewSource{}, false
		}
		s.Worktree, s.NewPath = "", rel
	}
	return s, (m.fileEpoch != "" && m.request.File != nil && s.NewPath == m.request.File.Path || m.request.Kind == "workspace-diff" || m.request.Kind == "workspace-file") && s.NewPath != ""
}

func (m *checkoutDiff) inWorkspace(source api.ReviewSource) bool {
	if source.Worktree == "" {
		return filepath.IsLocal(source.NewPath)
	}
	rel, err := filepath.Rel(m.workspace, filepath.Join(source.Worktree, source.NewPath))
	return err == nil && filepath.IsLocal(rel)
}

func (p *passageView) openDiffSelection(key string) tea.Cmd {
	m := p.diff
	source, file := m.selectedFile()
	folder := key == "O"
	if !folder && (!file || !m.inWorkspace(source)) || p.latest.Target == nil || (p.latest.Epoch == "" || p.latest.Epoch != m.request.Epoch && p.latest.Epoch != m.fileEpoch) || m.workspace != p.latest.WorkspaceCWD {
		return nil
	}
	if key == "enter" {
		if m.request.Kind == "workspace-file" || !slices.Contains(p.latest.Capabilities, api.ReviewWorkspaceFileCapability) {
			return nil
		}
		return p.openWorkspaceFile(source.NewPath, source.Worktree, m)
	}
	if !p.diffHasWriter() || !slices.Contains(p.latest.Capabilities, api.ReviewWorkspaceEditorCapability) {
		return nil
	}
	if folder {
		source.NewPath, source.Worktree = ".", ""
	}
	return p.launchHostEditor(source)
}

func (p *passageView) openWorkspaceFile(path, tree string, parent *checkoutDiff) tea.Cmd {
	p.browser.status.begin()
	page := p.latest
	request := pageRequest(p.ref, "workspace-file", &api.ReviewFile{Path: path}, "")
	request.Epoch, request.Conversation = page.Epoch, page.Conversation
	request.WorkspaceCWD, request.Worktree = page.WorkspaceCWD, tree
	p.diff = &checkoutDiff{owner: p, ground: p.ground, ctx: p.ctx, ref: p.ref, client: p.client, request: request,
		book: capturedPage(api.ReviewPage{}), width: p.width, height: p.height, parent: parent,
		workspace: page.WorkspaceCWD}
	return p.diff.fetch("")
}

func editorArgument(r *passageWorkReceipt, key string) string {
	var value string
	_ = json.Unmarshal(r.Action.Arguments[key], &value)
	return value
}

func editorLabel(r *passageWorkReceipt) string {
	path := editorArgument(r, "path")
	if path == "." {
		path = editorArgument(r, "workspace")
	}
	return displaytext.SingleLine(path)
}

func (p *passageView) diffHasWriter() bool {
	m := p.diff
	return m != nil && p.latest.Target != nil && p.workScope(*p.latest.Target, p.latest.Epoch) &&
		m.workspace != "" && m.workspace == p.latest.WorkspaceCWD &&
		(m.request.Epoch == p.latest.Epoch || m.fileEpoch == p.latest.Epoch)
}

// Reopened readers use the journaled action. The named receipt lookup also
// works outside its original file or writer.
func (p *passageView) showsEditorReceipt(r *passageWorkReceipt) bool {
	if r == nil || r.Action.Operation != api.ReviewWorkspaceEditorOperation || !p.diffHasWriter() ||
		r.Target != *p.latest.Target || r.Epoch != p.latest.Epoch || editorArgument(r, "workspace") != p.diff.workspace {
		return false
	}
	path, tree := editorArgument(r, "path"), editorArgument(r, "worktree")
	if path == "." {
		return tree == ""
	}
	source, ok := p.diff.selectedFile()
	return ok && source.NewPath == path && source.Worktree == tree
}

func (p *passageView) editorStatus() string {
	if r := p.local.WorkReceipt; p.showsEditorReceipt(r) {
		if p.workBusy {
			return "checking host editor · " + editorLabel(r)
		}
		if p.editorResult != nil && p.editorResult.ID == r.ID && p.editorResultText != "" {
			return "r check result · " + p.editorResultText
		}
		return "r check host editor result · " + editorLabel(r)
	}
	if p.showsEditorReceipt(p.editorResult) {
		return p.editorResultText
	}
	return ""
}

func (p *passageView) launchHostEditor(source api.ReviewSource) tea.Cmd {
	if p.latest.Target == nil || p.latest.WorkspaceCWD == "" || !p.workCurrent ||
		!slices.Contains(p.latest.Capabilities, api.ReviewWorkspaceEditorCapability) {
		return nil
	}
	path, _ := json.Marshal(source.NewPath)
	workspace, _ := json.Marshal(p.latest.WorkspaceCWD)
	args := api.ReviewArguments{"workspace": workspace, "path": path}
	if source.Worktree != "" {
		args["worktree"], _ = json.Marshal(source.Worktree)
	}
	command := p.startWorkControl(*p.latest.Target, p.latest.Epoch, api.ReviewAction{Operation: api.ReviewWorkspaceEditorOperation, Arguments: args})
	if p.diff != nil && command == nil {
		p.fail(p.workNotice)
	} else if p.diff == nil {
		p.result(p.workNotice, p.workNoticeFailed)
	}
	return command
}
