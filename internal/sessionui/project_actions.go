package sessionui

import (
	"encoding/json"
	"path/filepath"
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
	form             *projectActionForm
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

func (p *passageView) requestProjectAction(op string, req api.ProjectActionRequest) tea.Cmd {
	d := p.terminalDrawer
	if d.project == nil {
		d.project = &projectActionMenu{}
	}
	m := d.project
	m.problem = ""
	d.mode = "project-wait"
	machine, thread := p.ref.Machine, d.origin.Thread
	return func() tea.Msg {
		ev := passageTerminalEvent{view: p, drawer: d}
		res := p.client.ProjectActions(d.ctx, machine, thread, op, req)
		if !res.OK {
			ev.projectError = reviewError(res.Error)
			return ev
		}
		view := res.Value.(api.ProjectActions)
		ev.project, ev.projectSaved = &view, op == "save"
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
	if d.mode != "project" {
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
		return p.requestProjectAction("inspect", api.ProjectActionRequest{})
	case "n":
		p.askProjectAction("save", api.ProjectAction{Async: true})
	case "e":
		if active {
			p.askProjectAction("save", row)
		}
	case "enter":
		if active {
			p.askProjectAction("run", row)
		}
	case "i":
		if !active && row.ID != "" {
			p.askProjectAction("import", row)
		}
	case "x":
		if active {
			p.askProjectAction("remove", row)
		}
	}
	return nil
}

type projectActionForm struct {
	initial api.ProjectAction
	fields  [6]*slot
}

func (p *passageView) askProjectAction(op string, initial api.ProjectAction) {
	d, target := p.terminalDrawer, p.latest.Target
	menu := d.project
	if target == nil || p.latest.Conversation == nil || *p.latest.Conversation != d.origin ||
		!p.workScope(*target, d.epoch) || !filepath.IsAbs(menu.view.Project) || !filepath.IsAbs(menu.view.CWD) {
		p.fail("project or conversation changed · inspect it again")
		return
	}
	writer, project, cwd := *target, menu.view.Project, menu.view.CWD
	setup, settle := projectHookOwners(menu.view.Actions)
	key := newUUID()
	var form *projectActionForm
	toggles := []barOption{{key: "no", label: "no"}, {key: "yes", label: "yes"}}
	q := &question{verb: op + " project action", destructive: op == "remove" || op == "run"}
	if op == "save" {
		if menu.form == nil || menu.form.initial != initial {
			name, command := newBarField(initial.Name), newBarField(initial.Command)
			command.mode = textedit.Lines
			for _, f := range []*field{name, command} {
				f.accept = func(value string) bool { return len(value) <= 4096 && api.ValidPromptString(value) }
			}
			toggle := func(label string, on bool) *slot {
				selected := toggles[0]
				if on {
					selected = toggles[1]
				}
				return &slot{kind: pickSlot, label: label, stepped: true, selected: selected}
			}
			menu.form = &projectActionForm{initial, [6]*slot{
				{kind: textSlot, label: "name", input: name, placeholder: "name"},
				{kind: textSlot, label: "command", input: command, placeholder: "shell command"},
				toggle("worktree setup", initial.RunOnWorktreeCreate), toggle("wait for setup", !initial.Async),
				toggle("run on settle", initial.RunOnSettle), toggle("stop on settle", initial.StopOnSettle),
			}}
		}
		form = menu.form
		q.slots = form.fields[:]
	}
	row := initial
	q.check = func(*model) barFacts {
		if p.terminalDrawer != d || d.mode != "project" || d.project != menu || menu.view.Project != project || menu.view.CWD != cwd ||
			p.latest.Conversation == nil || *p.latest.Conversation != d.origin || !p.workScope(writer, d.epoch) ||
			form != nil && menu.form != form {
			return barFacts{ended: statusFailure{"project or conversation changed · inspect it again"}}
		}
		if initial.ID != "" {
			selected, active := menu.choice()
			if selected != initial || active != (op != "import") {
				return barFacts{ended: statusFailure{"project action changed · choose it again"}}
			}
		}
		parts := []string{project}
		if op == "run" && cwd != project {
			parts = append(parts, "in "+cwd)
		}
		f := barFacts{grant: key}
		if form != nil {
			fields := form.fields
			on := func(i int) bool { return fields[i].selected.key == "yes" }
			row.Name, row.Command = strings.TrimSpace(fields[0].text()), strings.TrimSpace(fields[1].text())
			row.RunOnWorktreeCreate, row.Async, row.RunOnSettle, row.StopOnSettle = on(2), !on(3), on(4), on(5)
			switch {
			case row.Name == "":
				f.why, f.refusalSlot = "enter an action name", fields[0]
			case row.Command == "":
				f.why, f.refusalSlot = "enter a shell command", fields[1]
			case !row.RunOnWorktreeCreate && !row.Async:
				f.why, f.refusalSlot = "enable worktree setup before waiting for it", fields[2]
			}
			if q.slot.kind == pickSlot {
				f.options = toggles
			}
			if q.slot != fields[0] && row.Name != "" {
				parts = append(parts, "‹"+row.Name+"›")
			}
			if q.slot != fields[1] && row.Command != "" {
				parts = append(parts, "‹"+row.Command+"›")
			}
		} else {
			f.subject = "‹" + row.Name + "›"
			parts = append(parts, "‹"+row.Command+"›")
		}
		if op != "run" {
			hooks := projectHooks(row)
			if op == "save" || op == "import" {
				nowSetup, nowSettle := projectHookOwners(menu.view.Actions)
				if row.RunOnWorktreeCreate && (setup != nowSetup) || row.RunOnSettle && (settle != nowSettle) {
					return barFacts{ended: statusFailure{"project hook owner changed · inspect it again"}}
				}
				if row.RunOnWorktreeCreate && setup.ID != "" && setup.ID != initial.ID {
					hooks += " · replace setup ‹" + setup.Name + "›"
				}
				if row.RunOnSettle && settle.ID != "" && settle.ID != initial.ID {
					hooks += " · replace settle ‹" + settle.Name + "›"
				}
			}
			parts = append(parts, hooks)
		}
		f.evidence = []string{strings.Join(parts, " · ")}
		return f
	}
	q.perform = func(*model) tea.Cmd {
		req := api.ProjectActionRequest{Project: project}
		req.Action, _ = json.Marshal(row)
		if op == "run" {
			req.ID, req.CWD = key, cwd
		}
		if op == "save" && initial.ID != "" {
			req.Previous, _ = json.Marshal(initial)
		}
		if op == "save" || op == "import" {
			if row.RunOnWorktreeCreate {
				req.SetupOwner = &setup.ID
			}
			if row.RunOnSettle {
				req.SettleOwner = &settle.ID
			}
		}
		return p.requestProjectAction(op, req)
	}
	p.askInBar(q)
}

func projectHookOwners(rows []api.ProjectAction) (setup, settle api.ProjectAction) {
	for _, row := range rows {
		if row.RunOnWorktreeCreate {
			setup = row
		}
		if row.RunOnSettle {
			settle = row
		}
	}
	return
}

func projectHooks(row api.ProjectAction) string {
	var hooks []string
	if row.RunOnWorktreeCreate {
		mode := "async"
		if !row.Async {
			mode = "wait"
		}
		hooks = append(hooks, "setup "+mode)
	}
	if row.RunOnSettle {
		hooks = append(hooks, "run on settle")
	}
	if row.StopOnSettle {
		hooks = append(hooks, "stop on settle")
	}
	if len(hooks) == 0 {
		return "no hooks"
	}
	return strings.Join(hooks, " · ")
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
	details := []line{{{text: projectHooks(row)}}}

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
