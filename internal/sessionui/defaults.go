package sessionui

import (
	"cmp"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview/identity"
)

type defaultField uint8

const (
	defaultProfile defaultField = iota
	defaultModel
	defaultEffort
	defaultPermission
	defaultSuggestions
	defaultCompaction
)

type defaultLine struct {
	field     defaultField
	project   bool
	compactor api.NewThreadSelection // nonzero only for a Claude account row
	label     string
	value     string
}

type defaultsPlace struct {
	host                  api.HostIdentity
	route, label, project string
	settings              *api.NewThreadDefaults
	profiles              []api.Profile
	busy                  bool
	problem               string
}

func (m *model) openDefaults() tea.Cmd {
	machine := m.client.DefaultMachine()
	var cwd string
	if entry := m.selectedEntry(); entry != nil && entry.owner != nil &&
		(entry.key.kind == browserSession || entry.key.kind == browserRaw) {
		row := entry.owner
		machine = fleetclient.Machine{Handle: row.Machine, Label: row.Label}
		cwd = row.Session.CWD
		if !row.Available || row.Session.Connection != nil || cwd == "" {
			m.fail("selected project unavailable · nothing was sent")
			return nil
		}
	}
	d := &defaultsPlace{label: cmp.Or(machine.Label, machine.Handle), project: cwd}
	if at := m.peerIndex(machine.Handle); at >= 0 {
		peer := &m.peers[at]
		if peer.LifecycleAuthority != nil && peer.OK && at < len(m.inventoryLanes) && m.inventoryLanes[at] != nil {
			d.host = peer.LifecycleAuthority.HostIdentity
			d.route = m.inventoryLanes[at].route
		}
	}
	p := &page{place: d}
	cmd := m.openPage(p)
	if m.page() != p {
		return cmd
	}
	return tea.Batch(cmd, d.load(m, p))
}

func (d *defaultsPlace) peer(m *model) *fleetclient.Peer {
	if i := m.peerIndex(d.host.Host); i >= 0 {
		p := &m.peers[i]
		if p.OK && p.LifecycleAuthority != nil && p.LifecycleAuthority.HostIdentity == d.host &&
			d.route != "" && m.client.CurrentRoute(p.Machine) == d.route {
			return p
		}
	}
	return nil
}

type defaultsRead struct {
	owner    *page
	settings api.NewThreadDefaults
	err      error
}

func (d *defaultsPlace) load(m *model, p *page) tea.Cmd {
	d.settings, d.problem = nil, ""
	if d.peer(m) == nil {
		d.problem = "machine unavailable · reopen defaults"
		return nil
	}
	d.busy = true
	client, ctx, host, route, cwd := m.client, m.ctx, d.host, d.route, d.project
	return func() tea.Msg {
		settings, err := client.ReadNewThreadDefaults(ctx, host, route, cwd)
		return defaultsRead{p, settings, err}
	}
}

func (m *model) settleDefaults(msg defaultsRead) {
	p := msg.owner
	if m.page() != p {
		return
	}
	d := p.place.(*defaultsPlace)
	d.busy = false
	peer := d.peer(m)
	switch {
	case peer == nil:
		d.problem = "machine changed · reopen defaults"
	case msg.err != nil:
		d.problem = "defaults unavailable · " + reviewError(msg.err)
	case !api.ValidSHA256(msg.settings.DefaultsRevision):
		d.problem = "defaults unavailable · invalid record"
	default:
		d.settings = &msg.settings
		d.profiles = peer.Profiles
		p.move(m, 0)
	}
}

func (d *defaultsPlace) rows() []defaultLine {
	if d.settings == nil {
		return nil
	}
	var rows []defaultLine
	for _, project := range []bool{false, true} {
		prefs := d.settings.Environment
		scope := "machine"
		if project {
			if d.project == "" {
				continue
			}
			prefs, scope = d.settings.Project, "project"
		}
		var sel api.NewThreadSelection
		profile := "inherit"
		if prefs.Selection != nil {
			sel = *prefs.Selection
			profile = identity.ProfileIdentity(d.profiles, sel.Provider, sel.Profile).Mark()
			if !slices.ContainsFunc(d.profiles, func(p api.Profile) bool { return p.Key == sel.Profile && p.AccountScope == sel.Account }) {
				profile += " · unavailable"
			}
		}
		rows = append(rows,
			defaultLine{field: defaultProfile, project: project, label: scope + " profile", value: profile},
			defaultLine{field: defaultModel, project: project, label: scope + " model", value: cmp.Or(sel.Model, "provider default")},
			defaultLine{field: defaultEffort, project: project, label: scope + " effort", value: cmp.Or(sel.Effort, "provider default")},
			defaultLine{field: defaultPermission, project: project, label: scope + " permission", value: cmp.Or(prefs.Permission, "inherit")},
		)
		if !project {
			value := "off"
			if prefs.PromptSuggestionsEnabled != nil && *prefs.PromptSuggestionsEnabled {
				value = "on"
			}
			rows = append(rows, defaultLine{field: defaultSuggestions, label: "suggest next prompt", value: value})
		}
	}
	if d.settings.SupportsClaudeCompactionWindow {
		for _, p := range d.profiles {
			if p.Provider == "Claude" && p.Supports(api.LaunchManaged) && api.ValidSHA256(p.AccountScope) {
				rows = append(rows, defaultLine{field: defaultCompaction,
					compactor: api.NewThreadSelection{Profile: p.Key, Account: p.AccountScope, Provider: p.Provider},
					label:     identity.Configured(p.Provider, p.Label).Mark() + " compaction window",
					value:     "new conversations",
				})
			}
		}
	}
	return rows
}

func (d *defaultsPlace) content() pageContent {
	c := pageContent{title: "defaults · " + barValue(d.label), empty: d.problem}
	if d.busy && d.settings == nil {
		c.empty = "reading defaults…"
	}
	for _, row := range d.rows() {
		c.rows = append(c.rows, line{{text: barValue(row.label)}, {text: " · " + barValue(row.value), role: quietRole}})
	}
	return c
}

func (d *defaultsPlace) keys(_ *model, p *page) []key {
	if d.busy {
		return nil
	}
	keys := []key{{keys: []string{"ctrl+r"}, show: "ctrl-r", label: "reload", keepsResult: true,
		act: func(m *model) tea.Cmd { return d.load(m, p) }}}
	if rows := d.rows(); p.cursor < len(rows) {
		row := rows[p.cursor]
		keys = append(keys, key{keys: []string{"enter", "shift+enter"}, show: "enter", label: "edit", rank: 1,
			act: func(m *model) tea.Cmd { return d.askEdit(m, p, row) }})
	}
	return keys
}

func defaultsProfileKey(profile, account string) string { return profile + " " + account }

func (d *defaultsPlace) askEdit(m *model, p *page, row defaultLine) tea.Cmd {
	if d.peer(m) == nil {
		m.fail("machine changed · reopen defaults")
		return nil
	}
	if row.field == defaultCompaction {
		return d.askCompaction(m, p, row)
	}
	before, cwd := d.settings.Environment, ""
	if row.project {
		before, cwd = d.settings.Project, d.project
	}
	slot := &slot{label: row.label}
	var selected string
	switch row.field {
	case defaultProfile:
		selected = "inherit"
		if a := before.Selection; a != nil {
			selected = defaultsProfileKey(a.Profile, a.Account)
		}
	case defaultPermission:
		selected = cmp.Or(before.Permission, "inherit")
	case defaultSuggestions:
		selected = row.value
	case defaultModel, defaultEffort:
		slot.kind, slot.placeholder = textSlot, "provider default"
		if a := before.Selection; a != nil {
			slot.text = a.Model
			if row.field == defaultEffort {
				slot.text = a.Effort
			}
		}
		slot.caret = utf8.RuneCountInString(slot.text)
	}
	slot.selected.key = selected
	q := &question{verb: "save", slot: slot}
	subject := d.label
	if cwd != "" {
		subject += " · " + cwd
	}
	q.check = func(m *model) barFacts {
		facts := barFacts{subject: subject}
		peer := d.peer(m)
		if peer == nil {
			facts.why = "machine changed · reopen defaults"
			return facts
		}
		prefs, options, refusal := row.amend(before, slot, peer.Profiles)
		facts.options, facts.why = options, refusal
		if row.field == defaultProfile && before.Selection != nil &&
			!reflect.DeepEqual(before.Selection, prefs.Selection) &&
			(before.Selection.Model != "" || before.Selection.Effort != "") {
			facts.note = "changing profile clears model and effort"
			facts.evidence = []string{facts.note}
		}
		return facts
	}
	q.perform = func(m *model) tea.Cmd {
		// No optimistic update or second write. The server owns persistence.
		peer := d.peer(m)
		if peer == nil {
			m.fail("machine changed · reopen defaults")
			return nil
		}
		prefs, _, why := row.amend(before, slot, peer.Profiles)
		if why != "" || reflect.DeepEqual(before, prefs) {
			return nil
		}
		d.busy = true
		op := m.status.beginWork("saving " + row.label + "…")
		client, ctx, host, route := m.client, m.ctx, d.host, d.route
		return func() tea.Msg {
			err := client.SetNewThreadDefaults(ctx, host, route, cwd, prefs)
			return defaultsSaved{owner: p, op: op, label: row.label, err: err}
		}
	}
	m.ask(q)
	return nil
}

func (row defaultLine) amend(prefs api.NewThreadPreferences, s *slot, profiles []api.Profile) (api.NewThreadPreferences, []barOption, string) {
	var options []barOption
	switch row.field {
	case defaultProfile:
		options = []barOption{{key: "inherit", label: "inherit"}}
		for _, p := range profiles {
			if p.Provider == "" || !p.Supports(api.LaunchManaged) || !api.ValidSHA256(p.AccountScope) {
				continue
			}
			k := defaultsProfileKey(p.Key, p.AccountScope)
			options = append(options, barOption{key: k, label: identity.Configured(p.Provider, p.Label).Mark()})
			if k == s.selected.key && (prefs.Selection == nil || prefs.Selection.Profile != p.Key ||
				prefs.Selection.Account != p.AccountScope || prefs.Selection.Provider != p.Provider) {
				prefs.Selection = &api.NewThreadSelection{Profile: p.Key, Provider: p.Provider, Account: p.AccountScope}
			}
		}
		if s.selected.key == "inherit" {
			prefs.Selection = nil
		}
	case defaultPermission:
		options = []barOption{{key: "inherit", label: "inherit"}}
		for _, value := range api.PermissionLabels {
			options = append(options, barOption{key: value, label: value})
		}
		prefs.Permission = s.selected.key
		if prefs.Permission == "inherit" {
			prefs.Permission = ""
		}
	case defaultSuggestions:
		options = []barOption{{key: "off", label: "off"}, {key: "on", label: "on"}}
		enabled := s.selected.key == "on"
		prefs.PromptSuggestionsEnabled = &enabled
	case defaultModel, defaultEffort:
		if prefs.Selection == nil {
			return prefs, nil, "choose a profile for this scope first"
		}
		a := *prefs.Selection
		if row.field == defaultModel {
			a.Model = s.text
		} else {
			a.Effort = s.text
		}
		if len(a.Model) > 255 || len(a.Effort) > 64 || !utf8.ValidString(s.text) || strings.TrimSpace(s.text) != s.text || strings.ContainsFunc(s.text, displaytext.IsControl) {
			return prefs, nil, "enter a valid provider option or clear the field"
		}
		prefs.Selection = &a
	}
	if options != nil && s.index(options) < 0 {
		return prefs, options, "choose an available value"
	}
	if a := prefs.Selection; a != nil && !slices.ContainsFunc(profiles, func(p api.Profile) bool {
		return p.Key == a.Profile && p.Provider == a.Provider && p.AccountScope == a.Account && p.Supports(api.LaunchManaged)
	}) {
		return prefs, options, "reselect the changed profile for this scope first"
	}
	return prefs, options, ""
}

type defaultsSaved struct {
	owner *page
	op    statusOperation
	label string
	err   error
	// Compaction is a separate revisioned owner and needs no defaults reload.
	compaction bool
}

func (m *model) settleDefaultsSave(msg defaultsSaved) tea.Cmd {
	if msg.err != nil {
		why := reviewError(msg.err)
		if f, ok := errors.AsType[*fleetclient.Failure](msg.err); ok && f.Dispatch == "unknown" {
			why = "write unconfirmed · reload before trying again"
		}
		m.status.finish(msg.op, statusFailure{msg.label + " · " + why})
	} else {
		m.status.finish(msg.op, statusReceipt{msg.label + " saved"})
	}
	p := msg.owner
	if m.page() != p {
		return nil
	}
	d := p.place.(*defaultsPlace)
	d.busy = false
	if msg.compaction {
		return nil
	}
	if msg.err != nil {
		d.settings, d.problem = nil, "defaults not refreshed · ctrl-r reloads"
		return nil
	}
	return d.load(m, p)
}

type compactionEdit struct {
	question *question
	owner    *page
	label    string
	read     *compactionRead
}

type compactionRead struct {
	edit   *compactionEdit
	window api.ClaudeCompactionWindow
	err    error
}

func (m *model) settleCompaction(msg compactionRead) {
	e := msg.edit
	if m.bar != e.question || m.page() != e.owner {
		return
	}
	e.read = &msg
	if msg.err == nil {
		s := &slot{kind: textSlot, label: e.label, placeholder: "profile default"}
		if n := msg.window.AutoCompactWindow; n != nil {
			s.text = strconv.Itoa(*n)
			s.caret = len(s.text)
		}
		e.question.slot = s
	}
}

func (d *defaultsPlace) askCompaction(m *model, p *page, row defaultLine) tea.Cmd {
	sel := row.compactor
	q := &question{verb: "save"}
	e := &compactionEdit{question: q, owner: p, label: row.label}
	q.check = func(m *model) barFacts {
		facts := barFacts{subject: d.label, note: "new conversations only · blank uses profile default"}
		peer := d.peer(m)
		switch {
		case peer == nil || !slices.ContainsFunc(peer.Profiles, func(p api.Profile) bool {
			return p.Provider == "Claude" && p.Key == sel.Profile && p.AccountScope == sel.Account && p.Supports(api.LaunchManaged)
		}):
			facts.why = "claude account changed · reopen defaults"
		case e.read == nil:
			facts.why = "checking compaction window"
			facts.note = facts.why
		case e.read.err != nil:
			facts.why = reviewError(e.read.err)
		default:
			_, facts.why = compactionValue(q.slot.text)
		}
		return facts
	}
	q.perform = func(m *model) tea.Cmd {
		value, why := compactionValue(q.slot.text)
		if why != "" || reflect.DeepEqual(value, e.read.window.AutoCompactWindow) {
			return nil
		}
		edit := api.ClaudeCompactionEdit{Profile: sel.Profile, Account: sel.Account,
			ExpectedRevision: e.read.window.Revision, AutoCompactWindow: value}
		op := m.status.beginWork("saving compaction window…")
		d.busy = true
		ctx, client, host, route := m.ctx, m.client, d.host, d.route
		return func() tea.Msg {
			window, err := client.SetClaudeCompaction(ctx, host, route, edit)
			if err == nil && (!compactionMatches(window, sel) || !reflect.DeepEqual(window.AutoCompactWindow, value)) {
				err = errors.New("compaction reply did not confirm the selected value")
			}
			return defaultsSaved{owner: p, op: op, label: row.label, err: err, compaction: true}
		}
	}
	ctx, client, host, route := m.ctx, m.client, d.host, d.route
	m.ask(q)
	return func() tea.Msg {
		window, err := client.ReadClaudeCompaction(ctx, host, route, sel.Profile, sel.Account)
		if err == nil && !compactionMatches(window, sel) {
			err = errors.New("compaction reply did not identify the selected account")
		}
		return compactionRead{edit: e, window: window, err: err}
	}
}

func compactionMatches(w api.ClaudeCompactionWindow, sel api.NewThreadSelection) bool {
	return w.Account == sel.Account && w.Profile == sel.Profile && w.Revision >= 0 &&
		(w.AutoCompactWindow == nil || api.ValidClaudeCompactionWindow(*w.AutoCompactWindow))
}

func compactionValue(text string) (*int, string) {
	if text == "" {
		return nil, ""
	}
	v, err := strconv.Atoi(text)
	if err != nil || strings.Trim(text, "0123456789") != "" || !api.ValidClaudeCompactionWindow(v) {
		return nil, "enter 100,000–1,000,000 using digits, or leave blank"
	}
	return &v, ""
}
