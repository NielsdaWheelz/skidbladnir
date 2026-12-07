package sessionui

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
)

type passageHit struct {
	x, y, width int
	target      pointerTarget
	history     *passageHistory
}

func (h passageHit) contains(x, y int) bool { return y == h.y && x >= h.x && x < h.x+h.width }

type passageFamilyShelf struct {
	hits         []passageHit
	paneItems    []navItem
	paneWork     bool
	paneHeading  int
	press        passageHit
	painted      passageHit
	pressChanged bool
	selected     pointerTarget // zero when the shelf cursor is on a citation
	tree         *model        // independent rail selection and disclosures while overflow is open
	treeSource   *treeNode
}

func (p *passageView) shelfWidth() int {
	if p.shelfX < 0 {
		return 0
	}
	if p.width >= compositor.SplitColumns && p.width < compositor.WideColumns {
		return compositor.RailColumns - 2
	}
	return min(compositor.SideColumns-2, p.width-p.shelfX)
}

func (p *passageView) onShelf(x int) bool {
	return p.shelfX >= 0 && x >= p.shelfX && x < p.shelfX+p.shelfWidth()
}

func hitFamily(hits []passageHit, x, y int) passageHit {
	for _, hit := range hits {
		if hit.contains(x, y) {
			return hit
		}
	}
	return passageHit{}
}

// The native sidebar includes one left gutter. The managed shelf already owns its gutter.
func (p *passageView) drawFamily(x, y, width int, row line, place func(int, int, int, string), shelf bool) {
	row = slices.Clone(row)
	row[0].text = strings.TrimPrefix(row[0].text, " ")
	limit := width
	if !shelf {
		limit = min(limit, ansi.StringWidth(strings.TrimRight(ansi.Strip(p.ground.renderLine(row)), " ")))
	}
	navigating := p.browser != nil && p.browser.nav != nil && !p.browser.paneModal()
	left := 0
	for i, part := range row {
		if control := part.pointer; control != nil && left < limit {
			target := control.target
			if target.kind == pointerVisitReview || target.kind == pointerCopyReview {
				target.source = p.ref
				if target.kind == pointerVisitReview && p.canPickPull() {
					managed := target
					managed.kind, managed.workspace, managed.epoch = pointerPassagePull, p.cwd, p.latest.Epoch
					if p.currentCheckout(managed) {
						target = managed
					}
				}
			}
			p.familyShelf.hits = append(p.familyShelf.hits, passageHit{x + left, y, min(control.cells, limit-left), target, nil})
			if verb := paneVerb(target); shelf && verb != "" && y < p.height-2 && control.cells <= limit-left {
				p.familyShelf.paneItems = append(p.familyShelf.paneItems,
					navItem{target: navShelf{reader: p, target: target}, verb: verb, preferred: p.familyShelf.selected == target})
			}
			if shelf && !navigating && p.focus == passageShelf && p.familyShelf.selected == target {
				if p.ground.noColor {
					place(x-1, y, 1, "▌")
				}
				for j := i; j < len(row); j++ {
					row[j].inverse = true
				}
			}
		}
		left += ansi.StringWidth(part.text)
	}
	place(x, y, limit, p.ground.renderLine(row))
}

// Git paths are relative to the checkout root. Current-file and editor actions
// belong to the live session directory, which may be a subdirectory.
func (p *passageView) currentCheckout(t pointerTarget) bool {
	report := p.checkout
	if report == nil || p.latest.Target == nil || !api.ValidUUID(t.epoch) || !p.workScope(*p.latest.Target, t.epoch) ||
		t.source != p.ref || t.folder != report.Folder || t.branch != sideBranch(report.Repository) ||
		t.workspace != p.cwd || t.workspace != p.latest.WorkspaceCWD || !filepath.IsAbs(t.folder) || !filepath.IsAbs(t.workspace) {
		return false
	}
	relative, err := filepath.Rel(t.folder, t.workspace)
	return err == nil && filepath.IsLocal(relative)
}

// Reserve space for the current citation and any conflict before allocating family detail.
func (p *passageView) drawCheckoutShelf(width, bottom int, place func(int, int, int, string)) int {
	title, folder, worktree := defaultLabel(sideFolder(p.cwd, "", "", false), "—"), "", ""
	var repo *checkout.Repository
	target := pointerTarget{source: p.ref, workspace: p.cwd, epoch: p.latest.Epoch}
	bound := false
	var parent, compact, sharedCompact, review line
	var children, shared []line
	if p.browser != nil {
		parent, children, compact = p.browser.familyLines(p.ref)
	}
	if report := p.checkout; report != nil {
		repo = report.Repository
		target.folder, target.branch = report.Folder, sideBranch(repo)
		bound = p.currentCheckout(target)
		directory := report.Folder
		if bound {
			directory = target.workspace
		}
		folder = sideFolder(directory, report.Home, "", false)
		if repo != nil {
			switch {
			case report.Running != nil && report.Running.Step == "pr":
				review = sideWords("creating pull request…", quietRole)
			case report.PullRequest != nil:
				review = pullRequestLink(&sideReport{Report: *report, ref: p.ref}, p.gitCopyReview)
			case report.PullRequestOutcomeUnknown:
				review = sideWords("pr outcome unknown", quietRole)
			case bound && p.canPickPull():
				target.kind = pointerPassagePull
				review = pullRequestLine("→", "pull requests", "", target)
			}
			title = defaultLabel(repo.Branch, repo.Head)
			if repo.WorktreeOf != "" {
				worktree = "worktree of " + displaytext.SingleLine(repo.WorktreeOf)
			}
			if p.browser != nil {
				sharedCompact, shared = p.browser.sharedLines(repo.SharedWith, p.ref)
			}
		} else {
			title, folder = folder, ""
		}
	}
	if len(shared) == 0 && sharedCompact != nil {
		shared = []line{sharedCompact}
	}
	if len(children) == 0 && compact != nil {
		children = []line{compact}
	}
	// A selection needs its heading, a blank line, and one visible citation.
	room := bottom - 1
	if len(p.shelf) > 0 {
		room = bottom - 3
	}
	base := 1
	if folder != "" {
		base++
	}
	var files []checkout.SizedFile
	var gitRows []line
	if repo != nil && (repo.Changed > 0 || bound && p.canReadDiff("workspace-diff")) {
		files = checkoutFiles(repo)
		files = files[:min(len(files), 3, max(0, room-base-1))]
		gitRows = uncommittedRows(repo, files, width, false, "all changes")
		if bound {
			target.kind = pointerCheckoutDiff
			if p.canReadDiff("workspace-diff") {
				gitRows[0].mark(target)
			}
			for i, f := range files {
				target.file = f.File
				gitRows[i+1].mark(target)
			}
			target.file = checkout.File{}
		}
	}
	base += len(gitRows)
	size := func() int {
		size := base + len(shared) + len(children)
		if parent != nil {
			size++
		}
		if worktree != "" {
			size++
		}
		if review != nil {
			size++
		}
		return size
	}
	if size() > room && len(children) > 1 {
		children = nil
		if compact != nil {
			children = []line{compact}
		}
	}
	if size() > room && len(shared) > 1 {
		shared = []line{sharedCompact}
	}
	if size() > room {
		worktree = ""
	}
	if size() > room {
		children = nil
	}
	if size() > room {
		shared = nil
	}
	if size() > room {
		parent = nil
	}
	if size() > room {
		review = nil
	}
	gitBottom := room
	if review != nil {
		gitBottom--
	}

	y := 0
	draw := func(row line) {
		if row != nil {
			p.drawFamily(p.shelfX, y, width, row, place, true)
			y++
		}
	}
	loose := room-size() >= 3
	draw(parent)
	if loose && parent != nil {
		y++
	}
	titleRow := line{{text: displaytext.SingleLine(title), bold: true}}
	target.kind = pointerEditor
	editor := bound && slices.Contains(p.latest.Capabilities, api.ReviewWorkspaceEditorCapability)
	if editor && repo == nil {
		titleRow.mark(target)
	}
	draw(titleRow)
	if loose && folder != "" {
		y++
	}
	if folder != "" {
		row := line{{text: displaytext.SingleLine(folder), role: quietRole}}
		if editor {
			row.mark(target)
		}
		draw(row)
	}
	if worktree != "" {
		place(p.shelfX, y, width, p.ground.renderLine(line{{text: worktree, role: quietRole}}))
		y++
	}
	for _, row := range shared {
		draw(row)
	}
	if loose && len(children) > 0 {
		y++
	}
	for _, row := range children {
		draw(row)
	}
	if y+len(gitRows) < gitBottom {
		y++
	}
	if len(gitRows) > 0 {
		for _, row := range gitRows {
			draw(row)
		}
		if y < gitBottom {
			y++
		}
	}
	draw(review)
	return y
}

func (p *passageView) focusShelf() {
	p.familyShelf.selected = pointerTarget{}
	if len(p.shelf) > 0 {
		p.focus = passageShelf
		return
	}
	for _, hit := range p.familyShelf.hits {
		if p.onShelf(hit.x) {
			p.focus, p.familyShelf.selected = passageShelf, hit.target
			return
		}
	}
}

func (p *passageView) familyKey(key string) (bool, tea.Cmd) {
	var links []pointerTarget
	for _, hit := range p.familyShelf.hits {
		if p.onShelf(hit.x) {
			links = append(links, hit.target)
		}
	}
	selected := p.familyShelf.selected
	if selected.kind == 0 {
		if key == "up" && p.row == 0 && len(links) > 0 {
			p.familyShelf.selected = links[len(links)-1]
			return true, nil
		}
		return false, nil
	}
	i := slices.Index(links, selected)
	switch key {
	case "up", "down":
		if i < 0 {
			p.focusShelf()
			return true, nil
		}
		if key == "up" {
			i = max(0, i-1)
		} else if i == len(links)-1 && len(p.shelf) > 0 {
			p.row, p.familyShelf.selected = 0, pointerTarget{}
			return true, nil
		} else {
			i = min(len(links)-1, i+1)
		}
		p.familyShelf.selected = links[i]
	case "enter":
		if i < 0 {
			p.fail(listingChanged)
			return true, nil
		}
		return true, p.activateFamily(selected)
	}
	return true, nil
}

func (p *passageView) activateFamily(target pointerTarget) tea.Cmd {
	if target.source != p.ref {
		p.fail(listingChanged)
		return nil
	}
	switch target.kind {
	case pointerAttachPasted:
		if target.paste != nil && target.paste == p.currentPastedFiles() {
			p.openAttachmentPicker()
			return p.preparePastedFiles()
		}
	case pointerPassagePull:
		report := p.checkout
		if p.canPickPull() && p.currentCheckout(target) && report.Repository != nil &&
			(report.PullRequest == nil && target.value == "" || report.PullRequest != nil && report.PullRequest.URL == target.value) {
			return p.openPullPicker(false, target.value)
		}
	case pointerCheckoutDiff, pointerEditor:
		if !p.currentCheckout(target) {
			break
		}
		if target.kind == pointerEditor {
			return p.launchHostEditor(api.ReviewSource{NewPath: "."})
		}
		if target.file.Path == "" {
			return p.openPassageDiff("workspace-diff", api.ReviewWork{})
		}
		if repo := p.checkout.Repository; repo != nil && slices.ContainsFunc(repo.Files, func(f checkout.SizedFile) bool { return f.File == target.file }) {
			return p.checkoutReview(&target.file)
		}
	case pointerVisitReview, pointerCopyReview:
		return p.handoffCheckoutReview(target)
	case pointerPassageBack:
		if p.previous != nil && p.previous.reader.ref == target.ref {
			return p.back()
		}
	case pointerFamilyReveal:
		if p.browser != nil && p.browser.family(p.ref).canReveal {
			b := p.browser
			t := &model{
				client: b.client, ctx: b.ctx, ground: b.ground, peers: b.peers, inventoryLanes: b.inventoryLanes,
				pendingReadyByPaneRef: b.pendingReadyByPaneRef, expanded: maps.Clone(b.expanded),
				width: p.shelfWidth(), height: p.height, view: b.view,
			}
			t.buildTree(nil, p.ref)
			if t.showFamily(p.ref) {
				p.familyShelf.tree, p.familyShelf.treeSource = t, b.tree[p.ref.SessionRef()]
				return nil
			}
		}
	case pointerDisclose:
		if t := p.familyShelf.tree; t != nil {
			if n := t.tree[target.parent]; n != nil && n.row.Session.Ref.Reference == target.ref && n.visibleChildren > 0 {
				t.cursor = t.rowIndex(target.ref)
				t.expanded[target.parent] = !t.expanded[target.parent]
				t.rebuild()
				return nil
			}
		}
	case pointerAttach, pointerFamilyParent, pointerFamilyChild:
		return p.browser.visitReaderFamily(p, target)
	}
	p.fail(listingChanged)
	return nil
}

func (p *passageView) admitsFamilyVisit(target pointerTarget) bool {
	if p.browser == nil || target.source != p.ref {
		return false
	}
	if source := p.browser.rowForReference(p.ref); source == nil || source.Session.Ref.Reference != p.ref {
		return false
	}
	if t := p.familyShelf.tree; t != nil {
		if target.kind != pointerAttach || t.rowIndex(target.ref) < 0 {
			return false
		}
	} else if target.kind == pointerAttach {
		if p.checkout == nil || p.checkout.Repository == nil || !slices.Contains(p.checkout.Repository.SharedWith, target.ref.SessionRef()) {
			return false
		}
	}
	// The entry owner revalidates the edge and exact destination before dispatch.
	return true
}

func (p *passageView) drawFamilyTree(width int, place func(int, int, int, string)) bool {
	b, t := p.browser, p.familyShelf.tree
	root := b.tree[p.ref.SessionRef()]
	if root == nil || !b.family(p.ref).canReveal {
		p.familyShelf.tree = nil
		p.fail(listingChanged)
		return false
	}
	if p.familyShelf.treeSource != root {
		t.peers, t.inventoryLanes, t.pendingReadyByPaneRef = b.peers, b.inventoryLanes, b.pendingReadyByPaneRef
		t.rebuild()
		p.familyShelf.treeSource = root
	}
	t.width, t.height = width, p.height
	f := frame{width: width, rowWidth: width, body: p.height - 2, columns: tableColumns{name: width - rowNameStart}}
	last := t.cursor
	if f.body >= 2 && t.cursor == t.rowIndex(p.ref) && t.expanded[p.ref.SessionRef()] && t.tree[p.ref.SessionRef()].visibleChildren > 0 && t.cursor+1 < len(t.rows) {
		last++ // Keep the first child visible beside the selected parent.
	}
	t.top = min(max(0, t.top, last-f.body+1), max(0, t.cursor))
	for {
		f.rows = t.tableViewport(t.top, f.body)
		if len(f.rows) == 0 || t.top >= t.cursor || f.rows[len(f.rows)-1].index >= last {
			break
		}
		t.top++
	}
	for y, row := range t.tableLines(f) {
		place(p.shelfX, y, width, t.renderLine(row))
		left := 0
		for _, part := range row {
			if c := part.pointer; c != nil && (c.target.kind == pointerAttach || c.target.kind == pointerDisclose) {
				target := c.target
				target.source = p.ref
				if target.kind == pointerDisclose {
					target.ref = t.tree[target.parent].row.Session.Ref.Reference
				}
				p.familyShelf.hits = append(p.familyShelf.hits, passageHit{p.shelfX + left, y, min(c.cells, width-left), target, nil})
			}
			left += ansi.StringWidth(part.text)
		}
	}
	place(p.shelfX, p.height-1, width, p.ground.renderLine(line{{text: "enter opens · esc returns", role: quietRole}}))
	return true
}

func (p *passageView) treeKey(key string) tea.Cmd {
	t := p.familyShelf.tree
	switch key {
	case "esc", "ctrl+]":
		p.familyShelf.tree = nil
	case "up", "down":
		delta := 1
		if key == "up" {
			delta = -1
		}
		t.selectRow(max(0, t.cursor+delta))
	case "enter", "space", " ":
		row := t.selectedRow()
		if row == nil {
			return nil
		}
		target := pointerTarget{kind: pointerAttach, source: p.ref, ref: row.Session.Ref.Reference}
		if key != "enter" {
			if t.tree[row.Session.Ref.SessionRef()].visibleChildren == 0 {
				return nil
			}
			target.kind, target.parent = pointerDisclose, target.ref.SessionRef()
		}
		return p.activateFamily(target)
	}
	return nil
}
