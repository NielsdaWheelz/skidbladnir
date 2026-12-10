package sessionui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview/identity"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessionselection"
	"github.com/charmbracelet/x/ansi"
)

const (
	groupColumn = iota
	profileColumn
	selectionColumn
	placeColumn
	columnCount

	rowNameStart = 4 // lip, sign, gap, root disclosure
	unknownPlace = "remote context unknown"
	unknownPath  = "directory unavailable"
)

type tableColumns struct {
	name  int
	width [columnCount]int
	start [columnCount]int // screen column, or zero for a lane that did not fit
}

type tablePlacement struct {
	index, line, heading int
}

// windowFooter is the bar: the window's last compositor.FooterRows rows,
// in every layout. The stage ends above it.
type windowFooter struct{ status, caption, hints int }

func (m *model) footer() windowFooter {
	status := m.height - compositor.FooterRows
	return windowFooter{status: status, caption: status + 1, hints: status + 2}
}

func (f windowFooter) body() int { return max(0, f.status) }

// minimumHeight leaves one list row above the bar. Below it only enlarge paints.
const minimumHeight = compositor.FooterRows + 1

func statusHintRoom(width, count int) int {
	if count > 0 && width >= len(issuesHint) {
		return max(0, width-len(issuesHint)-2)
	}
	return width
}

func (m *model) inspectionSize() (int, int) {
	left, _, width, height := m.stage()
	switch {
	case m.chat() != nil:
		return width, height
	case m.hasStage():
		return max(0, left-1), m.footer().body()
	default:
		return m.width, m.footer().body()
	}
}

type frame struct {
	width, rowWidth, body, top int
	live, shelf                int
	strip, bar, blank          bool
	footer                     windowFooter
	columns                    tableColumns
	rows                       []tablePlacement
	foldAt                     int
	fold                       []line
	band                       []line
	bankedReads                []quotaDemand
}

func (f frame) bandLimit() int { return (f.body + len(f.band) - len(f.fold)) / 2 }

// listBody measures the list's chrome without consulting its rows.
func (m *model) listBody() frame {
	footer := m.footer()
	f := frame{width: m.width, rowWidth: m.width, body: footer.body(), top: m.top, footer: footer}
	if m.width >= 4 {
		f.width -= 2
		f.rowWidth--
	}
	// The strip and the tab bar each keep one row below them for the list.
	f.strip = f.body > 1 && m.width >= 6
	f.blank = m.height >= 12 && f.strip
	// The table draws the tab bar under the strip; beside a visit it is the session's.
	f.bar = f.body > 2 && f.strip && !m.hasStage() && m.tabbed()
	for _, drawn := range [...]bool{f.strip, f.bar, f.blank} {
		if drawn {
			f.body--
		}
	}
	return f
}

func (m *model) chrome() frame { return m.chromeFor(m.fold) }

// chromeFor reserves the shelf before sizing the proposed fold and usage.
func (m *model) chromeFor(dialog fold) frame {
	f := m.listBody()
	f.live = m.shelfStart()
	f.shelf = min(len(m.rows)-f.live, shelfRoom(f.body))
	if dialog.kind != foldNone || dialog.lost != nil {
		f.shelf = min(f.shelf, 1)
	}
	f.body -= f.shelf
	if dialog.lost != nil && f.body > 0 {
		// A disabled fold occupies even the last body line.
		f.fold = m.foldLines(dialog, max(1, f.body-1), f.rowWidth)
	}
	pinned := f.shelf > 0
	picker := dialog.savedConversationPicker()
	showUsage := dialog.kind != foldQuota && dialog.kind != foldUsageHistory &&
		!(pinned && picker && dialog.conversations.screen == "preview")
	if m.band && showUsage {
		f.band, f.bankedReads = m.usageBand(f.bandLimit(), f.width)
	}
	if showUsage && (pinned || !picker) && len(f.band) == 0 && f.width >= 12 && f.body > len(f.fold)+1 {
		if usage := m.weeklyQuota(f.width, pinned); len(usage) != 0 {
			f.band = []line{usage}
		}
	}
	f.body -= len(f.band)
	return f
}

// viewport resolves scroll position and visible quota reads after an update.
func (m *model) viewport() frame {
	f := m.chrome()
	f.top = min(max(0, f.top), max(0, f.live-1))
	tableHeight := f.body - len(f.fold)
	if f.live == 0 || tableHeight <= 0 {
		return f
	}
	follow := m.cursor >= 0 && m.cursor < f.live
	if follow {
		f.top = min(max(f.top, m.cursor-tableHeight+1), m.cursor)
	}
	for {
		f.rows = m.tableViewport(f.top, tableHeight)
		if !follow || f.rows[len(f.rows)-1].index >= m.cursor {
			break
		}
		f.top++
	}
	if last := f.rows[len(f.rows)-1]; f.top > 0 && last.index == f.live-1 && last.line < tableHeight-1 {
		f.top = max(0, f.live-tableHeight)
		f.rows = m.tableViewport(f.top, tableHeight)
	}
	return f
}

func (m *model) frame() frame {
	f := m.viewport()
	nameRoom := f.rowWidth - rowNameStart
	if m.nativeVisit() != nil {
		nameRoom-- // the last row cell names the session shown on the stage
	}
	f.columns = m.fitColumns(max(0, nameRoom))
	if len(f.fold) != 0 {
		f.foldAt = f.body - len(f.fold)
	} else if m.fold.foot() || m.fold.inline() && m.cursor >= 0 {
		capacity := m.fold.capacity(f.body)
		if m.fold.kind == foldKeys {
			// The map cannot scroll, so it also takes the lines below the list's
			// last row. Keep its ordinary page size when the shelf takes a line.
			drawn := 1
			if len(f.rows) > 0 {
				drawn = f.rows[len(f.rows)-1].line + 1
			}
			capacity = max(min(f.body, m.fold.capacity(f.body+f.shelf)), f.body-drawn)
		}
		lines := m.foldLines(m.fold, capacity, f.rowWidth)
		if m.fold.foot() {
			f.composeFoot(lines)
		} else {
			f.composeInline(m.cursor, lines)
		}
	}
	for i := range f.shelf {
		f.rows = append(f.rows, tablePlacement{index: f.live + i, line: f.body + i, heading: -1})
	}
	return f
}

// caption is the bar's middle row, across the window. While the list is drawn
// it describes the selected row. A stage at column 0 covers the list, so the
// caption describes the shown session with every fact a list would carry.
func (m *model) caption(f frame) line {
	width, margin := m.statusWidth(), line(nil)
	if width >= 4 {
		width, margin = width-2, line{{text: " "}}
	}
	room := width
	if width >= 12 {
		room -= 5
	}
	var caption line
	switch left, _, _, _ := m.stage(); {
	case m.standalone || m.hasStage() && left == 0:
		if i := m.rowIndex(m.shown().ref); i >= 0 {
			// With no list columns, the caption includes every fact that fits.
			caption = m.tableCaption(&m.rows[i], frame{}, false, room)
		}
	case m.fold.kind == foldDraft && !m.fold.seeded:
		label := "new session on "
		if _, terminal := m.form.target.(terminalTarget); terminal {
			label = "new terminal on "
		}
		caption = line{{text: ansi.Truncate(label+displaytext.SingleLine(m.form.machine.Label), room, "…")}}
	case m.fold.savedConversationPicker():
		label := "saved conversations"
		if machine := m.fold.conversations.scope.machine; machine != "" {
			if i := m.peerIndex(machine); i >= 0 && m.peers[i].Label != "" {
				machine = m.peers[i].Label
			}
			label += " on " + displaytext.SingleLine(machine)
		}
		caption = line{{text: ansi.Truncate(label, room, "…")}}
	case m.cursor >= 0 && m.fold.kind != foldUsageHistory:
		caption = m.tableCaption(m.selectedEntry(), f, true, room)
	}
	if width >= 12 {
		rule := append(line{{text: "── ", role: quietRole}}, caption...)
		if len(caption) > 0 {
			rule = append(rule, span{text: " "})
		}
		caption = append(rule, span{text: strings.Repeat("─", max(0, width-rule.width())), role: quietRole})
	}
	return append(margin, caption...)
}

// Section decoration uses spare lines, never the last line for a row.
func (m *model) tableViewport(first, height int) []tablePlacement {
	var rows []tablePlacement
	y := 0
	end := m.shelfStart()
	for index := first; index < end && y < height; index++ {
		heading := -1
		row := m.rows[index]
		room := height - y - 1
		if tail := height - y - (end - index); tail >= 0 {
			room = tail
		}
		show := row.section != "" && m.width >= 14 && (row.owner == nil || m.view.kind == viewAll || m.view.kind == viewSearch)
		if room > 0 && show && (index == 0 || row.section != m.rows[index-1].section) &&
			!(index == first && height == 2 && index == m.cursor && m.rowDisclosed(row)) {
			if room > 1 && index != first && m.height >= 24 {
				y++
			}
			heading = y
			y++
		}
		rows = append(rows, tablePlacement{index: index, line: y, heading: heading})
		y++
	}
	return rows
}

// Column extents belong to the current inventory tree. A terminal resize
// changes which columns fit, not these maximum cell widths.
type columnExtent struct{ name, group, profile int }

func (m *model) measureExtent() columnExtent {
	var extent columnExtent
	for _, peer := range m.peers {
		// Every agent profile counts, so the lane keeps its width as agents come
		// and go. An agent's profile always has a provider; a plain one never shows.
		for _, profile := range peer.Profiles {
			if profile.Provider != "" {
				extent.profile = max(extent.profile, ansi.StringWidth(identity.Configured(profile.Provider, profile.Label).Mark()))
			}
		}
		for _, session := range peer.Sessions {
			extent.profile = max(extent.profile, ansi.StringWidth(m.rowIdentity(peer.Row(session)).Mark()))
			node := m.tree[session.Ref.SessionRef()]
			extent.name = max(extent.name, node.depth*2+ansi.StringWidth(displaytext.SingleLine(node.name())))
			width := ansi.StringWidth(displaytext.SingleLine(fleetview.GroupHeading(session.Group)))
			extent.group = max(extent.group, width)
		}
	}
	return extent
}

func (m *model) fitColumns(room int) tableColumns {
	target := min(m.extent.name, 40)
	columns := tableColumns{width: [columnCount]int{
		groupColumn: min(m.extent.group, 16), profileColumn: min(m.extent.profile, 16),
		selectionColumn: 20, placeColumn: 24,
	}}
	// While a tab exists, its column, a blank and a digit, follows the names.
	// Its cells come out of their room before a lane is admitted.
	digits := 0
	if m.tabbed() {
		digits = 2
		room = max(0, room-digits)
	}

	first := profileColumn
	if m.view.kind == viewNeedsInput {
		first = groupColumn
	}
	used := 0
	for column := first; column < columnCount; column++ {
		// A lane with nothing to show would only take its gap from the names.
		if columns.width[column] == 0 {
			continue
		}
		keep := min(target, 32)
		if column == placeColumn {
			keep = target
		}
		if room-used-2-columns.width[column] < keep {
			break
		}
		columns.start[column] = used + 2
		used += 2 + columns.width[column]
	}
	columns.name = max(0, room)
	if used > 0 {
		columns.name = min(target, room-used)
	} else if digits > 0 {
		// With no lane the digits follow the longest name, not the line's end.
		columns.name = min(m.extent.name, room)
	}
	for column, start := range columns.start {
		if start != 0 {
			columns.start[column] = rowNameStart + columns.name + digits + start
		}
	}
	if start := columns.start[placeColumn]; start != 0 {
		columns.width[placeColumn] = rowNameStart + digits + room - start
	}
	return columns
}

func (m *model) rowCells(row fleetclient.Row) [selectionColumn]string {
	var cells [selectionColumn]string
	if !m.rowAttachable(row) {
		return cells
	}
	cells[groupColumn] = displaytext.SingleLine(fleetview.GroupHeading(row.Session.Group))
	cells[profileColumn] = m.rowIdentity(row).Mark()
	return cells
}

// rowIdentity is the agent the row's lane, caption and search name. A row
// without an agent, or whose host has not answered, has none.
func (m *model) rowIdentity(row fleetclient.Row) identity.Identity {
	agent := row.Current().Agent
	if agent == nil || !m.rowAttachable(row) {
		return identity.Identity{}
	}
	return identity.Agent(agent.Provider, agent.Profile, agent.Label)
}

func fitSelection(selection sessionselection.Selection, width int) string {
	model, effort := selection.Model(), selection.Effort()
	if effort == "" {
		return ansi.Truncate(model, width, "…")
	}
	const separator = " · "
	room := width - ansi.StringWidth(separator) - ansi.StringWidth(effort)
	if model != "" && room > 0 {
		short := ansi.Truncate(model, room, "…")
		if short != "" && (short != "…" || short == model) {
			return short + separator + effort
		}
	}
	return ansi.Truncate("effort "+effort, width, "…")
}

// place returns a host prefix only when the work runs off this machine. An
// unresolved context has neither a host nor a directory.
func (m *model) place(row fleetclient.Row) (host, directory string) {
	current := row.Current()
	if current.Kind == "remoteUnknown" {
		return "", ""
	}
	if current.Machine != m.client.Self() {
		// For local work, directory prefixes use the first enrollment label.
		if current.Kind == "local" {
			if index := m.peerIndex(row.Machine); index >= 0 {
				current.Label = m.peers[index].Label
			}
		}
		host = ansi.Truncate(displaytext.SingleLine(current.Label), 12, "…") + ":"
	}
	if current.CWD == "" {
		return host, unknownPath
	}
	cwd := strings.TrimRight(displaytext.SingleLine(current.CWD), "/")
	return host, cwd[strings.LastIndex(cwd, "/")+1:] + "/"
}

// fitPlace keeps the host and the directory's tail, or drops the place when
// there is no room for both.
func fitPlace(host, directory string, width int) string {
	if directory == "" {
		directory = unknownPlace
	}
	if ansi.StringWidth(host+directory) <= width {
		return host + directory
	}
	room := width - ansi.StringWidth(host) - 1
	if room < 1 {
		return ""
	}
	return host + "…" + tail(directory, room)
}

// tail drops whole graphemes from the head until what remains fits.
func tail(text string, cells int) string {
	for remove := ansi.StringWidth(text) - cells; remove > 0; {
		cluster, width := ansi.FirstGraphemeCluster(text, ansi.GraphemeWidth)
		text = text[len(cluster):]
		remove -= width
	}
	return text
}

func (node *treeNode) name() string {
	name := node.row.Session.Name
	if node.childDecisions > 0 {
		name += " · child needs input"
	}
	if node.row.Session.Parent != nil && (node.parent == nil || node.parent.row.Machine != node.row.Machine) {
		name += " · " + node.row.Label
	}
	if node.context != "" {
		name += " · " + node.context
	}
	return name
}

func cutName(name, mode string, room int) string {
	if ansi.StringWidth(name) <= room {
		return name
	}
	if mode == "automatic" || room < 3 {
		return ansi.Truncate(name, room, "…")
	}
	return ansi.Truncate(name, room/2, "") + "…" + tail(name, (room-1)/2)
}

func (m *model) tableLines(f frame) []line {
	lines := make([]line, f.body+f.shelf)
	if m.width == 0 {
		return lines
	}
	if m.width >= 4 {
		for i := range lines {
			lines[i] = line{{text: " "}}
		}
	}
	showNames := m.width >= 8
	for _, placement := range f.rows {
		index := placement.index
		entry := m.rows[index]
		if placement.heading >= 0 {
			title := line{{text: " "}, {text: ansi.Truncate(displaytext.SingleLine(entry.section), f.width, "…"), role: quietRole, bold: true}}
			if entry.owner != nil && (m.view.kind == viewAll || m.view.kind == viewSearch) {
				node := m.tree[entry.owner.Session.Ref.SessionRef()]
				title[1:].mark(pointerTarget{kind: pointerChoose, view: selectedView{kind: viewGroup, label: node.heading}})
			}
			lines[placement.heading] = title
		}
		if entry.key.kind != browserSession {
			width, tab := f.rowWidth, 0
			if entry.key.kind == browserRaw && width >= 8 {
				tab = m.tabNumber(entry.key)
				if tab != 0 {
					width -= 2
				}
			}
			l := m.browserEntryLine(entry, index == m.cursor, width)
			if tab != 0 {
				l = append(l, span{text: strings.Repeat(" ", max(1, f.rowWidth-1-l.width())) + strconv.Itoa(tab), role: quietRole})
			}
			lines[placement.line] = l
			continue
		}
		row := *entry.owner
		ref := row.Session.Ref.SessionRef()
		node := m.tree[ref]
		selected := index == m.cursor && !m.fold.savedConversationPicker() && m.fold.kind != foldUsageHistory
		sign := m.rowSign(row)
		if entry.attention.id != "" {
			sign = signSpan(api.SignRequest)
			sign.pointer = &pointerControl{target: pointerTarget{kind: pointerNeedsInput, browser: entry.attention}, cells: 1}
		}
		if m.width == 1 {
			lines[placement.line] = line{sign}
			continue
		}
		lip := span{text: " "}
		if selected {
			lip = span{text: "▌", role: goldRole}
			if m.keysOwner() == keysTenant {
				lip = span{text: "▏", role: quietRole}
			}
		}
		finished := line{lip, sign}
		indent := min(node.depth*2, max(0, f.columns.name-1))
		if showNames {
			finished = append(finished, span{text: strings.Repeat(" ", 1+indent)})
		}
		if m.width >= 3 {
			finished = append(finished, span{text: " ", role: mutedRole})
			if entry.hasChildren {
				arrow := finished[len(finished)-1:]
				arrow[0].text = "▸"
				if m.rowDisclosed(entry) {
					arrow[0].text = "▾"
				}
				arrow.mark(pointerTarget{kind: pointerDisclose, browser: entry.key})
			}
		}
		if showNames {
			room := f.columns.name - indent
			title := cutName(displaytext.SingleLine(node.name()), row.Session.NameMode, room)
			const detached = " · detached"
			if row.Session.Detached && room >= ansi.StringWidth(detached)+3 {
				title = cutName(displaytext.SingleLine(row.Session.Name), row.Session.NameMode, room-ansi.StringWidth(detached)) + detached
			}
			const pending = " · child needs input"
			if entry.attention.id != "" && room >= ansi.StringWidth(pending)+3 {
				title = cutName(displaytext.SingleLine(row.Session.Name), row.Session.NameMode, room-ansi.StringWidth(pending)) + pending
			}
			name := span{
				text: title,
				role: inkRole,
				bold: selected || node.queueRank >= 0,
			}
			if !m.rowAttachable(row) {
				name.role = quietRole
			}
			finished = append(finished, name)
			finished[len(finished)-1:].mark(pointerTarget{kind: pointerAttach, browser: entry.key})
			used := rowNameStart + indent + ansi.StringWidth(name.text)
			if number := m.tabNumber(entry.key); number != 0 {
				digit := rowNameStart + f.columns.name + 1
				finished = append(finished, span{text: strings.Repeat(" ", max(0, digit-used))}, span{text: strconv.Itoa(number), role: quietRole})
				used = digit + 1
			}
			cells := m.rowCells(row)
			for column, start := range f.columns.start {
				if start == 0 {
					continue
				}
				var text string
				width := f.columns.width[column]
				switch column {
				case placeColumn:
					host, directory := m.place(row)
					text = fitPlace(host, directory, width)
				case selectionColumn:
					if row.Available && row.Session.Connection == nil {
						text = fitSelection(row.Session.Selection, width)
					}
				default:
					text = ansi.Truncate(cells[column], width, "…")
				}
				if text != "" {
					finished = append(finished, span{text: strings.Repeat(" ", max(0, start-used))}, span{text: text, role: quietRole})
					used = start + ansi.StringWidth(text)
				}
			}
		}
		if shown := m.shown(); !shown.ref.IsZero() && !(selected && m.guest) && row.Session.Ref.SessionEqual(shown.ref) {
			role := quietRole
			if m.keysOwner() == keysTenant {
				role = goldRole
			}
			finished = append(finished, span{text: strings.Repeat(" ", max(0, f.rowWidth-1-finished.width()))}, span{text: "▐", role: role})
		}
		if selected && m.width >= 4 {
			finished = finished.filled(m.ground.raise, f.rowWidth)
		}
		lines[placement.line] = finished
	}
	return lines
}

func (m *model) tableCaption(entry *browserRow, f frame, listDrawn bool, room int) line {
	if entry == nil {
		return nil
	}
	if entry.key.kind != browserSession {
		if entry.detail == "" {
			return nil
		}
		return line{{text: ansi.Truncate(displaytext.SingleLine(entry.detail), room, "…"), role: quietRole}}
	}
	row := entry.owner
	captionRow := *row
	if native := captionRow.Session.TerminalStatus.Native; native != nil {
		detail := *native
		detail.Model, detail.Effort = "", ""
		captionRow.Session.TerminalStatus.Native = &detail
	}
	view := m.statusView(captionRow)
	name := displaytext.SingleLine(row.Session.Name)
	caption := line{
		{text: name},
		{text: " on " + displaytext.SingleLine(row.Label)},
		{text: "   "},
		{text: displaytext.SingleLine(view.Label), role: signSpan(view.Sign).role, italic: !m.rowAttachable(*row)},
	}
	if listDrawn && m.guest {
		note := "left the queue"
		switch m.view.kind {
		case viewGroup:
			note = "left this group"
		case viewSearch:
			note = "no longer matches"
		}
		caption = append(caption, span{text: " · " + note, role: mutedRole, italic: true})
	}
	if detail := displaytext.SingleLine(view.Detail); detail != "" {
		caption = append(caption, span{text: " · " + detail, role: mutedRole})
	}

	statusEnd := len(caption)
	if words := m.rowIdentity(*row).Words(); words != "" {
		caption = append(caption, span{text: "   " + words, role: quietRole})
	}
	target, _ := row.Session.ManagedLiveTarget()
	if binding, managed := target.Binding.(api.ManagedBinding); managed && binding.Account.SubscriberUnverified() {
		caption = append(caption, span{text: "   subscriber unverified", role: mutedRole})
	}
	node := m.tree[row.Session.Ref.SessionRef()]
	if node.context != "" {
		caption = append(caption, span{text: "   " + node.context, role: quietRole})
	}
	if m.view.kind == viewGroup && len(node.children) > node.visibleChildren {
		caption = append(caption, span{text: "   children in all", role: quietRole})
	}
	if m.view.kind == viewAll && node.parent != nil && node.heading != row.Session.Group {
		caption = append(caption, span{text: "   group: " + displaytext.SingleLine(fleetview.GroupHeading(row.Session.Group)), role: quietRole})
	}
	contextEnd := len(caption)
	if group := m.rowCells(*row)[groupColumn]; m.view.kind == viewNeedsInput && f.columns.start[groupColumn] == 0 && group != "" && group != "—" {
		caption = append(caption, span{text: "   " + group, role: quietRole})
	}
	placeAt := -1
	var host, directory string
	prefix := "   "
	if f.columns.start[placeColumn] == 0 {
		host, directory = m.place(*row)
		if directory != "" {
			prefix += "in "
		}
		placeAt = len(caption)
		place := host + directory
		if directory == "" {
			place = unknownPlace
		}
		caption = append(caption, span{text: prefix + place, role: quietRole})
	}
	if listDrawn && len(f.rows)-f.shelf < f.live {
		caption = append(caption, span{text: fmt.Sprintf("   %d of %d", m.cursor+1, f.live), role: quietRole})
	}

	// The least important facts are at the tail. Shorten place once before
	// giving up the fact, retaining the host and at least 12 cells with "in ".
	width := caption.width()
	for width > room && len(caption) > contextEnd {
		last := len(caption) - 1
		width -= ansi.StringWidth(caption[last].text)
		if last == placeAt && room-width-3 >= 12 {
			if place := fitPlace(host, directory, room-width-len(prefix)); place != "" {
				caption[last].text = prefix + place
				return caption
			}
		}
		caption = caption[:last]
	}
	if width <= room {
		return caption
	}
	width -= ansi.StringWidth(caption[1].text)
	caption[1].text = ""
	if width <= room {
		return caption
	}
	if nameRoom := room - width + ansi.StringWidth(name); nameRoom >= 4 {
		caption[0].text = ansi.Truncate(name, nameRoom, "…")
		return caption
	}
	// Once fewer than four cells remain for the name, preserve the status.
	width -= ansi.StringWidth(caption[0].text) + ansi.StringWidth(caption[2].text)
	caption[0].text, caption[2].text = "", ""
	for width > room && len(caption) > statusEnd {
		last := len(caption) - 1
		width -= ansi.StringWidth(caption[last].text)
		caption = caption[:last]
	}
	if width <= room {
		return caption
	}

	status := caption[3:]
	for i := range status {
		if width := ansi.StringWidth(status[i].text); width <= room {
			room -= width
			continue
		}
		status[i].text = ansi.Truncate(status[i].text, room, "…")
		return status[:i+1]
	}
	return status
}
