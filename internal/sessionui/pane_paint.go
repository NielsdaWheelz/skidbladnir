package sessionui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Native controls already carry exact click targets. Publish only the controls
// that survived layout, in screen order. Work and tab geometry belong to stage().
func (m *model) paneControls(painted paintedBrowser, use func(line, int, navRegion, navPointer)) {
	left, top, width, _ := m.stage()
	for y, row := range painted.lines {
		x := 0
		for i, part := range row {
			if c := part.pointer; c != nil {
				end := x + c.cells
				switch {
				case c.target.kind == pointerTab && y == 0 && end <= painted.width &&
					(m.managed != nil || top > 0 && x >= left && end <= left+width):
					target := c.target
					use(row, i, navTabs, navPointer{target: target, revision: m.rail.tabRevision[target.tab-1]})
				case m.managed == nil && y < len(painted.lines)-2 && x > left+width && end <= painted.width:
					use(row, i, navSidebar, navPointer{target: c.target})
				case m.managed == nil && c.target.kind == pointerAttach && y < len(painted.lines)-2 && end < left:
					use(row, i, navBrowser, navPointer{target: c.target})
				}
			}
			x += ansi.StringWidth(part.text)
		}
	}
}

func (m *model) paintPaneFrame(painted paintedBrowser) navFrame {
	var frame navFrame
	if m.terminalLent || m.paneModal() || m.managed == nil && m.rail.visit == nil {
		return frame
	}
	binding := m.currentPaneBinding()
	width := painted.width
	if p := m.managed; p != nil {
		if !p.familyShelf.paneWork {
			return frame
		}
		width = p.width
		for _, item := range p.familyShelf.paneItems {
			if ansi.StringWidth(paneActionText(navSidebar, item)) <= width {
				frame[navSidebar] = append(frame[navSidebar], item)
			}
		}
	}
	work := navItem{target: binding, verb: "type"}
	if binding != nil && ansi.StringWidth(paneActionText(navWork, work)) <= width {
		frame[navWork] = []navItem{work}
	}
	selected := m.selectedEntry()
	m.paneControls(painted, func(_ line, _ int, region navRegion, choice navPointer) {
		target := choice.target
		if m.busy && !m.admitsClick(target) {
			return
		}
		verb := paneVerb(target)
		preferred := false
		switch region {
		case navBrowser:
			i := m.browserKeyIndex(target.browser)
			if i < 0 || m.browserEntryGuard(&m.rows[i]) != "" {
				return
			}
			preferred = selected != nil && selected.key == target.browser
			verb = "open"
		case navTabs:
			if row := m.tabRow(target.browser); row == nil || m.attachGuard(*row) != "" {
				return
			}
			preferred = m.rail.activeTab == target.tab
			verb = "open"
		}
		item := navItem{target: choice, verb: verb, preferred: preferred}
		if verb != "" && ansi.StringWidth(paneActionText(region, item)) <= width {
			frame[region] = append(frame[region], item)
		}
	})
	return frame
}

func paneVerb(target pointerTarget) string {
	switch target.kind {
	case pointerAttach, pointerFamilyParent, pointerFamilyChild:
		return "open session"
	case pointerDisclose, pointerFamilyReveal:
		return "show family"
	case pointerEditor:
		return "open editor"
	case pointerFile:
		return "open file diff"
	case pointerCopyBranch:
		return "copy branch"
	case pointerCheckoutDiff:
		return "open diff"
	case pointerCheckoutSteps:
		if target.value == "pr" {
			return "create pull request"
		}
		return target.value
	case pointerVisitReview:
		return "open pull request"
	case pointerCopyReview:
		return "copy pr url"
	case pointerPassagePull:
		return "choose pull request"
	}
	return ""
}

func paneEdge(mark string) span { return span{text: mark, role: goldRole} }

// Prefer the spare cell on a control. A compact tab may have only a digit and
// its close button; the hint identifies that digit even without color.
func (l line) markPaneItem(first int, cells int) bool {
	placed := false
	for i := first; i < len(l) && cells > 0; i++ {
		part := &l[i]
		if !part.bare {
			part.under, part.underRole = ansi.UnderlineDouble, goldRole
		}
		if !placed {
			switch {
			case strings.HasPrefix(part.text, " "):
				part.text = "›" + part.text[1:]
				placed = true
			case strings.HasPrefix(part.text, "→ "):
				part.text = "› " + part.text[len("→ "):]
				placed = true
			case strings.HasPrefix(part.text, "╭ "), strings.HasPrefix(part.text, "┏ "):
				part.text = strings.Replace(part.text, " ", "›", 1)
				placed = true
			}
		}
		cells -= ansi.StringWidth(part.text)
	}
	return placed
}

func (m *model) markPaneFrame(painted paintedBrowser, region navRegion, choice navTarget) {
	left, _, width, _ := m.stage()
	if m.managed == nil {
		for _, row := range painted.lines[:max(0, len(painted.lines)-2)] {
			x := 0
			for i, part := range row {
				if part.text == "│" {
					switch {
					case x == left-1 && region == navBrowser, x == left+width && region == navWork:
						row[i] = paneEdge("▌")
					case x == left-1 && region == navWork, x == left+width && region == navSidebar:
						row[i] = paneEdge("▐")
					}
				}
				x += ansi.StringWidth(part.text)
			}
		}
	}
	if _, ok := choice.(navPointer); !ok && region != navTabs {
		return
	}
	tabEdge := false
	m.paneControls(painted, func(row line, first int, candidateRegion navRegion, candidate navPointer) {
		if candidateRegion != region {
			return
		}
		if region == navTabs && !tabEdge && strings.HasSuffix(row[first].text, " ") {
			row[first].text = strings.TrimSuffix(row[first].text, " ") + "▌"
			row[first].role = goldRole
			tabEdge = true
		}
		if candidate != choice {
			return
		}
		if region == navBrowser && first > 0 {
			switch row[0].text {
			case " ", "▏", "▌":
				row[0].text, row[0].role = "›", goldRole
			}
		}
		placed := row.markPaneItem(first, row[first].pointer.cells)
		if region == navSidebar && !placed && first > 0 && row[first-1].text == " " {
			row[first-1].text, row[first-1].role = "›", goldRole
		}
	})
}

// Only the managed shelf owns these controls. The header and footer may also
// have hit targets, so recording their paint in the same hit map is insufficient.
func (p *passageView) markManagedPane(view string, region navRegion, choice navTarget, hints string) string {
	rows := strings.Split(view, "\n")
	if !p.familyShelf.paneWork || len(rows) != p.height {
		return view
	}
	place := func(x, y int, mark span) {
		if x < 0 || x >= p.width || y < 0 || y >= len(rows) {
			return
		}
		row := ansi.Truncate(rows[y], x, "")
		row += strings.Repeat(" ", max(0, x-ansi.StringWidth(row)))
		rows[y] = row + p.ground.renderLine(line{mark}) + ansi.Cut(rows[y], x+1, p.width)
	}
	switch region {
	case navWork:
		place(p.familyShelf.paneHeading, 0, paneEdge("▌"))
	case navSidebar:
		place(p.shelfX-1, 0, paneEdge("▐"))
		switch item := choice.(type) {
		case navShelf:
			for _, hit := range p.familyShelf.hits {
				if p.onShelf(hit.x) && hit.target == item.target && item.reader == p {
					place(hit.x-1, hit.y, span{text: "›", role: goldRole})
					break
				}
			}
		case navCitation:
			for i := range p.shelfRows {
				if p.shelf[p.shelfFirst+i].ID == item.id {
					place(p.shelfX-1, p.shelfY+i, span{text: "›", role: goldRole})
					break
				}
			}
		}
	}
	if hints != "" {
		rows[len(rows)-1] = hints
	}
	return strings.Join(rows, "\n")
}
