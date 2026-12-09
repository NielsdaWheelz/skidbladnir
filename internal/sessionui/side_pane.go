package sessionui

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/x/ansi"
)

type sideSection struct {
	heading line
	rows    []line
	total   int
}

// lines spends room on the heading, a window of rows, and an overflow
// count. A collapsed window never displaces its focused row.
func (s sideSection) lines(room, focused int) []line {
	if s.heading == nil || room < 1 {
		return nil
	}
	n := min(5, len(s.rows), room-1)
	if n > 1 && n < s.total && n+1 == room {
		n--
	}
	if n == 0 {
		return []line{s.heading}
	}
	first := max(0, focused-n+1)
	rows := append([]line{s.heading}, s.rows[first:first+n]...)
	if n < s.total && len(rows) < room {
		rows = append(rows, sideWords(fmt.Sprintf("… %d more", s.total-n), quietRole))
	}
	return rows
}

// sideLines builds the top and the work independently. Empty rows between
// them absorb changes in the checkout while the rule and button stay put.
// A selections section is supplied only once the chat's seven side rows fit.
func (m *model) sideLines(height int, selections sideSection, focused int) []line {
	const panelEdge = compositor.SideColumns - 1
	if height < 3 {
		return nil
	}

	s := &m.side
	current := m.shown()
	row := m.rowForReference(current.ref)
	report := s.report
	cwd, reason := m.sideCheckout(row)
	if reason != "" || report != nil && report.shown != current {
		report = nil
	}

	title, rule := line{{text: " "}, {text: "—", role: quietRole}}, sideRule("—", quietRole)
	var folder, worktree, shared, remote line
	var pushFact string
	var sharers []line
	var sections [3]sideSection
	var files []checkout.SizedFile
	if report == nil {
		if reason != "" && reason != sideUnavailable {
			rule = sideRule(reason, quietRole)
		} else if reason == "" && (s.lane.flight != 0 || s.lane.trailing) {
			rule = sideRule("reading git…", quietRole)
		}
		if cwd != "" {
			home := ""
			if row.Machine == m.client.Self() {
				home, _ = os.UserHomeDir()
			}
			folder = sideWords(sideFolder(cwd, home, row.Label, row.Machine != m.client.Self()), quietRole)
		}
	} else {
		repository := report.Repository
		where := sideFolder(report.selectedFolder, report.Home, row.Label, current.ref.Machine != m.client.Self())
		if repository == nil {
			title = line{{text: " "}, {text: where, bold: true}}
			if current.ref.Machine == m.client.Self() && m.client.Editor() != "" {
				title[1].under = ansi.UnderlineSingle
				target := report.control(pointerEditor, "")
				target.editor = m.client.Editor()
				title = sideControl(title, target)
			}
			rule = sideRule("outside git", quietRole)
		} else {
			name, status := repository.Branch, ""
			if name == "" {
				name, status = repository.Head, "detached"
			} else if repository.Head == "" {
				status = "unborn"
			}
			switch repository.Operation {
			case "rebase":
				status = "rebasing"
			case "merge":
				status = "merging"
			case "cherry-pick":
				status = "cherry-picking"
			case "revert":
				status = "reverting"
			}
			if status != "" {
				status = "  " + status
			}
			title = line{{text: " "}, {text: ansi.Truncate(displaytext.SingleLine(name), panelEdge-1-ansi.StringWidth(status), "…"), bold: true},
				{text: status, role: quietRole}}
			if repository.Branch != "" {
				title = sideControl(title, report.control(pointerCopyBranch, repository.Branch))
			}
			folder = sideWords(where, quietRole)
			if current.ref.Machine == m.client.Self() {
				if command := m.client.Editor(); command != "" {
					folder[1].role, folder[1].under = inkRole, ansi.UnderlineSingle
					target := report.control(pointerEditor, "")
					target.editor = command
					folder = sideControl(folder, target)
				}
			}
			if repository.WorktreeOf != "" {
				worktree = sideWords("worktree of "+displaytext.SingleLine(repository.WorktreeOf), quietRole)
			}
			shared, sharers = m.sharedLines(repository.SharedWith, current)
			switch report.sharingState {
			case "pending":
				shared = sideWords("checking sharing…", quietRole)
			case "incomplete", "unavailable":
				message := "sharing incomplete"
				if n := len(repository.SharedWith); n > 0 {
					message = fmt.Sprintf("%d seen · sharing incomplete", n)
				}
				shared = sideWords(message, quietRole)
				if len(sharers) > 0 {
					sharers[0] = shared
				}
			}

			if repository.Changed > 0 {
				sections[0] = sideSection{heading: line{}, total: repository.Changed}
				files = checkoutFiles(repository)
			}
			sections[1] = sideCommits(report, "committed", repository.Committed, inkRole)
			sections[2] = sideCommits(report, "pushed", repository.Pushed, quietRole)

			var fact string
			switch {
			case repository.RemoteGone:
				fact = "remote branch gone"
			case repository.OldCopies != 0:
				fact = fmt.Sprintf("%d old copies on origin", repository.OldCopies)
			case repository.Upstream != nil && repository.Upstream.Behind > 0:
				fact = fmt.Sprintf("%d to pull", repository.Upstream.Behind)
			case repository.Upstream == nil && (report.Push != nil && report.Push.Ready || sections[1].total > 0):
				fact = "no upstream"
			}
			if push := report.Push; push != nil {
				switch {
				case !push.Ready:
					pushFact = push.Reason
				case repository.Upstream == nil || repository.RemoteGone:
					pushFact = fact
				}
			}
			if fact != "" && fact != pushFact {
				remote = sideRight(nil, fact, quietRole, false, panelEdge)
				if repository.Upstream != nil && repository.Upstream.Behind > 0 && repository.OldCopies == 0 && !repository.RemoteGone {
					target := report.control(pointerCheckoutDiff, "")
					target.section = "behind"
					remote = sideControl(remote, target)
				}
			}

			if repository.Default != nil {
				rule = sideRule(repository.Default.Name, inkRole)
			} else {
				switch report.detailState {
				case "pending":
					rule = sideRule("reading git details…", quietRole)
				case "unavailable":
					rule = sideRule("git details unavailable", quietRole)
				default:
					rule = sideRule("default branch unknown", quietRole)
				}
			}
		}
	}
	button, review := m.sideFooter(report), m.sideReview(report)
	if report != nil && review == nil {
		switch report.reviewState {
		case "pending":
			review = sideWords("checking pull request…", quietRole)
		case "unavailable":
			review = sideWords("pull request status unavailable", quietRole)
		}
	}
	parent, children, childSummary := m.familyLines(current)
	floor := 0
	if selections.heading != nil {
		floor = 1
		if focused >= 0 {
			floor++
		}
	}
	separateFamily := true
	shown := [3]int{min(len(files), 12), len(sections[1].rows), len(sections[2].rows)}
	separateTop, separateSections, folded := true, true, false
	for {
		var head []line
		if parent != nil {
			head = append(head, parent)
			if separateFamily {
				head = append(head, nil)
			}
		}
		head = append(head, title)
		if separateTop && (folder != nil || worktree != nil || shared != nil) {
			head = append(head, nil)
		}
		for _, part := range []line{folder, worktree} {
			if part != nil {
				head = append(head, part)
			}
		}
		if len(sharers) > 0 {
			head = append(head, sharers...)
		} else if shared != nil {
			head = append(head, shared)
		}
		if len(children) > 0 || childSummary != nil {
			if separateFamily && (folder != nil || worktree != nil || shared != nil) {
				head = append(head, nil)
			}
			if len(children) > 0 {
				head = append(head, children...)
			} else {
				head = append(head, childSummary)
			}
		}

		var pile []line
		for i, section := range sections {
			if section.heading == nil && (i != 1 || remote == nil || folded) {
				continue
			}
			if len(pile) > 0 && separateSections {
				pile = append(pile, nil)
			}
			if h := section.heading; h != nil {
				switch {
				case folded && i == 1 && remote != nil:
					h = sideRight(slices.Clone(h[:2]), remote[2].text, quietRole, false, panelEdge)
					h[1 : len(h)-1].mark(section.heading[1].pointer.target)
					if remote[1].pointer != nil {
						h[len(h)-1:].mark(remote[1].pointer.target)
					} else {
						h[1:].mark(section.heading[1].pointer.target)
					}
				}
				pile = append(pile, h)
				if i == 0 {
					// Reserve the rows until the fit determines which names share a basename.
					pile = append(pile, make([]line, shown[i])...)
				} else {
					pile = append(pile, section.rows[:shown[i]]...)
				}
				if shown[i] > 0 && shown[i] < section.total {
					pile = append(pile, sideWords(fmt.Sprintf("… %d more", section.total-shown[i]), quietRole))
				}
			}
			if i == 1 && remote != nil && !folded {
				pile = append(pile, remote)
			}
		}
		var notes []line
		base := rule
		if pushFact != "" {
			if height == 3 {
				base = sideRule(pushFact, quietRole)
			} else {
				notes = append(notes, sideWords(pushFact, quietRole))
			}
		}
		if review != nil {
			notes = append(notes, review)
			if len(notes)+2 == height {
				head = nil
			}
		}
		if air := height - len(head) - len(pile) - len(notes) - 2; air >= floor {
			if sections[0].heading != nil {
				visible := files[:shown[0]]
				resolveVisible := slices.ContainsFunc(button, func(part span) bool { return part.text == "resolve " })
				rows := uncommittedRows(report.Repository, visible, panelEdge-1, resolveVisible, "uncommitted")
				for i, row := range rows {
					target := report.control(pointerCheckoutDiff, "")
					target.section = "uncommitted"
					if i > 0 {
						target.kind, target.file = pointerFile, visible[i-1].File
					}
					pile[i] = sideControl(append(line{{text: " "}}, row...), target)
				}
			}
			selection := selections.lines(air, focused)
			return slices.Concat(head, selection, make([]line, air-len(selection)), pile, notes, []line{base, button})
		}
		switch {
		case separateFamily && (parent != nil || childSummary != nil):
			separateFamily = false
		case len(children) > 0:
			children = nil
		case len(sharers) > 0:
			sharers = nil
		case worktree != nil:
			worktree = nil
		case shown[0] > 5:
			shown[0]--
		case shown[2] > 3:
			shown[2]--
		case shown[1] > 3:
			shown[1]--
		case shown[0] > 0:
			shown[0]--
		case shown[2] > 0:
			shown[2]--
		case shown[1] > 0:
			shown[1]--
		case separateSections:
			separateSections = false
		case folder != nil:
			folder = nil
		case separateTop:
			separateTop = false
		case !folded:
			folded = true
		case shared != nil:
			shared = nil
		case childSummary != nil:
			childSummary = nil
		case parent != nil:
			parent = nil
		case sections[2].heading != nil:
			sections[2].heading = nil
		case sections[1].heading != nil:
			sections[1].heading = nil
		default:
			sections[0].heading = nil
		}
	}
}

// Family navigation belongs to the shown session. A failed checkout cannot
// remove it. Both desktop surfaces draw these same spans and exact controls.
func (m *model) familyLines(current shownKey) (parent line, children []line, summary line) {
	source := current.ref
	family := m.family(source)
	if family.parent != nil {
		parent = m.sessionLink(*family.parent, pointerTarget{kind: pointerFamilyParent, shown: current, source: source, ref: family.parent.Session.Ref.Reference})
	} else if family.parentNotice != "" {
		parent = sideWords(family.parentNotice, quietRole)
	}
	n := len(family.children)
	if n == 0 {
		if family.incomplete {
			summary = sideWords("inventory incomplete", quietRole)
		}
		return parent, nil, summary
	}

	label := "children"
	if n == 1 {
		label = "child"
	}
	if family.incomplete {
		label = "observed " + label
	}
	heading := sideWords(label, quietRole)
	count := fmt.Sprintf("%d %s", n, label)
	if family.canReveal {
		switch {
		case n == 1:
			count = "see " + label
		case family.incomplete:
			count = "see " + count
		default:
			count = "see all " + count
		}
		summary = sideControl(sideWords(count, quietRole), pointerTarget{kind: pointerFamilyReveal, shown: current, source: source, ref: source})
	} else {
		summary = sideWords(count, quietRole)
	}
	if n > 3 {
		heading = summary
	}
	children = []line{heading}
	for _, child := range family.children[:min(3, n)] {
		children = append(children, m.sessionLink(child, pointerTarget{kind: pointerFamilyChild, shown: current, source: source, ref: child.Session.Ref.Reference}))
	}
	return parent, children, summary
}

func (m *model) sharedLines(refs []api.SessionRef, current shownKey) (summary line, expanded []line) {
	if len(refs) == 0 {
		return nil, nil
	}
	noun := "sessions"
	if len(refs) == 1 {
		noun = "session"
	}
	summary = sideWords(fmt.Sprintf("shared with %d %s", len(refs), noun), quietRole)
	if len(refs) > 3 {
		return summary, nil
	}
	expanded = []line{sideWords("also open in", quietRole)}
	for _, ref := range refs {
		node := m.tree[ref]
		if node == nil {
			return summary, nil
		}
		expanded = append(expanded, m.sessionLink(node.row, pointerTarget{kind: pointerAttach, shown: current, source: current.ref, ref: node.row.Session.Ref.Reference}))
	}
	return summary, expanded
}

func (m *model) sessionLink(row fleetclient.Row, target pointerTarget) line {
	target.browser = sessionBrowserRow(&row).key
	l := line{{text: " "}}
	if target.kind == pointerFamilyParent {
		l = append(l, span{text: "↑ parent  ", role: quietRole})
	} else {
		l = append(l, m.rowSign(row), span{text: " "})
	}
	room := compositor.SideColumns - 1 - l.width()
	suffix := ""
	nameRole := inkRole
	stale := target.kind == pointerFamilyChild && !row.Available
	if stale {
		suffix = "  last seen"
		nameRole = quietRole
	}
	if row.Machine != target.source.Machine {
		hostRoom := room - ansi.StringWidth(suffix) - 4 // separation plus two name cells
		suffix = "  " + ansi.Truncate(displaytext.SingleLine(row.Label), hostRoom, "…") + suffix
	}
	name := cutName(displaytext.SingleLine(row.Session.Name), row.Session.NameMode, room-ansi.StringWidth(suffix))
	l = append(l, span{text: name, role: nameRole})
	if suffix != "" {
		l = append(l, span{text: suffix, role: quietRole})
	}
	if stale {
		return l
	}
	return sideControl(l, target)
}

func sideWords(text string, ink role) line {
	return line{{text: "   "}, {text: ansi.Truncate(displaytext.SingleLine(text), sideText, "…"), role: ink}}
}

// Every sidebar control occupies the sign and text cells.
func sideControl(row line, target pointerTarget) line {
	const edge = compositor.SideColumns - 1
	if row[0].text == "   " {
		row[0].text = "  "
		row = append(line{{text: " "}}, row...)
	}
	if cells := row.width(); cells < edge {
		row = append(row, span{text: strings.Repeat(" ", edge-cells)})
	}
	row[1:].mark(target)
	return row
}

func sideFolder(folder, home, machine string, remote bool) string {
	if rest, ok := strings.CutPrefix(folder, home); home != "" && ok && (rest == "" || rest[0] == '/') {
		folder = "~" + rest
	}
	folder = displaytext.SingleLine(folder)
	prefix := ""
	if remote {
		prefix = ansi.Truncate(displaytext.SingleLine(machine), sideText/2, "…") + ":"
	}
	room := sideText - ansi.StringWidth(prefix)
	if kept := pathTail(folder, room); kept != "" {
		return prefix + kept
	}
	return prefix + "…" + tail(folder, room-1)
}

func sideRule(label string, ink role) line {
	const edge = compositor.SideColumns - 1
	row := line{{text: " "}, {text: "─", role: quietRole}, {text: " "}}
	row = append(row, span{text: ansi.Truncate(displaytext.SingleLine(label), edge-row.width()-2, "…"), role: ink})
	return append(row, span{text: " " + strings.Repeat("─", edge-row.width()-1), role: quietRole})
}

func sideRight(row line, value string, ink role, bold bool, edge int) line {
	if len(row) == 0 {
		row = line{{text: " "}}
	}
	room := edge - row.width() - 1
	if value == "" || room <= 0 {
		return row
	}
	value = ansi.Truncate(value, room, "…")
	return append(row, span{text: strings.Repeat(" ", room+1-ansi.StringWidth(value))}, span{text: value, role: ink, bold: bold})
}

func sideCommits(report *sideReport, section string, commits *checkout.Commits, ink role) sideSection {
	if commits == nil || commits.Count == 0 {
		return sideSection{}
	}
	target := report.control(pointerCheckoutDiff, "")
	target.section = section
	heading := line{{text: " "}, {text: fmt.Sprintf("%s %d", section, commits.Count), bold: true}}
	var rows []line
	for i, subject := range commits.Subjects[:min(5, len(commits.Subjects))] {
		row := sideWords(subject, ink)
		if i < len(commits.OIDs) {
			target.value = commits.OIDs[i]
			row = sideControl(row, target)
		}
		rows = append(rows, row)
	}
	target.value = ""
	return sideSection{heading: sideControl(heading, target), rows: rows, total: commits.Count}
}

// pathTail keeps the end of a path that does not fit: whole components behind
// "…/", or nothing when even the last is too long.
func pathTail(path string, room int) string {
	for ansi.StringWidth(path) > room {
		_, rest, cut := strings.Cut(strings.TrimPrefix(path, "…/"), "/")
		if !cut {
			return ""
		}
		path = "…/" + rest
	}
	return path
}
