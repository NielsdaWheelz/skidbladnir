package sessionui

import (
	"path"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

var createSlots = [...]formField{formProfile, formInterface, formMachine, formDirectory, formGroup, formParent, formName, formPaths, formTrust}
var createLabels = [formFieldCount]string{
	formProfile: "profile", formInterface: "interface", formMachine: "machine",
	formDirectory: "directory", formGroup: "group", formParent: "parent",
	formName: "name", formPaths: "dirs", formTrust: "trust",
}

func (d *createDraft) settled(m *model) (createForm, string) {
	w := m.createWorld()
	f := d.createForm
	if f.text != "" {
		if _, ok := f.chosen(w, f.candidates(w)); !ok {
			return f, f.choiceProblem()
		}
	}
	return f.leave(w, f.focus), ""
}

func (d *createDraft) facts(m *model, q *question) barFacts {
	if d.setup != nil {
		return barFacts{subject: "· checking session setup…", why: "checking session setup"}
	}
	if d.target == nil {
		return barFacts{note: d.refusal, why: d.refusal}
	}
	w := m.createWorld()
	f, choiceProblem := d.settled(m)
	// Context omits the active slot and yields to the proof on the trust slot.
	var context []string
	if d.focus != formTrust {
		for _, field := range []formField{formProfile, formInterface, formMachine, formDirectory, formGroup} {
			if field == d.focus || !f.fieldPresent(w, field) || field == formGroup && f.group.IsUnassigned() {
				continue
			}
			part := f.current(w, field).label
			switch field {
			case formMachine:
				part = "on " + part
			case formDirectory:
				part = "in " + part
			case formGroup:
				part = "group " + part
			}
			context = append(context, part)
		}
	}
	if d.focus != formTrust && d.needsApproval() {
		context = append(context, "trust needed")
	}
	facts := barFacts{subject: strings.Join(context, " · "), grant: d.id}
	if d.focus == formTrust {
		d.trustFacts(q, &facts)
	} else {
		q.slot = &slot{label: createLabels[d.focus], steps: true}
		s := q.slot
		if d.focus == formPaths && d.isWorktree() {
			s.label = "repos"
		}
		s.input = d.editorField()
		if d.textField() {
			s.kind = textSlot
			if d.focus == formDirectory || d.focus == formGroup {
				s.placeholder = d.current(w, d.focus).label
			}
			if d.focus == formDirectory {
				s.hints = []key{{show: "ctrl+t", label: "worktrees"}}
			}
			if d.focus == formPaths {
				s.hints = []key{{show: "ctrl+l", label: "keep path"}}
				if len(d.activePaths().kept) != 0 {
					facts.note = strings.Join(d.activePaths().kept, " · ")
					s.hints = append(s.hints, key{show: "ctrl+x", label: "drop last"})
				}
			}
		}
		if choices := d.candidates(w); len(choices) != 0 {
			chosen, _ := d.chosen(w, choices)
			for i, c := range choices {
				o := barOption{key: strconv.Itoa(i), label: c.label, refusal: c.reason}
				if c.key == chosen.key {
					s.selected = o
				}
				facts.options = append(facts.options, o)
			}
		}
	}
	_, why, field := d.request(m, f)
	switch {
	case choiceProblem != "":
		field, why = d.focus, choiceProblem
	case why != "":
	case f.machine.Handle != d.machine.Handle:
		why, field = "tab to select this machine", formMachine
	case d.reviewedHost(m) == nil:
		why, field = "host state unavailable · select the machine again", formMachine
	case m.launches == nil:
		why = "checking saved launches · try again when ready"
	default:
		why, field = d.trustRefusal(m, f)
	}
	d.refusalField = field
	facts.why = why
	if why != "" && facts.note == "" && len(facts.evidence) == 0 {
		facts.note = why
	}
	if d.refusal != "" && facts.note == "" && len(facts.evidence) == 0 {
		facts.note = d.refusal
	}
	return facts
}

func (d *createDraft) textField() bool {
	switch d.focus {
	case formDirectory, formGroup, formName, formPaths:
		return true
	}
	return false
}

func (d *createDraft) fieldText() string {
	switch d.focus {
	case formName:
		return d.name
	case formPaths:
		return d.activePaths().pending
	}
	return d.text
}

func (d *createDraft) activeEditor() **field {
	if d.focus == formPaths && d.isWorktree() {
		return &d.repoEditor
	}
	return &d.editors[d.focus]
}

func (d *createDraft) editorField() *field {
	editor, value := d.activeEditor(), d.fieldText()
	if *editor == nil || (*editor).text() != value {
		*editor = newBarField(value)
	}
	return *editor
}

func (d *createDraft) edit(m *model, q *question, message tea.Msg) tea.Cmd {
	if d.setup != nil || d.target == nil {
		return nil
	}
	w := m.createWorld()
	var key string
	if press, ok := message.(tea.KeyPressMsg); ok {
		key = press.String()
	}
	switch key {
	case "tab", "shift+tab":
		m.fieldDrag = nil
		m.selectField(nil)
		m.clearDirectorySearchCommand()
		d.apply(m, d.leave(w, d.focus))
		at := slices.Index(createSlots[:], d.focus)
		step := 1
		if key == "shift+tab" {
			step = -1
		}
		for {
			at = (at + step + len(createSlots)) % len(createSlots)
			field := createSlots[at]
			if d.fieldPresent(w, field) || field == formTrust && d.needsApproval() {
				d.focusField(field)
				return nil
			}
		}
	case "ctrl+t":
		if d.focus == formDirectory {
			m.clearDirectorySearchCommand()
			return m.openWorktrees(q)
		}
	case "ctrl+l":
		if d.focus == formPaths {
			paths := d.activePaths()
			if paths.canKeep() {
				paths.kept = append(paths.kept, path.Clean(paths.pending))
				paths.pending = ""
				*d.activeEditor() = nil
			}
			return nil
		}
	case "ctrl+x":
		if d.focus == formPaths {
			paths := d.activePaths()
			if len(paths.kept) != 0 {
				paths.kept = paths.kept[:len(paths.kept)-1]
			}
			return nil
		}
	case "left", "right":
		if d.focus == formTrust {
			if key == "left" {
				d.trust.choice = "no"
			} else {
				d.trust.choice = "yes"
			}
			return nil
		}
		if !d.textField() {
			d.choose(m, key == "left")
			return nil
		}
	case "up", "down":
		if d.focus < formName && d.textField() {
			d.choose(m, key == "up")
			return nil
		}
	}
	if d.focus == formTrust {
		return nil
	}
	f := d.editorField()
	input := f.edit(message)
	command := m.fieldEffect(f, input)
	if !input.changed {
		return command
	}
	m.clearDirectorySearchCommand()
	next, search := d.typed(m.createWorld(), f.text())
	d.apply(m, next)
	if search {
		return tea.Batch(command, d.searchDirectory(m))
	}
	return command
}

func (d *createDraft) choose(m *model, previous bool) {
	w := m.createWorld()
	f := d.createForm
	choices := slices.DeleteFunc(f.candidates(w), func(c formCandidate) bool { return c.reason != "" })
	if len(choices) == 0 {
		return
	}
	chosen, _ := f.chosen(w, choices)
	at := slices.IndexFunc(choices, func(c formCandidate) bool { return c.key == chosen.key })
	if previous {
		if at < 0 {
			at = 0
		}
		at--
	} else {
		at++
	}
	m.clearDirectorySearchCommand()
	f = f.pickValue(w, f.focus, choices[(at+len(choices))%len(choices)].key)
	f.text, f.pick.choice, f.search = "", nil, searchIdle{}
	if f.focus == formMachine && d.machine == f.machine {
		d.pinHost(m)
	}
	d.apply(m, f)
	*d.activeEditor() = nil
}

func (m *model) requestRowLaunch(row fleetclient.Row) tea.Cmd {
	s := row.Session
	if target, ok := s.ManagedLiveTarget(); ok {
		return m.requestLaunch(nil, target, true, false)
	}
	for _, target := range s.LiveTargets {
		if raw, ok := fleetclient.RawTerminalForLive(target); ok &&
			raw.Reference.Target() == s.Ref.Reference.Target() &&
			(s.Open.Generation == "" || raw.Generation == s.Open.Generation) {
			return m.requestLaunch(nil, target, true, false)
		}
	}
	m.fail("setup unavailable")
	return nil
}

type createSetup struct {
	target api.LiveTarget
}

type createSetupRead struct {
	q      *question
	result api.NativeLaunchSetup
	err    error
}

func (m *model) requestLaunch(origin navBinding, target api.LiveTarget, clone, drawer bool) tea.Cmd {
	if m.busy || m.bar != nil {
		return nil
	}
	if !clone {
		m.openNewDraft(false, origin)
		return nil
	}
	seed, why := m.launchSeed(target, drawer, origin)
	if why != "" {
		m.fail(why)
		return nil
	}
	m.createRecall = readCreateRecall(m.createRecallPath())
	if _, native := target.BindingTarget(); !native {
		f, why := m.setCreateCWD(seed, seed.checkout().path)
		if why != "" {
			m.fail(why)
			return nil
		}
		m.openDraft(&createDraft{createForm: f}, origin)
		return nil
	}
	q := m.openDraft(&createDraft{createForm: seed, setup: &createSetup{target: target}}, origin)
	ctx, client := m.ctx, m.client
	return func() tea.Msg {
		result, err := client.NativeLaunchSetup(ctx, target)
		return createSetupRead{q, result, err}
	}
}

func (m *model) settleCreateSetup(msg createSetupRead) tea.Cmd {
	q := msg.q
	if m.bar != q || q.create.setup == nil {
		return nil
	}
	d := q.create
	target := d.setup.target
	d.setup = nil
	if msg.err != nil || msg.result.Target != target {
		d.createForm, d.refusal = createForm{}, "setup unavailable"
		return nil
	}
	d.createForm, d.refusal = m.nativeCreateSeed(d.createForm, msg.result)
	return nil
}

func (m *model) nativeCreateStroke(event compositor.NavEvent) tea.Cmd {
	if v := m.takeNativePrefix(event); v != nil && m.bar == nil {
		var target api.LiveTarget
		if v.live != nil {
			target = *v.live
		}
		command := m.requestLaunch(navNative{v}, target, event.Key == compositor.NavCloneKey, false)
		if m.bar != nil {
			return tea.Batch(command, m.takeBarStage(event, v.id))
		}
	}
	if m.navRoute != nil {
		m.endPaneRoute(compositor.NavResume)
	} else {
		m.nav = nil
		m.replyPane(event, compositor.NavResume)
	}
	return nil
}

func (m *model) openCreatedSession(index int, origin navBinding, value fleetclient.ObservedSession) tea.Cmd {
	if !m.standalone {
		if origin != nil {
			m.nav = &paneSelection{origin: origin}
		}
		cmd := m.adoptCreated(index, value)
		if o := m.navOpening; o != nil {
			if _, managed := o.destination.(paneManagedOpening); managed && o.input == nil {
				return tea.Batch(cmd, m.holdOpeningInput(o))
			}
		}
		return cmd
	}
	if len(value.Session.LiveTargets) != 1 || !value.Session.LiveTargets[0].Valid() {
		m.fail("session created · exact target unavailable")
		return m.closeHome(origin)
	}
	t := m.inputTTY
	if err := m.releaseInput(); err != nil {
		t.err = err
		return tea.Quit
	}
	parked, err := t.reviewInput.Park(t.ctx, t.input, nil)
	if err != nil {
		t.err = err
		return tea.Quit
	}
	if parked.Blurred {
		if err := t.resumeParkedInput(false); err != nil {
			t.err = err
			return tea.Quit
		}
		m.fail("session created · open it from sessions")
		return m.closeHome(origin)
	}
	m.navOutput.preserveFocus.Store(true)
	m.directNext = value.Session.LiveTargets[0]
	return tea.Quit
}

// The place owns parking, not editing. Selection is the directory edit.
func (m *model) returnFromWorktrees(q *question, folder string) tea.Cmd {
	if q == nil {
		return nil
	}
	if q.origin != nil && !m.closeOriginCurrent(q.origin) {
		q.origin = nil
	}
	if folder != "" {
		d := q.create
		next := d.pickValue(m.createWorld(), formDirectory, textValue(folder))
		next.text, next.pick.choice, next.search = "", nil, searchIdle{}
		d.apply(m, next)
		*d.activeEditor() = nil
	}
	m.ask(q)
	if m.bar == q {
		m.selectField(q.create.editorField())
	}
	return nil
}
