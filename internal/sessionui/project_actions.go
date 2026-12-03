package sessionui

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type projectActionMenu struct {
	view             api.ProjectActions
	selected, scroll int
	draft            api.ProjectAction
	previous         *api.ProjectAction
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
			ev.projectError = res.Error.Message
			if ev.projectError == "" {
				ev.projectError = res.Error.Code
			}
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
						if pane.Generation == view.Run.ID {
							ev.created = &shellChoice{view.Run.Name + " · " + pane.PaneID, session.RawTerminal(pane)}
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
		switch k {
		case "esc":
			d.mode = "project"
			return nil
		case "tab":
			menu.field = (menu.field + 1) % 6
		case "shift+tab":
			menu.field = (menu.field + 5) % 6
		case "ctrl+s":
			return p.requestProjectAction("save", menu.draft)
		default:
			if menu.field < 2 {
				target := &menu.draft.Name
				if menu.field == 1 {
					target = &menu.draft.Command
				}
				switch {
				case k == "backspace":
					r := []rune(*target)
					if len(r) > 0 {
						*target = string(r[:len(r)-1])
					}
				case menu.field == 1 && k == "enter":
					*target += "\n"
				case key.Text != "":
					*target += key.Text
				}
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
	case "pgdown":
		menu.scroll++
	case "pgup":
		menu.scroll = max(0, menu.scroll-1)
	case "ctrl+r":
		return p.requestProjectAction("inspect", row)
	case "n":
		menu.draft = api.ProjectAction{Async: true}
		menu.previous = nil
		menu.field = 0
		d.mode = "project-edit"
	case "e":
		if active {
			menu.draft = row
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

func (p *passageView) paintProjectActions(line func(int, string), width int) {
	d := p.terminalDrawer
	menu := d.project
	line(1, "project actions")
	if d.mode == "project-wait" {
		line(3, "waiting for host")
		return
	}
	line(2, menu.view.Project)
	line(3, menu.problem)
	if d.mode == "project-edit" {
		labels := []string{"name", "command", "on worktree create", "async setup", "on settle", "stop on settle"}
		values := []string{menu.draft.Name, strconv.QuoteToASCII(menu.draft.Command)}
		for _, v := range []bool{menu.draft.RunOnWorktreeCreate, menu.draft.Async, menu.draft.RunOnSettle, menu.draft.StopOnSettle} {
			values = append(values, strconv.FormatBool(v))
		}
		for i, label := range labels {
			prefix := "  "
			if i == menu.field {
				prefix = "› "
			}
			line(4+i, prefix+label+" · "+values[i])
		}
		line(p.height-2, "tab field · space toggle · ctrl+s save · esc back")
		return
	}
	if menu.problem == "" && menu.view.Problem != "" {
		line(3, menu.view.Problem)
	}
	row, active := menu.choice()
	if row.ID != "" {
		group := "repository · import to activate"
		if active {
			group = "active"
		}
		line(4, fmt.Sprintf("%d/%d · %s · %s", menu.selected+1, len(menu.view.Actions)+len(menu.view.Available), row.Name, group))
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
		line(5, strings.Join(flags, " · "))
		quoted := strconv.QuoteToASCII(row.Command)
		chunks := slices.Collect(slices.Chunk([]byte(quoted), max(1, width-1)))
		room := max(1, p.height-11)
		top := min(menu.scroll, max(0, len(chunks)-room))
		for i := top; i < min(len(chunks), top+room); i++ {
			line(7+i-top, string(chunks[i]))
		}
	} else {
		line(4, "no project actions")
	}
	line(p.height-3, "↑↓ choose · pgup/pgdn read command · n new")
	if active {
		line(p.height-2, "enter run · e edit · x remove · esc back")
	} else {
		line(p.height-2, "i import shown action · esc back")
	}
}
