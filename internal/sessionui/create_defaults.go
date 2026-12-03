package sessionui

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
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
	problem            string
	editor             *newThreadEditor
}

type newThreadEditor struct {
	scope, field                                int
	profile, account, model, effort, permission string
	suggestedPrompts                            bool
	waiting                                     bool
	models                                      []string
}

type defaultsRead struct {
	owner      *draftDefaults
	page       api.NewThreadDefaults
	err        error
	saved      bool
	editor     *newThreadEditor
	models     []string
	forProfile string
}

func (m *model) newThreadCWD() string {
	if m.form.scratch {
		return ""
	}
	cwd, _, _ := parseDirectoryDraft(m.form.directory)
	return cwd
}

func (m *model) loadNewThreadDefaults() tea.Cmd {
	if m.form.launch.kind != fleetclient.LaunchAgent || m.form.retained != nil || m.form.agentLaunch != nil {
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
	if m.form.launch.kind == fleetclient.LaunchAgent && m.defaultsCurrent() == nil {
		return m.loadNewThreadDefaults()
	}
	return nil
}

func (m *model) resolvedDraftProfile() string {
	if key := m.form.launch.profile; key != "" {
		return key
	}
	if v := m.defaultsCurrent(); v != nil && v.page.Effective.Selection != nil {
		return v.page.Effective.Selection.Profile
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
			return "defaults unavailable · ctrl-e to retry"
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
	if m.form.parent != nil {
		permission = "Supervised"
	}
	return strings.Join([]string{m.newThreadProfileLabel(s.Profile), cmp.Or(model, "provider model"), cmp.Or(effort, "provider effort"), permission + " preference"}, " · ")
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
		r.editor.waiting = false
		if r.err != nil {
			v.problem = r.err.Error()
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
		v.problem = r.err.Error()
	}
	return nil
}

var defaultScopes = []string{"this launch", "project default", "machine default"}

func (m *model) openNewThreadEditor() tea.Cmd {
	v := m.defaultsCurrent()
	if v == nil || v.page.DefaultsRevision == "" {
		return m.loadNewThreadDefaults()
	}
	v.problem = ""
	v.editor = &newThreadEditor{}
	m.seedDefaultEditor()
	return nil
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
	case 1:
		options := []string{""}
		peer := m.draftPeer()
		if peer == nil || !peer.OK {
			v.problem = "machine unavailable"
			return nil
		}
		for _, p := range peer.Profiles {
			if p.Managed && p.Provider != "" && api.ValidSHA256(p.AccountScope) {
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
			if p.Key == e.profile && p.Managed && p.AccountScope == e.account && api.ValidSHA256(e.account) {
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

func (m *model) newThreadEditorKeys() []key {
	v := m.form.defaults
	e := v.editor
	if e.waiting {
		return nil
	}
	step := func(delta int) tea.Cmd {
		for {
			e.field = (e.field + 7 + delta) % 7
			if (e.field != 4 || e.scope != 0) && (e.field != 5 || e.scope == 2) {
				break
			}
		}
		return nil
	}
	keys := []key{
		{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(*model) tea.Cmd { v.editor = nil; return nil }},
		{keys: []string{"tab", "down"}, show: "tab", label: "next", rank: 1, act: func(*model) tea.Cmd { return step(1) }},
		{keys: []string{"shift+tab", "up"}, act: func(*model) tea.Cmd { return step(-1) }},
		{keys: []string{"enter"}, show: "enter", label: "apply", keep: true, act: (*model).saveDefaultEditor},
		{keys: []string{"backspace"}, act: (*model).backspace},
	}
	if e.field == 0 || e.field == 1 || e.field == 4 || e.field == 5 || (e.field == 2 && len(e.models) > 0) {
		keys = append(keys,
			key{keys: []string{"left"}, show: "←→", label: "choose", rank: 2, act: func(*model) tea.Cmd { return m.changeDefaultOption(-1) }},
			key{keys: []string{"right"}, act: func(*model) tea.Cmd { return m.changeDefaultOption(1) }},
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
	labels := []string{"apply to", "profile", "model", "effort", "access", "suggest next prompt", "apply"}
	suggestion := "off"
	if e.suggestedPrompts {
		suggestion = "on"
	}
	values := []string{defaultScopes[e.scope], cmp.Or(m.newThreadProfileLabel(e.profile), "inherit"), cmp.Or(e.model, "provider default"), cmp.Or(e.effort, "provider default"), cmp.Or(e.permission, "inherit"), suggestion, ""}
	rows := []line{{{text: "new-thread settings", bold: true}}}
	for i, label := range labels {
		if i == 4 && e.scope == 0 || i == 5 && e.scope != 2 {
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
	if v.problem != "" {
		rows = append(rows, line{{text: displaytext.SingleLine(v.problem), role: quietRole}})
	}
	if e.waiting {
		rows = append(rows, line{{text: "waiting for machine…", role: quietRole}})
	}
	return rows
}
