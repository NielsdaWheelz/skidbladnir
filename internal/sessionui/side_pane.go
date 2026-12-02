package sessionui

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
)

type sideSection struct {
	heading line
	rows    []line
	total   int
}

// sideLines builds the top and the work independently. Empty rows between
// them absorb changes in the checkout while the rule and button stay put.
func (m *model) sideLines() []line {
	const panelEdge = compositor.SideColumns - 1
	height := m.rail.state.Rows
	if height < 3 {
		return nil
	}

	s := &m.side
	current := m.rail.visit
	row := m.rowForReference(current.ref)
	report := s.report
	reason := m.sideUnasked(row)
	if reason != "" {
		report = nil
	}

	title, rule := line{{text: " "}, {text: "—", role: quietRole}}, sideRule("", "—")
	var folder, worktree, shared, remote line
	var pushFact string
	var sharers []line
	var sections [3]sideSection
	var files []checkout.SizedFile
	var conflicts int
	if report == nil {
		if reason == "" {
			reason = s.reason
		}
		if reason != "" {
			rule = sideRule("", reason)
		}
		if row != nil && reason != sideUnavailable && m.sideUnasked(row) == "" && row.Session.CWD != "" {
			home := ""
			if row.Machine == m.client.Self() {
				home, _ = os.UserHomeDir()
			}
			folder = sideWords(sideFolder(row.Session.CWD, home, row.Label, row.Machine != m.client.Self()), quietRole)
		}
	} else {
		repository := report.Repository
		where := sideFolder(report.Folder, report.Home, current.host, current.ref.Machine != m.client.Self())
		if repository == nil {
			title = line{{text: " "}, {text: where, bold: true}}
			if current.ref.Machine == m.client.Self() && m.client.Editor() != "" {
				title[1].under = ansi.UnderlineSingle
				title = sideControl(title, pointerTarget{kind: pointerEditor, ref: report.ref, folder: report.Folder, editor: m.client.Editor()})
			}
			rule = sideRule("", "not in git")
		} else {
			name, status := repository.Branch, ""
			if name == "" {
				name, status = repository.Head, "no branch"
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
				title = sideControl(title, pointerTarget{kind: pointerCopyBranch, ref: report.ref, value: repository.Branch})
			}
			folder = sideWords(where, quietRole)
			if current.ref.Machine == m.client.Self() {
				if command := m.client.Editor(); command != "" {
					folder[1].role, folder[1].under = inkRole, ansi.UnderlineSingle
					folder = sideControl(folder, pointerTarget{kind: pointerEditor, ref: report.ref, folder: report.Folder, editor: command})
				}
			}
			if repository.WorktreeOf != "" {
				worktree = sideWords("worktree of "+displaytext.SingleLine(repository.WorktreeOf), quietRole)
			}
			if n := len(repository.SharedWith); n > 0 {
				shared = sideWords(fmt.Sprintf("shared with %d sessions", n), quietRole)
				if n <= 3 {
					for _, ref := range repository.SharedWith {
						node := m.tree[ref]
						if node == nil {
							sharers = nil
							break
						}
						row := node.row
						status := m.statusView(row)
						sign := signSpan(status.Sign)
						if status.WorkContinues {
							sign.under, sign.underRole = ansi.UnderlineDouble, frostRole
						}
						name := cutName(displaytext.SingleLine(row.Session.Name), row.Session.NameMode, sideText)
						sharers = append(sharers, sideControl(line{{text: " "}, sign, {text: " "}, {text: name}},
							pointerTarget{kind: pointerAttach, ref: row.Session.Ref.Reference}))
					}
				}
			}

			diff := pointerTarget{kind: pointerCheckoutDiff, ref: report.ref, folder: report.Folder, section: "uncommitted"}
			if repository.Changed > 0 {
				heading := line{{text: " "}, {text: fmt.Sprintf("uncommitted %d", repository.Changed), bold: true}}
				heading = sideSizes(heading, repository.Added, repository.Removed, inkRole)
				sections[0] = sideSection{heading: sideControl(heading, diff), total: repository.Changed}
				files = slices.Clone(repository.Files)
				slices.SortStableFunc(files, func(a, b checkout.SizedFile) int {
					switch {
					case (a.Code == "U") == (b.Code == "U"):
						return 0
					case a.Code == "U":
						return -1
					default:
						return 1
					}
				})
			}
			sections[1] = sideCommits(report, "committed", repository.Committed, inkRole, "")
			pr := ""
			if info := report.PullRequest; info != nil {
				pr = fmt.Sprintf("#%d", info.Number)
				if info.Checks != "" {
					pr += " · " + info.Checks
				}
			}
			sections[2] = sideCommits(report, "pushed", repository.Pushed, quietRole, pr)
			conflicts = repository.Conflicts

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
					remote = sideControl(remote, pointerTarget{kind: pointerCheckoutDiff, ref: report.ref, folder: report.Folder, section: "behind"})
				}
			}

			rule = sideRule("", "default branch unknown")
			if repository.Default != nil {
				fetch := "never fetched"
				if at := repository.FetchedAt; at != nil {
					fetch = "fetched " + sideTime(*at, report.ObservedAt)
				}
				rule = sideRule(displaytext.SingleLine(repository.Default.Name), fetch)
			}
		}
	}
	button := m.sideFooter(report)
	notice, committed := m.sideReceipt(report)
	hasSubject := false
	if committed && report.Repository != nil && len(sections[1].rows) > 0 {
		repo := report.Repository
		hasSubject = len(repo.Committed.OIDs) > 0 && repo.Head != "" && strings.HasPrefix(repo.Committed.OIDs[0], repo.Head)
	}
	shown := [3]int{min(len(files), 12), len(sections[1].rows), len(sections[2].rows)}
	separateTop, separateSections, folded := true, true, false
	for {
		head := []line{title}
		if separateTop && (folder != nil || worktree != nil || shared != nil) {
			head = append(head, nil)
		}
		for _, part := range []line{folder, worktree, shared} {
			if part != nil {
				head = append(head, part)
			}
		}
		if len(sharers) > 0 {
			head[len(head)-1] = sideWords("shared with", quietRole)
			head = append(head, sharers...)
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
				case i == 0 && conflicts > 0 && (folded || (shown[i] == 0 || files[0].Code != "U") && !slices.Contains(report.Next, "resolve")):
					h = sideControl(sideRight(slices.Clone(h[:2]), fmt.Sprintf("%d in conflict", conflicts), emberRole, true, panelEdge), h[1].pointer.target)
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
		receipt := notice
		if committed && (!hasSubject || shown[1] == 0) {
			receipt = "committed"
		}
		base := rule
		if pushFact != "" {
			if height == 3 || height == 4 && receipt != "" {
				base = sideRule("", pushFact)
			} else {
				notes = append(notes, sideWords(pushFact, quietRole))
			}
		}
		if receipt != "" {
			note := sideWords(receipt, quietRole)
			switch {
			case height > 3:
				if committed && hasSubject {
					note = sections[1].rows[0]
				}
				notes = append(notes, note)
			case pushFact != "":
				head[0] = note
			default:
				base = sideRule("", receipt)
			}
		}
		if air := height - len(head) - len(pile) - len(notes) - 2; air >= 0 {
			if shown[0] > 0 {
				copy(pile[1:], sideFiles(report, files[:shown[0]]))
			}
			return slices.Concat(head, make([]line, air), pile, notes, []line{base, button})
		}
		switch {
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
		case sections[2].heading != nil:
			sections[2].heading = nil
		case committed && hasSubject && sections[1].heading != nil && sections[0].heading != nil:
			sections[0].heading = nil
		case sections[1].heading != nil:
			sections[1].heading = nil
		default:
			sections[0].heading = nil
		}
	}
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

func sideRule(branch, fact string) line {
	const edge = compositor.SideColumns - 1
	row := line{{text: " "}, {text: "─", role: quietRole}, {text: " "}}
	if branch != "" {
		width := sideText - ansi.StringWidth(fact) - 5
		row = append(row, span{text: ansi.Truncate(branch, width, "…")}, span{text: "   "})
	}
	row = append(row, span{text: ansi.Truncate(displaytext.SingleLine(fact), edge-row.width()-2, "…"), role: quietRole})
	return append(row, span{text: " " + strings.Repeat("─", edge-row.width()-1), role: quietRole})
}

func sideTime(at, observed time.Time) string {
	if at.Local().Format(time.DateOnly) == observed.Local().Format(time.DateOnly) {
		return at.Local().Format("15:04")
	}
	return at.Local().Format(time.DateOnly)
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

func sideSize(n *int, sign string) string {
	if n == nil || *n <= 0 {
		return ""
	}
	switch {
	case *n >= 10000:
		return sign + strconv.Itoa(*n/1000) + "k"
	case *n >= 1000:
		return sign + strings.TrimSuffix(fmt.Sprintf("%.1f", float64(*n)/1000), ".0") + "k"
	default:
		return sign + strconv.Itoa(*n)
	}
}

// The two right edges match the pane pictures. An absent size needs no column.
func sideSizes(row line, added, removed *int, ink role) line {
	return sideRight(sideRight(row, sideSize(added, "+"), ink, false, 25), sideSize(removed, "−"), ink, false, 31)
}

func sideFiles(report *sideReport, files []checkout.SizedFile) []line {
	names := make(map[string]int, len(files))
	for _, file := range files {
		path := strings.TrimSuffix(displaytext.SingleLine(file.Path), "/")
		names[path[strings.LastIndex(path, "/")+1:]]++
	}
	var rows []line
	for _, file := range files {
		path := displaytext.SingleLine(file.Path)
		base := strings.TrimSuffix(path, "/")
		at := strings.LastIndex(base, "/") + 1
		name := path[at:]
		if names[base[at:]] > 1 {
			name = path
		}
		room := sideText
		if size := sideSize(file.Removed, "−"); size != "" {
			room = 31 - 4 - ansi.StringWidth(size)
		}
		if size := sideSize(file.Added, "+"); size != "" {
			room = 25 - 4 - ansi.StringWidth(size)
		}
		sign := span{text: file.Code, role: quietRole}
		if file.Code == "U" {
			sign.role, sign.bold = emberRole, true
		}
		visible := ansi.Truncate(name, room, "…")
		if names[base[at:]] > 1 && visible != name {
			visible = "…" + tail(name, room-1)
		}
		row := line{{text: " "}, sign, {text: " "}, {text: visible, strike: file.Code == "D"}}
		row = sideSizes(row, file.Added, file.Removed, quietRole)
		rows = append(rows, sideControl(row, pointerTarget{kind: pointerFile, ref: report.ref, folder: report.Folder, file: file.File}))
	}
	return rows
}

func sideCommits(report *sideReport, section string, commits *checkout.Commits, ink role, fact string) sideSection {
	if commits == nil || commits.Count == 0 {
		return sideSection{}
	}
	target := pointerTarget{kind: pointerCheckoutDiff, ref: report.ref, folder: report.Folder, section: section}
	heading := line{{text: " "}, {text: fmt.Sprintf("%s %d", section, commits.Count), bold: true}}
	heading = sideRight(heading, fact, quietRole, false, compositor.SideColumns-1)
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
