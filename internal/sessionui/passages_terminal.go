package sessionui

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

type shellChoice struct {
	label  string
	target fleetclient.RawTerminalTarget
}

// The drawer reads an owned pane's grid. Its pane generation selects the
// grid, and the matching lifecycle binding selects the terminal transport.
func drawerTarget(session fleetclient.Session, pane api.RawPane) (fleetclient.RawTerminalTarget, bool) {
	pinned := session.RawTerminal(pane)
	for _, bound := range session.LiveTargets {
		if target, ok := fleetclient.RawTerminalForLive(bound); ok && target.Generation != "" && target.RefersTo(pinned) {
			return target, true
		}
	}
	return fleetclient.RawTerminalTarget{}, false
}

type shellViewport struct {
	wraps               []bool
	drawer              *passageTerminal
	rows                []string
	x, top, room, width int
}

type reviewedShellResult struct {
	note   string
	key    api.OperationKey
	choice *shellChoice
	forget func()
}

type passageTerminal struct {
	shellResult       *reviewedShellResult
	servers           []api.TerminalListener
	project           *projectActionMenu
	wraps, frozenWrap []bool
	selection         reading
	painted           shellViewport
	ctx               context.Context
	cancel            context.CancelFunc
	origin            api.ReviewConversation
	epoch             string
	choices           []shellChoice
	choice            shellChoice
	row               int
	stage             *compositor.ShellDrawer
	mode              string
	frame             []string
	frozen            []string
	anchor            int
	revision          int64
	editor            string
	draft             []api.ReviewSegment
}

// Each result belongs to one drawer visit. A delayed frame cannot be adopted
// by a reopened drawer or change the snapshot a user is selecting from.
type passageTerminalEvent struct {
	shellResult       *reviewedShellResult
	shellAck          func()
	listenerOperation statusOperation
	servers           *api.TerminalListeners
	project           *api.ProjectActions
	projectError      string
	projectSaveFailed bool
	view              *passageView
	drawer            *passageTerminal
	stage             *compositor.ShellDrawer
	choices           []shellChoice
	created           *shellChoice
	frame             api.TerminalGrid
	err               error
}

func (p *passageView) openHostTerminal() tea.Cmd {
	p.browser.status.begin()
	if p.latest.Conversation == nil || p.latest.Target == nil || !p.workCurrent || p.child != nil || p.note {
		p.fail("open a live main conversation to choose its host terminal")
		return nil
	}
	d := p.newTerminalDrawer()
	return func() tea.Msg {
		event := passageTerminalEvent{view: p, drawer: d}
		result := p.client.InventoryMachine(d.ctx, p.ref.Machine)
		if !result.OK {
			event.err = result.Error
			return event
		}
		peer := result.Value.(fleetclient.Peer)
		for _, session := range peer.Sessions {
			for _, pane := range session.RawPanes {
				if session.Agent != nil && session.Ref.SessionEqual(p.ref) && pane.PaneID == p.ref.PaneID {
					continue
				}
				if target, ok := drawerTarget(session, pane); ok {
					event.choices = append(event.choices, shellChoice{fmt.Sprintf("%s · %s · %s", session.Name, pane.PaneID, pane.CWD), target})
				}
			}
		}
		return event
	}
}

func (p *passageView) newTerminalDrawer() *passageTerminal {
	ctx, cancel := context.WithCancel(p.ctx)
	d := &passageTerminal{ctx: ctx, cancel: cancel, origin: *p.latest.Conversation, epoch: p.latest.Epoch, mode: "loading", anchor: -1}
	p.terminalDrawer = d
	p.sendAfterEdit = nil

	return d
}

func (p *passageView) closeHostTerminal() {
	if d := p.terminalDrawer; d != nil {
		d.cancel()
		if d.stage != nil {
			d.stage.Close()
		}
		p.terminalDrawer = nil
	}
}

func (p *passageView) shellDimensions() (int, int) {
	return max(20, min(1024, p.width/2-2)), max(5, min(512, p.height-3))
}

func (p *passageView) visitShell(choice shellChoice) tea.Cmd {
	if choice.target.Live == nil || choice.target.Generation == "" {
		p.fail("selected shell has no live pane binding · reopen host terminal")
		return nil
	}
	if v := p.visit; v != nil {
		address := choice.target.Live.Address
		if p.closedVisit() || address.Host != v.Target.Address.Host || address.Enrollment != v.Target.Address.Enrollment || choice.target.Store != "" && choice.target.Store != v.Store {
			p.fail("selected shell changed · reopen host terminal")
			return nil
		}
		if !v.IsCurrent() {
			if p.browser.retainedAuthority(address.Host) == nil {
				p.fail("waiting for a fresh session list")
				return nil
			}
			choice.target.Store = v.Store
		}
	}
	d := p.terminalDrawer
	width, height := p.shellDimensions()
	stage, err := compositor.OpenShellDrawer(d.ctx, p.stateDir, choice.target.Encode(), width, height)
	if err != nil {
		p.fail(err.Error())
		d.mode = "choose"
		return nil
	}
	d.stage, d.choice, d.mode = stage, choice, "starting"

	return p.nextShellFrame()
}

func (p *passageView) nextShellFrame() tea.Cmd {
	d := p.terminalDrawer
	stage, target := d.stage, d.choice.target
	return func() tea.Msg {
		event := passageTerminalEvent{view: p, drawer: d, stage: stage}
		if event.err = stage.WaitOutput(d.ctx); event.err == nil {
			event.frame, event.err = p.client.ShellGrid(d.ctx, target)
		}
		return event
	}
}

func (p *passageView) receiveTerminal(event passageTerminalEvent) tea.Cmd {
	d := p.terminalDrawer
	if d == nil || d != event.drawer || event.stage != nil && event.stage != d.stage {
		return nil
	}
	if event.shellResult != nil {
		d.shellResult, d.mode = event.shellResult, "reviewed-result"
		return nil
	}
	if event.shellAck != nil {
		event.shellAck()
	}
	if event.project != nil || event.projectError != "" {
		if d.mode != "project-wait" || d.project == nil {
			return nil
		}
		d.mode = "project"
		if event.project != nil {
			d.project.view = *event.project
			d.project.selected = min(d.project.selected, max(0, len(event.project.Actions)+len(event.project.Available)-1))
		}
		d.project.problem = event.projectError
		if event.projectSaveFailed {
			d.mode = "project-edit"
		}
		if event.created != nil {
			return p.visitShell(*event.created)
		}
		return nil
	}
	if event.servers != nil {
		d.servers = event.servers.Rows
		d.row = 0
		d.mode = "listeners"
		if event.err != nil {
			p.browser.status.finish(event.listenerOperation, statusFailure{"listener request unconfirmed · refresh on the local host"})
		} else {
			p.browser.status.finish(event.listenerOperation, nil)
		}
		return nil
	}
	if event.err != nil {
		p.fail("host terminal unavailable · " + displaytext.SingleLine(event.err.Error()))
		p.closeHostTerminal()
		return nil
	}
	if d.mode == "loading" || d.mode == "running-command" {
		if event.created != nil {
			return p.visitShell(*event.created)
		}
		d.choices, d.mode = event.choices, "choose"
		return nil
	}
	d.frame, d.wraps = event.frame.Rows, event.frame.Wrapped
	if d.mode == "starting" {
		d.mode = "live"
	}
	return p.nextShellFrame()
}

func (p *passageView) terminalKey(key tea.KeyPressMsg) tea.Cmd {
	d := p.terminalDrawer
	k := key.String()
	if k == "esc" && d.mode == "running-command" {
		p.fail("select the same offer to check its command receipt")
		p.closeHostTerminal()
		return nil
	}
	if strings.HasPrefix(d.mode, "project") {
		return p.projectActionKey(key)
	}
	switch d.mode {
	case "reviewed-result":
		switch k {
		case "esc":
			p.closeHostTerminal()
		case "enter":
			if d.shellResult.choice != nil {
				return p.visitShell(*d.shellResult.choice)
			}
		case "n":
			d.shellResult.forget()
			p.closeHostTerminal()
			p.fail("receipt dismissed · select the offer again only to start a new run")
		}
	case "loading", "starting":
		if k == "esc" {
			p.closeHostTerminal()
		}
	case "choose":
		switch k {
		case "a":
			return p.requestProjectAction("inspect", api.ProjectAction{})
		case "esc":
			p.closeHostTerminal()
		case "down":
			d.row = min(len(d.choices), d.row+1)
		case "up":
			d.row = max(0, d.row-1)
		case "enter":
			if d.row < len(d.choices) {
				return p.visitShell(d.choices[d.row])
			}
			source := p.live
			d.mode = "loading"
			return func() tea.Msg {
				event := passageTerminalEvent{view: p, drawer: d}
				res := p.client.Execute(d.ctx, fleetclient.Request{Operation: "shell", Ref: p.ref, ShellSource: source})
				if !res.OK {
					event.err = res.Error
					return event
				}
				row := res.Value.(fleetclient.ObservedSession).Session
				if len(row.RawPanes) != 1 {
					event.err = fmt.Errorf("shell created · reopen the list to choose its pane")
					return event
				}
				target, ok := drawerTarget(row, row.RawPanes[0])
				if !ok {
					event.err = fmt.Errorf("shell created · its live pane binding is unavailable")
					return event
				}
				event.created = &shellChoice{row.Name + " · " + target.PaneID, target}
				return event
			}
		}
	case "listeners", "listener-confirm", "listener-wait":
		return p.listenerKey(k)
	case "actions":
		switch k {
		case "l":
			return p.requestListeners("")
		case "s":
			// Freeze exactly the screen shown in the drawer, including its
			// whitespace. Subsequent shell output never extends the range.
			d.frozen, d.frozenWrap = d.frame, d.wraps
			for len(d.frozen) > 0 && d.frozen[len(d.frozen)-1] == "" {
				d.frozen = d.frozen[:len(d.frozen)-1]
			}
			if len(d.frozen) == 0 {
				p.fail("no terminal output to select")
				return nil
			}
			d.row = len(d.frozen) - 1
			d.anchor = -1
			p.freezeShellEditor(d)
			d.mode = "select"
		case "g":
			_ = d.stage.Key("C-g", "")
			d.mode = "live"
		case "x":
			p.closeHostTerminal()
		case "esc", "i", "ctrl+g":
			d.mode = "live"
		}
	case "drag", "picked":
		switch k {
		case "esc":
			d.mode = "live"
		case "enter":
			if d.mode == "picked" {
				return p.attachTerminalSelection()
			}
		}
	case "select":
		switch k {
		case "up":
			d.row = max(0, d.row-1)
		case "down":
			d.row = min(len(d.frozen)-1, d.row+1)
		case "home":
			d.row = 0
		case "end":
			d.row = len(d.frozen) - 1
		case "space", " ":
			d.anchor = d.row
		case "esc":
			d.mode = "live"

		case "enter":
			return p.attachTerminalSelection()
		}
	case "live":
		if k == "ctrl+g" {
			d.mode = "actions"
			return nil
		}
		named, text := shellKey(key)
		if named != "" || text != "" {
			if err := d.stage.Key(named, text); err != nil {
				p.fail("shell input unavailable")
			}
		}
	}
	return nil
}

func shellKey(key tea.KeyPressMsg) (string, string) {
	if key.Text != "" && key.Mod&(tea.ModCtrl|tea.ModAlt|tea.ModSuper) == 0 {
		return "", key.Text
	}
	name := map[rune]string{tea.KeyEnter: "Enter", tea.KeyTab: "Tab", tea.KeyEscape: "Escape", tea.KeyBackspace: "BSpace", tea.KeyDelete: "DC", tea.KeyUp: "Up", tea.KeyDown: "Down", tea.KeyLeft: "Left", tea.KeyRight: "Right", tea.KeyHome: "Home", tea.KeyEnd: "End", tea.KeyPgUp: "PageUp", tea.KeyPgDown: "PageDown", tea.KeySpace: "Space"}[key.Code]
	if key.Code >= tea.KeyF1 && key.Code <= tea.KeyF12 {
		name = fmt.Sprintf("F%d", key.Code-tea.KeyF1+1)
	}
	if key.Mod&tea.ModCtrl != 0 && key.Code >= '[' && key.Code <= '_' {
		return "", string(rune(key.Code & 31))
	}
	if name == "" {
		if key.Code < 33 || key.Code > 126 || !unicode.IsLetter(key.Code) && !unicode.IsDigit(key.Code) {
			return "", ""
		}
		name = string(key.Code)
	}
	if key.Mod&tea.ModShift != 0 {
		name = "S-" + name
	}
	if key.Mod&tea.ModAlt != 0 {
		name = "M-" + name
	}
	if key.Mod&tea.ModCtrl != 0 {
		name = "C-" + name
	}
	return name, ""
}

func (p *passageView) attachTerminalSelection() tea.Cmd {
	d := p.terminalDrawer
	if d.mode == "select" && d.anchor < 0 {
		p.fail("press space on the first line, then enter to attach")
		return nil
	}
	if !p.workCurrent || p.latest.Conversation == nil || *p.latest.Conversation != d.origin || p.latest.Epoch != d.epoch || p.localUnavailable || p.note || p.child != nil || p.editorPending() || p.local.Edit != nil || p.local.Delivery != nil || p.local.WaitRevision != 0 || p.sending || p.local.Conflict || p.local.ID != d.editor || p.local.Revision != d.revision || !slices.EqualFunc(d.draft, p.local.Draft, textedit.SameSegment) {
		p.fail("draft or conversation changed · review it before attaching")
		return nil
	}
	var first, last bookPos
	if d.mode == "picked" {
		first, last = d.selection.sorted()
	} else {
		lo, hi := min(d.anchor, d.row), max(d.anchor, d.row)
		first, last = bookPos{lo, 0}, bookPos{hi, len(d.frozen[hi])}
	}
	offset := func(pos bookPos) int {
		n := pos.offset
		for i, row := range d.frozen[:pos.block] {
			n += len(row)
			if !d.frozenWrap[i] {
				n++
			}
		}
		return n
	}
	var logical strings.Builder
	for i, row := range d.frozen {
		if i > 0 && !d.frozenWrap[i-1] {
			logical.WriteByte('\n')
		}
		logical.WriteString(row)
	}
	window := logical.String()
	start, end := offset(first), offset(last)
	selected := window[start:end]
	if strings.TrimSpace(selected) == "" || len(selected) > api.ReviewTextLimit {
		p.fail("select a nonempty excerpt of at most 32 kib")
		return nil
	}
	prefix := window[:end]
	target := d.choice.target
	citation := api.ReviewCitation{ID: newUUID(), Text: selected, Route: target.SessionRef(), Parts: []api.ReviewAnchor{{Source: api.ReviewSource{Kind: "terminal", PaneID: target.PaneID, Scope: target.Generation}, StartByte: end - len(selected), EndByte: end, PrefixDigest: fmt.Sprintf("%x", sha256.Sum256([]byte(prefix)))}}}
	caret := p.local.Caret
	left, right := textedit.SplitSegments(p.local.Draft, caret)
	chip := api.ReviewSegment{Citation: &citation}
	if _, err := review.RenderSegments(append(append(left, chip), right...)); err != nil {
		p.fail("excerpt and draft exceed the composer limit or contain unsupported text · select less")
		return nil
	}
	p.focus = passageEditor
	cmd := p.changeEditor(caret, caret, []api.ReviewSegment{chip})
	if cmd != nil {
		p.closeHostTerminal()
	}
	return cmd
}

func (p *passageView) freezeShellEditor(d *passageTerminal) {
	d.editor, d.revision, d.draft = p.local.ID, p.local.Revision, slices.Clone(p.local.Draft)
}

func (p *passageView) shellPointer(msg tea.MouseMsg, shown shellViewport) {
	d := p.terminalDrawer
	if shown.drawer != d || len(shown.rows) == 0 {
		return
	}
	mouse := msg.Mouse()
	y := mouse.Y - 3
	switch msg.(type) {
	case tea.MouseClickMsg:
		if d.mode != "live" || mouse.Button != tea.MouseLeft || y < 0 || y >= shown.room || y+shown.top >= len(shown.rows) || mouse.X < shown.x || mouse.X >= shown.x+shown.width {
			return
		}
		d.frozen, d.frozenWrap = shown.rows, shown.wraps
		blocks := make([]api.ReviewBlock, len(d.frozen))
		for i, row := range d.frozen {
			blocks[i].VisibleText = row
		}
		d.selection = reading{page: api.ReviewPage{Blocks: blocks}, cells: make([]cellIndex, len(blocks))}
		p.freezeShellEditor(d)
		d.mode = "drag"
	case tea.MouseMotionMsg, tea.MouseReleaseMsg:
		if d.mode != "drag" {
			return
		}
	default:
		return
	}
	row := min(len(d.frozen)-1, shown.top+min(shown.room-1, max(0, y)))
	column := min(shown.width, max(0, mouse.X-shown.x))
	pos := d.selection.atX(blockSpan{row, 0, len(d.frozen[row])}, column)
	if _, ok := msg.(tea.MouseClickMsg); ok {
		d.selection.anchor = pos
	}
	d.selection.caret = pos
	if _, ok := msg.(tea.MouseReleaseMsg); ok {
		d.mode = "picked"
	}
}

func (p *passageView) paintTerminal(place func(int, int, int, string), x, width int) {
	d := p.terminalDrawer
	write := func(y int, s string) { place(x, y, width, displaytext.SingleLine(s)) }
	draw := func(content pageContent, cursor, top int) {
		for y, row := range pageFrame(content, cursor, top, width, p.height) {
			if len(row) != 0 {
				place(x, y, width, p.ground.renderLine(row))
			}
		}
	}
	switch d.mode {
	case "project-wait":
		draw(pageContent{title: "project actions", empty: "waiting for host"}, 0, 0)
	case "project-edit":
		p.paintProjectEdit(write, x, width)
	case "project":
		menu := d.project
		page, keys := menu.page(width)
		room := max(1, p.height-page.body())
		offset := min(menu.scroll, max(0, len(page.more[menu.selected])+1-room))
		draw(page, menu.selected, pageTop(page, page.lineAt(menu.selected)+offset, room))
		p.keysPaint.words = keys
		if len(page.more[menu.selected])+1 > room {
			p.keysPaint.words += " · pgup/pgdn read"
		}
	case "reviewed-result":
		result := d.shellResult
		page := pageContent{title: "shell result", rows: pageTextRows([]string{displaytext.SingleLine(result.note), result.key.String()})}
		draw(page, 0, 0)
		hint := "n dismiss receipt for a new run · esc keep receipt"
		if result.choice != nil {
			hint = "enter inspect shell · " + hint
		}
		p.keysPaint.words = hint
	case "running-command":
		draw(pageContent{title: "host terminal", empty: "running selected command…"}, 0, 0)
	case "loading", "starting":
		draw(pageContent{title: "host terminal", empty: "opening host terminal…"}, 0, 0)
	case "listener-confirm":
		write(0, "host terminal")
		write(1, "local listeners · "+d.choice.label)
		row := d.servers[d.row]
		write(3, row.Command)
		write(4, listenerAddress(row))
		p.keysPaint.words = "y stop · n cancel"
	case "listeners", "listener-wait":
		page := p.listenersPage()
		at, top := pagePosition(page, d.row, 0, p.height-pageBody)
		draw(page, at, top)
		if d.mode == "listeners" {
			p.keysPaint.words = "↑↓ choose · enter review stop · r refresh · esc back"
		}
	case "choose":
		page := pageContent{title: "host terminal"}
		for _, choice := range d.choices {
			page.rows = append(page.rows, line{{text: displaytext.SingleLine(choice.label)}})
		}
		page.rows = append(page.rows, line{{text: "new shell here"}})
		at, top := pagePosition(page, d.row, 0, p.height-pageBody)
		draw(page, at, top)
		p.keysPaint.words = "↑↓ choose · enter open · a project actions · esc back"
	default:
		write(0, "host terminal")
		write(1, d.choice.label)
		rows, wraps := d.frame, d.wraps
		if d.mode == "select" || d.mode == "picked" || d.mode == "drag" {
			rows, wraps = d.frozen, d.frozenWrap
		}
		room := max(1, p.height-3)
		top := max(0, len(rows)-room)
		if d.mode == "select" {
			top = min(top, max(0, d.row-room/2))
		}
		d.painted = shellViewport{drawer: d, rows: rows, wraps: wraps, x: x, top: top, room: room, width: width}
		for i := top; i < min(len(rows), top+room); i++ {
			prefix := ""
			if d.mode == "select" {
				prefix = "  "
				if i == d.row {
					prefix = "› "
				} else if d.anchor >= 0 && i >= min(d.row, d.anchor) && i <= max(d.row, d.anchor) {
					prefix = "│ "
				}
			}
			if d.mode == "drag" || d.mode == "picked" {
				lo, hi := d.selection.sorted()
				if i >= lo.block && i <= hi.block {
					a, b := 0, len(rows[i])
					if i == lo.block {
						a = lo.offset
					}
					if i == hi.block {
						b = hi.offset
					}
					raw := rows[i]
					selection := []span{
						{text: displaytext.SingleLine(raw[:a])},
						{text: displaytext.SingleLine(raw[a:b]), inverse: true},
						{text: displaytext.SingleLine(raw[b:])},
					}
					place(x, 3+i-top, width, p.ground.renderLine(selection))
					continue
				}
			}
			write(3+i-top, prefix+rows[i])
		}
		hint := "shell input · drag to select · ctrl+g actions"
		if d.mode == "drag" || d.mode == "picked" {
			hint = "enter attach selection · esc cancel"
		}
		if d.mode == "actions" {
			write(2, "l local listeners")
			hint = "s select excerpt · i input · x detach · g sends ctrl+g"
		}
		if d.mode == "select" {
			hint = "↑↓ line · space anchor · enter attach · esc cancel"
		}
		p.keysPaint.words = hint
	}
}
