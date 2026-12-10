package sessionui

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

type projectActionMenu struct {
	view             api.ProjectActions
	selected, scroll int
	draft            api.ProjectAction
	previous         *api.ProjectAction
	name, command    field
	field            int
	problem          string
}

func (menu *projectActionMenu) choice() (api.ProjectAction, bool) {
	if menu.selected < len(menu.view.Actions) {
		return menu.view.Actions[menu.selected], true
	}
	index := menu.selected - len(menu.view.Actions)
	if index < len(menu.view.Available) {
		return menu.view.Available[index], false
	}
	return api.ProjectAction{}, false
}

func (p *passageView) requestProjectAction(op string, row api.ProjectAction) tea.Cmd {
	d := p.terminalDrawer
	if d.project == nil {
		d.project = &projectActionMenu{}
	}
	m := d.project
	m.problem = ""
	req := api.ProjectActionRequest{Project: m.view.Project}
	if op != "inspect" {
		req.Action, _ = json.Marshal(row)
		if op == "save" && m.previous != nil {
			req.Previous, _ = json.Marshal(*m.previous)
		}
		if op == "run" {
			req.ID, req.CWD = api.NewUUID(), m.view.CWD
		}
	}
	d.mode = "project-wait"
	machine, thread := p.ref.Machine, d.origin.Thread
	return func() tea.Msg {
		ev := passageTerminalEvent{view: p, drawer: d}
		res := p.client.ProjectActions(d.ctx, machine, thread, op, req)
		if !res.OK {
			ev.projectError = reviewError(res.Error)
			ev.projectSaveFailed = op == "save"
			return ev
		}
		view := res.Value.(api.ProjectActions)
		ev.project = &view
		if view.Run == nil {
			return ev
		}
		// The outer tmux session appears before its raw PTY anchor is attached.
		deadline := time.Now().Add(4 * time.Second)
		for {
			inventory := p.client.InventoryMachine(d.ctx, machine)
			if inventory.OK {
				for _, session := range inventory.Value.(fleetclient.Peer).Sessions {
					for _, pane := range session.RawPanes {
						if pane.Generation != view.Run.ID {
							continue
						}
						if target, ok := drawerTarget(session, pane); ok {
							ev.created = &shellChoice{view.Run.Name + " · " + pane.PaneID, target}
							return ev
						}
					}
				}
			}
			if d.ctx.Err() != nil || time.Now().After(deadline) {
				ev.projectError = "run " + view.Run.ID + " · " + view.Run.State + " · reopen host terminal to inspect"
				return ev
			}
			time.Sleep(75 * time.Millisecond)
		}
	}
}

func (p *passageView) projectActionKey(key tea.KeyPressMsg) tea.Cmd {
	d := p.terminalDrawer
	menu := d.project
	k := key.String()
	switch d.mode {
	case "project-wait":
		return nil
	case "project-edit":
		var input *field
		switch menu.field {
		case 0:
			input = &menu.name
		case 1:
			input = &menu.command
		}
		switch k {
		case "esc":
			if input == nil || !input.collapse() {
				d.mode = "project"
			}
			return nil
		case "ctrl+c":
			if input != nil && input.clear() {
				p.browser.selectField(nil)
				p.receipt("cleared · cmd+z restores")
			} else if menu.name.text() != "" || menu.command.text() != "" {
				p.receipt("not closed · text remains")
			} else {
				d.mode = "project"
			}
			return nil
		case "tab":
			menu.field = (menu.field + 1) % 6
		case "shift+tab":
			menu.field = (menu.field + 5) % 6
		case "ctrl+s":
			draft := menu.draft
			draft.Name, draft.Command = menu.name.text(), menu.command.text()
			return p.requestProjectAction("save", draft)
		default:
			if input != nil {
				if menu.field == 1 && k == "enter" {
					input.paste("\n")
					return nil
				}
				return p.browser.fieldEffect(input, input.key(tea.Key(key)))
			} else if k == "space" || k == "enter" {
				flags := []*bool{&menu.draft.RunOnWorktreeCreate, &menu.draft.Async, &menu.draft.RunOnSettle, &menu.draft.StopOnSettle}
				flag := flags[menu.field-2]
				*flag = !*flag
			}
		}
		return nil
	}
	row, active := menu.choice()
	switch k {
	case "esc":
		d.mode = "choose"
		d.project = nil
	case "up":
		menu.selected = max(0, menu.selected-1)
		menu.scroll = 0
	case "down":
		menu.selected = min(menu.selected+1, max(0, len(menu.view.Actions)+len(menu.view.Available)-1))
		menu.scroll = 0
	case "pgup", "pgdown":
		page, _ := menu.page(p.width - p.textW - 1)
		room := max(1, p.height-page.body())
		last := max(0, len(page.more[menu.selected])+1-room)
		menu.scroll = min(max(0, min(menu.scroll, last)+pageReadStep(k, room)), last)
	case "ctrl+r":
		return p.requestProjectAction("inspect", row)
	case "n":
		menu.draft = api.ProjectAction{Async: true}
		menu.name, menu.command = readerQuery("", 0), newField("", textedit.Lines, nil)
		menu.previous = nil
		menu.field = 0
		d.mode = "project-edit"
	case "e":
		if active {
			menu.draft = row
			menu.name, menu.command = readerQuery(row.Name, 0), newField(row.Command, textedit.Lines, nil)
			menu.draft.Name, menu.draft.Command = "", ""
			menu.previous = &row
			menu.field = 0
			d.mode = "project-edit"
		}
	case "enter":
		if active {
			return p.requestProjectAction("run", row)
		}
	case "i":
		if !active && row.ID != "" {
			return p.requestProjectAction("import", row)
		}
	case "x":
		if active {
			return p.requestProjectAction("remove", row)
		}
	}
	return nil
}

func (p *passageView) paintProjectEdit(write func(int, string), x, width int) {
	menu := p.terminalDrawer.project
	write(0, "host terminal")
	write(1, "project actions")
	write(2, menu.view.Project)
	labels := []string{"name", "command", "on worktree create", "async setup", "on settle", "stop on settle"}
	flags := [...]bool{menu.draft.RunOnWorktreeCreate, menu.draft.Async, menu.draft.RunOnSettle, menu.draft.StopOnSettle}
	y := 4
	for i, label := range labels {
		prefix := "  "
		if i == menu.field {
			prefix = "› "
		}
		prefix += label + " · "
		switch i {
		case 0:
			p.paintStageField(write, x, y, width, prefix, &menu.name, 1, menu.field == i, func() bool { menu.field = i; return true })
			y++
		case 1:
			rows := min(4, max(1, p.height-y-7))
			p.paintStageField(write, x, y, width, prefix, &menu.command, rows, menu.field == i, func() bool { menu.field = i; return true })
			y += rows
		default:
			write(y, prefix+strconv.FormatBool(flags[i-2]))
			y++
		}
	}
	p.keysPaint.words = "tab field · space toggle · ctrl+s save · esc back"
}

func (menu *projectActionMenu) page(width int) (pageContent, string) {
	page := pageContent{title: "project actions", empty: "no project actions"}
	if menu.view.Project != "" {
		page.lead = line{{text: displaytext.SingleLine(menu.view.Project)}}
	}
	for _, row := range menu.view.Actions {
		page.rows = append(page.rows, line{{text: displaytext.SingleLine(row.Name) + " · active"}})
	}
	for _, row := range menu.view.Available {
		page.rows = append(page.rows, line{{text: displaytext.SingleLine(row.Name) + " · repository"}})
	}
	keys := "↑↓ choose · n new · esc back"
	row, active := menu.choice()
	if row.ID == "" {
		return page, keys
	}
	var flags []string
	if row.RunOnWorktreeCreate {
		flags = append(flags, "on create")
		if !row.Async {
			flags = append(flags, "wait for success")
		}
	}
	if row.RunOnSettle {
		flags = append(flags, "on settle")
	}
	if row.StopOnSettle {
		flags = append(flags, "stop on settle")
	}
	var details []line
	if len(flags) != 0 {
		details = append(details, line{{text: strings.Join(flags, " · ")}})
	}
	for chunk := range slices.Chunk([]byte(strconv.QuoteToASCII(row.Command)), max(1, width-2)) {
		details = append(details, line{{text: string(chunk)}})
	}
	page.more = map[int][]line{menu.selected: details}
	if active {
		keys = "enter run · e edit · x remove · esc back · ↑↓ choose · n new"
	} else {
		keys = "i import · esc back · ↑↓ choose · n new"
	}
	return page, keys
}
