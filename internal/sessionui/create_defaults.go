package sessionui

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type draftDefaults struct {
	host, cwd, profile string
	page               api.NewThreadDefaults
	problem, status    string
	editor             *newThreadEditor
}

type newThreadEditor struct {
	scope, field                                int
	profile, account, model, effort, permission string
	suggestedPrompts                            bool
	waiting                                     bool
	models                                      []string
	window                                      *compactionEditor
}

type compactionEditor struct {
	open, loading, reselect bool
	profile, account        string
	check                   bool
	text                    string
	saved                   *api.ClaudeCompactionWindow
}

type defaultsRead struct {
	owner       *draftDefaults
	page        api.NewThreadDefaults
	err         error
	saved       bool
	editor      *newThreadEditor
	models      []string
	forProfile  string
	window      *api.ClaudeCompactionWindow
	windowOwner *compactionEditor
}

func (m *model) newThreadCWD() string {
	if m.form.scratch {
		return ""
	}
	cwd, _, _ := parseDirectoryDraft(m.form.directory)
	return cwd
}

func (m *model) needsThreadDefaults() bool {
	launch := m.form.launch
	return launch.kind == fleetclient.LaunchAgent && m.form.retained == nil && m.form.agentLaunch == nil &&
		(launch.mode == api.LaunchManaged || launch.mode == "" && launch.profile == "")
}

func (m *model) loadNewThreadDefaults() tea.Cmd {
	if !m.needsThreadDefaults() {
		m.form.defaults = nil
		return nil
	}
	v := &draftDefaults{host: m.form.machine.Handle, cwd: m.newThreadCWD(), profile: m.form.launch.profile}
	m.form.defaults = v
	client, ctx := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		q := url.Values{"cwd": {v.cwd}, "profile": {v.profile}}
		msg := defaultsRead{owner: v}
		msg.err = client.Review(ctx, v.host, http.MethodGet, "/v1/new-thread-defaults?"+q.Encode(), nil, &msg.page)
		return msg
	}
}

func (m *model) defaultsCurrent() *draftDefaults {
	v := m.form.defaults
	if v == nil || v.host != m.form.machine.Handle || v.profile != m.form.launch.profile || v.cwd != m.newThreadCWD() {
		return nil
	}
	return v
}

func (m *model) refreshChangedDefaults() tea.Cmd {
	if m.needsThreadDefaults() && m.defaultsCurrent() == nil {
		return m.loadNewThreadDefaults()
	}
	return nil
}

func (m *model) resolvedDraftProfile() string {
	if m.form.launch.kind != fleetclient.LaunchAgent {
		return ""
	}
	if key := m.form.launch.profile; key != "" {
		return key
	}
	if v := m.defaultsCurrent(); v != nil && v.page.Effective.Selection != nil {
		return v.page.Effective.Selection.Profile
	}
	// A native-only machine has no managed new-thread preference.
	if peer := m.draftPeer(); peer != nil && !slices.ContainsFunc(peer.Profiles, func(p api.Profile) bool { return p.Supports(api.LaunchManaged) }) {
		for _, p := range peer.Profiles {
			if p.Supports(api.LaunchNative) {
				return p.Key
			}
		}
	}
	return ""
}

func (m *model) newThreadProfileLabel(key string) string {
	if peer := m.draftPeer(); peer != nil {
		for _, profile := range peer.Profiles {
			if profile.Key == key && profile.Label != "" && profile.Label != key {
				return displaytext.SingleLine(profile.Label + " (" + key + ")")
			}
		}
	}
	return key
}

func (m *model) newThreadLabel() string {
	v := m.defaultsCurrent()
	if v == nil || v.page.DefaultsRevision == "" {
		if v != nil && v.problem != "" {
			return "ctrl-e to retry defaults"
		}
		return "reading new-thread defaults…"
	}
	s := v.page.Effective.Selection
	if s == nil {
		if v.page.Unavailable != "" {
			return displaytext.SingleLine(v.page.Unavailable) + " · ctrl-e to edit"
		}
		return "choose an enrolled profile"
	}
	model, effort := s.Model, s.Effort
	if options := m.form.options; options != nil {
		if options.Profile != s.Profile || options.Account != s.Account {
			return "profile account changed · ctrl-e to select again"
		}
		model, effort = options.Model, options.Effort
	}
	permission := v.page.Effective.Permission
	policy := permission + " preference"
	if m.form.parent != nil {
		policy = "supervised preference"
	}
	if s.Provider == "Antigravity" {
		policy = "agy sandbox and review policy"
	}
	return strings.Join([]string{cmp.Or(model, "provider model"), cmp.Or(effort, "provider effort"), policy}, " · ")
}

func (m *model) settleDefaults(r defaultsRead) tea.Cmd {
	v := m.defaultsCurrent()
	if m.fold.kind != foldDraft || v == nil || r.owner != v {
		return nil
	}
	if r.editor != nil {
		if v.editor != r.editor {
			return nil
		}
		if r.window != nil {
			if r.windowOwner != r.editor.window {
				return nil
			}
			v.settleCompaction(r)
			return nil
		}
		r.editor.waiting = false
		if r.err != nil {
			v.problem = reviewError(r.err)
			return nil
		}
		if r.saved {
			m.form.launch.profile = ""
			m.form.options = nil
			return m.loadNewThreadDefaults()
		}
		if r.forProfile == r.editor.profile {
			r.editor.models = r.models
		}
		return nil
	}
	v.page = r.page
	if r.err != nil {
		v.problem = reviewError(r.err)
	}
	return nil
}

var defaultEditorOrder = []int{0, 1, 6, 2, 3, 4, 5, 7}

var defaultScopes = []string{"this launch", "project default", "machine default"}

func (m *model) openNewThreadEditor() tea.Cmd {
	v := m.defaultsCurrent()
	if v == nil || v.page.DefaultsRevision == "" {
		return m.loadNewThreadDefaults()
	}
	v.problem = ""
	v.editor = &newThreadEditor{}
	m.seedDefaultEditor()
	return m.previewCompaction()
}

func (m *model) seedDefaultEditor() {
	v := m.form.defaults
	e := v.editor
	prefs := v.page.Effective
	switch e.scope {
	case 1:
		prefs = v.page.Project
	case 2:
		prefs = v.page.Environment
	}
	e.profile, e.account, e.model, e.effort, e.models = "", "", "", "", nil
	if s := prefs.Selection; s != nil {
		e.profile, e.account, e.model, e.effort = s.Profile, s.Account, s.Model, s.Effort
	}
	e.permission = prefs.Permission
	e.suggestedPrompts = v.page.Environment.PromptSuggestionsEnabled != nil && *v.page.Environment.PromptSuggestionsEnabled
	if options := m.form.options; e.scope == 0 && options != nil && e.profile == options.Profile && e.account == options.Account {
		e.model, e.effort = options.Model, options.Effort
	}
}

func (v *draftDefaults) chooseModel(model string) {
	e := v.editor
	e.model, e.effort = model, ""
	if s := v.page.Effective.Selection; s != nil && s.Profile == e.profile && s.Account == e.account {
		e.effort = v.page.ModelEfforts[model]
	}
}

func (m *model) editDefaultsText(change func(string) string) {
	e := m.form.defaults.editor
	if e.waiting {
		return
	}
	if w := e.window; w != nil && w.open {
		if w.saved != nil && !w.loading {
			w.text = change(w.text)
			m.form.defaults.problem = ""
		}
		return
	}
	switch e.field {
	case 2:
		m.form.defaults.chooseModel(change(e.model))
	case 3:
		e.effort = change(e.effort)
	}
}

func (m *model) changeDefaultOption(dir int) tea.Cmd {
	v := m.form.defaults
	e := v.editor
	switch e.field {
	case 0:
		scopes := []int{0, 1, 2}
		if m.form.scratch {
			scopes = []int{0, 2}
		}
		e.scope = cycleChoice(scopes, e.scope, dir)
		m.seedDefaultEditor()
		return m.previewCompaction()
	case 1:
		options := []string{""}
		peer := m.draftPeer()
		if peer == nil || !peer.OK {
			v.problem = "machine unavailable"
			return nil
		}
		for _, p := range peer.Profiles {
			if p.Supports(api.LaunchManaged) && p.Provider != "" && api.ValidSHA256(p.AccountScope) {
				options = append(options, p.Key)
			}
		}
		e.profile = cycleChoice(options, e.profile, dir)
		e.account = ""
		for _, p := range peer.Profiles {
			if p.Key == e.profile {
				e.account = p.AccountScope
			}
		}
		e.model, e.effort, e.models = "", "", nil
		return m.previewCompaction()
	case 2:
		if len(e.models) > 0 {
			v.chooseModel(cycleChoice(append([]string{""}, e.models...), e.model, dir))
		}
	case 4:
		e.permission = cycleChoice(append([]string{""}, api.PermissionLabels[:]...), e.permission, dir)
	case 5:
		e.suggestedPrompts = !e.suggestedPrompts
	}
	return nil
}

func (m *model) saveDefaultEditor() tea.Cmd {
	v := m.form.defaults
	e := v.editor
	var s *api.NewThreadSelection
	if e.profile != "" {
		peer := m.draftPeer()
		if peer == nil || !peer.OK {
			v.problem = "machine unavailable"
			return nil
		}
		for _, p := range peer.Profiles {
			if p.Key == e.profile && p.Supports(api.LaunchManaged) && p.AccountScope == e.account && api.ValidSHA256(e.account) {
				s = &api.NewThreadSelection{Profile: p.Key, Provider: p.Provider, Account: p.AccountScope, Model: e.model, Effort: e.effort}
			}
		}
		if s == nil {
			v.problem = "account changed · select a profile"
			return nil
		}
	} else if e.model != "" || e.effort != "" {
		v.problem = "choose a profile for these options"
		return nil
	}
	if e.scope == 0 {
		m.form.launch.profile = e.profile
		m.form.options = s
		return m.loadNewThreadDefaults()
	}
	cwd := v.cwd
	if e.scope == 2 {
		cwd = ""
	}
	body := struct {
		CWD                      string                  `json:"cwd"`
		Selection                *api.NewThreadSelection `json:"selection"`
		Permission               string                  `json:"permission"`
		PromptSuggestionsEnabled *bool                   `json:"promptSuggestionsEnabled,omitempty"`
	}{CWD: cwd, Selection: s, Permission: e.permission}
	if e.scope == 2 {
		body.PromptSuggestionsEnabled = &e.suggestedPrompts
	}
	e.waiting = true
	client, ctx := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		var reply struct{}
		err := client.Review(ctx, v.host, http.MethodPut, "/v1/new-thread-defaults", body, &reply)
		return defaultsRead{owner: v, editor: e, saved: true, err: err}
	}
}

func groupedWindow(n int) string {
	text := strconv.Itoa(n)
	for i := len(text) - 3; i > 0; i -= 3 {
		text = text[:i] + "," + text[i:]
	}
	return text
}

func (v *draftDefaults) settleCompaction(r defaultsRead) {
	w := r.editor.window
	w.loading = false
	if r.err != nil {
		w.saved = nil
		if !w.open {
			return
		}
		v.problem = "could not read the setting. reload to check."
		if r.saved {
			w.check = true
			v.problem = "save not confirmed. ctrl-r to check."
		}
		var failure *fleetclient.Failure
		if errors.As(r.err, &failure) {
			if r.saved && failure.Dispatch == "not_sent" {
				v.problem = "not sent. ctrl-r to check the saved window."
			}
			switch failure.Code {
			case "ClaudeCompactionWindowStale":
				v.problem = "changed elsewhere. not saved. ctrl-r to check."
			case "ClaudeCompactionProfileUnavailable":
				w.reselect = true
				v.problem = "claude profile unavailable. esc to select a profile."
				if r.saved {
					v.problem = "profile unavailable. not saved. esc to select a profile."
				}
			case "ClaudeCompactionHomeUnavailable":
				v.problem = "account home unavailable. ctrl-r to check."
				if r.saved {
					v.problem = "account home unavailable. not saved. ctrl-r to check."
				}
			case "ClaudeCompactionAccountChanged":
				w.reselect = true
				v.problem = "account changed. esc to select its current account."
				if r.saved {
					v.problem = "account changed. not saved. esc to select its current account."
				}
			}
		}
		return
	}
	if r.window.Profile != r.editor.profile || r.window.Account != r.editor.account || r.window.Revision < 0 {
		w.saved = nil
		v.problem = "machine returned a different setting. reload to check."
		return
	}
	v.status = ""
	previous := w.text
	w.saved, w.text = r.window, ""
	if n := r.window.AutoCompactWindow; n != nil {
		w.text = strconv.Itoa(*n)
	}
	if !w.open && !r.saved {
		return
	}
	value := "profile default"
	if n := r.window.AutoCompactWindow; n != nil {
		value = groupedWindow(*n)
	}
	v.problem = ""
	if w.check {
		v.status = "saved window · " + value
		attempted := "profile default"
		if n, err := strconv.Atoi(strings.TrimSpace(previous)); err == nil {
			attempted = groupedWindow(n)
		}
		if attempted != value {
			w.text = previous
			v.status += ". your edit · " + attempted + ". enter replaces it."
		}
		w.check = false
	}
	if r.saved {
		w.open = false
		v.status = "saved · new conversations use " + value
	}
}

func (m *model) editorClaudeProfile() bool {
	return m.editorProvider() == "Claude"
}

func (m *model) editorProvider() string {
	e := m.form.defaults.editor
	peer := m.draftPeer()
	if peer != nil && peer.OK && api.ValidSHA256(e.account) {
		for _, p := range peer.Profiles {
			if p.Supports(api.LaunchManaged) && p.Key == e.profile && p.AccountScope == e.account {
				return p.Provider
			}
		}
	}
	return ""
}

func (m *model) previewCompaction() tea.Cmd {
	v := m.form.defaults
	e := v.editor
	if !v.page.SupportsClaudeCompactionWindow || !m.editorClaudeProfile() {
		e.window = nil
		return nil
	}
	if w := e.window; w != nil && w.profile == e.profile && w.account == e.account {
		return nil
	}
	e.window = &compactionEditor{profile: e.profile, account: e.account}
	return m.compactionWindow(false)
}

func (m *model) compactionWindow(save bool) tea.Cmd {
	v := m.form.defaults
	e := v.editor
	if peer := m.draftPeer(); peer == nil || !peer.OK {
		v.problem = "machine unavailable. reconnect to edit."
		return nil
	}
	if !m.editorClaudeProfile() {
		if w := e.window; w != nil {
			w.reselect = true
			w.check = save
			w.saved = nil
		}
		v.problem = "account changed. not sent. esc to select its current account."
		return nil
	}
	w := e.window
	if w == nil || w.loading || w.reselect {
		return nil
	}
	method := http.MethodGet
	profile, account := e.profile, e.account
	path := "/v1/claude-compaction-window"
	var body any
	if save {
		if w.saved == nil {
			return nil
		}
		var value *int
		if raw := strings.TrimSpace(w.text); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || strings.Trim(raw, "0123456789") != "" || !api.ValidClaudeCompactionWindow(n) {
				v.problem = "enter 100,000–1,000,000 tokens using digits, or leave blank."
				return nil
			}
			value = &n
		}
		body = api.ClaudeCompactionEdit{Profile: profile, Account: account, ExpectedRevision: w.saved.Revision, AutoCompactWindow: value}
		method = http.MethodPut
	} else {
		path += "?" + url.Values{"profile": {profile}, "account": {account}}.Encode()
	}
	w.loading, v.problem = true, ""
	ctx, client := m.ctx, m.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		result := &api.ClaudeCompactionWindow{Revision: -1}
		err := client.Review(ctx, v.host, method, path, body, result)
		return defaultsRead{owner: v, editor: e, window: result, windowOwner: w, saved: save, err: err}
	}
}

func (m *model) newThreadEditorKeys() []key {
	v := m.form.defaults
	e := v.editor
	if e.waiting {
		return nil
	}
	if w := e.window; w != nil && w.open {
		if w.loading {
			return nil
		}
		keys := []key{
			{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(*model) tea.Cmd {
				w.open = false
				w.check = false
				v.problem = ""
				if w.reselect {
					e.field = 1
				}
				return nil
			}},
		}
		if w.reselect {
			return keys
		}
		keys = append(keys, key{keys: []string{"ctrl+r"}, show: "ctrl-r", label: "reload", rank: 2, act: func(*model) tea.Cmd { return m.compactionWindow(false) }})
		if w.saved != nil {
			keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "save", keep: true, act: func(*model) tea.Cmd { return m.compactionWindow(true) }},
				key{keys: []string{"backspace"}, keepsResult: true, act: (*model).backspace},
				key{keys: []string{"ctrl+u"}, show: "ctrl-u", label: "clear", rank: 1, act: func(*model) tea.Cmd { m.editDefaultsText(func(string) string { return "" }); return nil }})
		}
		return keys
	}
	step := func(delta int) tea.Cmd {
		for {
			order := defaultEditorOrder
			e.field = order[(slices.Index(order, e.field)+len(order)+delta)%len(order)]
			if (e.field != 4 || e.scope != 0 && m.editorProvider() != "Antigravity") && (e.field != 5 || e.scope == 2) && (e.field != 6 || m.editorClaudeProfile() && v.page.SupportsClaudeCompactionWindow && (e.window == nil || !e.window.reselect)) {
				break
			}
		}
		return nil
	}
	apply := key{keys: []string{"enter"}, show: "enter", label: "apply", keep: true, act: (*model).saveDefaultEditor}
	if e.field == 6 {
		apply.label = "edit window"
		apply.act = func(*model) tea.Cmd {
			if e.window == nil {
				return m.previewCompaction()
			}
			e.window.open = true
			return m.compactionWindow(false)
		}
	}
	keys := []key{
		{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(*model) tea.Cmd { v.editor = nil; return nil }},
		{keys: []string{"tab", "down"}, keepsResult: true, show: "tab", label: "next", rank: 1, act: func(*model) tea.Cmd { return step(1) }},
		{keys: []string{"shift+tab", "up"}, keepsResult: true, act: func(*model) tea.Cmd { return step(-1) }},
		apply,
		{keys: []string{"backspace"}, keepsResult: true, act: (*model).backspace},
	}
	if e.field == 0 || e.field == 1 || e.field == 4 || e.field == 5 || (e.field == 2 && len(e.models) > 0) {
		keys = append(keys,
			key{keys: []string{"left"}, keepsResult: true, show: "←→", label: "choose", rank: 2, act: func(*model) tea.Cmd { return m.changeDefaultOption(-1) }},
			key{keys: []string{"right"}, keepsResult: true, act: func(*model) tea.Cmd { return m.changeDefaultOption(1) }},
		)
	}
	if e.field == 2 || e.field == 3 {
		keys = append(keys, key{keys: []string{"ctrl+u"}, show: "ctrl-u", label: "clear", rank: 3, act: func(*model) tea.Cmd { m.editDefaultsText(func(string) string { return "" }); return nil }})
	}
	if e.field == 2 && e.profile != "" {
		keys = append(keys, key{keys: []string{"ctrl+l"}, show: "ctrl-l", label: "list models", rank: 2, act: func(*model) tea.Cmd {
			peer := m.draftPeer()
			if peer == nil {
				return nil
			}
			i := slices.IndexFunc(peer.Profiles, func(p api.Profile) bool { return p.Key == e.profile && p.AccountScope == e.account })
			if i < 0 {
				return nil
			}
			p := peer.Profiles[i]
			client, ctx := m.client, m.ctx
			e.waiting = true
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
				defer cancel()
				models, err := client.AsideModels(ctx, v.host, p.Key, p.AccountScope)
				return defaultsRead{owner: v, editor: e, models: models, forProfile: p.Key, err: err}
			}
		}})
	}
	return keys
}

func (m *model) newThreadEditorLines(width int) []line {
	v := m.form.defaults
	e := v.editor
	if w := e.window; w != nil && w.open {
		value := cmp.Or(w.text, "use profile default")
		if w.saved == nil && !w.check {
			value = "—"
		}
		rows := []line{{{text: "summary window · " + m.newThreadProfileLabel(e.profile), bold: true}}, {{text: "new conversations only", role: quietRole}},
			sessionFormField("tokens", value, width, true, false, true)}
		info := "100,000–1,000,000 tokens. blank uses the profile default. claude sets the actual threshold. it may be lower."
		if w.loading {
			info = "waiting for machine…"
		}
		for _, text := range wrapped(info, width) {
			rows = append(rows, line{{text: text, role: quietRole}})
		}
		return rows
	}
	labels := []string{"apply to", "profile", "model", "effort", "access", "suggest next prompt", "summary window", "apply"}
	suggestion := "off"
	if e.suggestedPrompts {
		suggestion = "on"
	}
	values := []string{defaultScopes[e.scope], cmp.Or(m.newThreadProfileLabel(e.profile), "inherit"), cmp.Or(e.model, "provider default"), cmp.Or(e.effort, "provider default"), cmp.Or(e.permission, "inherit"), suggestion, "new conversations", ""}
	rows := []line{{{text: "new-thread settings", bold: true}}}
	for _, i := range defaultEditorOrder {
		label := labels[i]
		if i == 6 {
			if !m.editorClaudeProfile() {
				continue
			}
			if !v.page.SupportsClaudeCompactionWindow {
				values[i] = "update host to edit"
			} else if w := e.window; w != nil {
				switch {
				case w.reselect:
					values[i] = "select a profile"
				case w.saved != nil && w.saved.AutoCompactWindow != nil:
					values[i] = groupedWindow(*w.saved.AutoCompactWindow) + " · profile"
				case w.saved != nil:
					values[i] = "profile default"
				case w.loading:
					values[i] = "reading profile…"
				default:
					values[i] = "unavailable · open to retry"
				}
			}
		}
		if i == 4 && (e.scope == 0 || m.editorProvider() == "Antigravity") || i == 5 && e.scope != 2 {
			continue
		}
		if i == 7 {
			text := "apply to launch"
			if e.scope != 0 {
				text = "save defaults"
			}
			rows = append(rows, line{{text: text, bold: e.field == i}})
			continue
		}
		rows = append(rows, sessionFormField(label, displaytext.SingleLine(values[i]), width, e.field == i, i == 0 || i == 1 || i == 4 || i == 5, i == 2 || i == 3))
	}
	if e.field == 2 {
		rows = append(rows, line{{text: "type a model id or use ctrl-l for available models", role: quietRole}})
	}
	if e.field == 3 {
		rows = append(rows, line{{text: "type an effort supported by the selected model", role: quietRole}})
	}
	if e.field == 5 {
		rows = append(rows, line{{text: "uses an extra provider request · claude applies changes on restart", role: quietRole}})
	}
	if e.waiting {
		rows = append(rows, line{{text: "waiting for machine…", role: quietRole}})
	}
	return rows
}
