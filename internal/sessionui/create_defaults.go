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
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

type reviewedLaunchOptions struct {
	api.NewThreadSelection
	revision, host, cwd string
}

type draftDefaults struct {
	host, cwd, profile string
	page               api.NewThreadDefaults
	problem, status    string
	editor             *newThreadEditor
}

type newThreadEditor struct {
	modelNotice                  string
	modelRead                    int
	scope, field                 int
	profile, account, permission string
	model, effort                field
	suggestedPrompts             bool
	waiting                      bool
	models                       []string
	window                       *compactionEditor
}

type compactionEditor struct {
	open, loading, reselect bool
	profile, account        string
	check                   bool
	text                    field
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
	forAccount  string
	modelRead   int
	window      *api.ClaudeCompactionWindow
	windowOwner *compactionEditor
}

func (m *model) newThreadCWD() string {
	if m.form.isScratch() {
		return ""
	}
	return m.form.checkout().path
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

func (m *model) settleDefaults(r defaultsRead) tea.Cmd {
	v := m.form.defaults
	if m.fold.kind != foldDraft || m.form.trust != nil || v == nil || r.owner != v ||
		v.host != m.form.machine.Handle || v.profile != m.form.agent().profile || v.cwd != m.newThreadCWD() {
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
		if r.forProfile != "" {
			if r.modelRead == r.editor.modelRead && r.forProfile == r.editor.profile && r.forAccount == r.editor.account {
				r.editor.models = r.models
				r.editor.modelNotice = ""
				if r.err != nil {
					r.editor.modelNotice = reviewError(r.err)
				} else if len(r.models) == 0 {
					r.editor.modelNotice = "no model suggestions for this profile"
				}
			}
			return nil
		}
		r.editor.waiting = false
		if r.err != nil {
			v.problem = reviewError(r.err)
			return nil
		}
		if r.saved {
			m.form.options, m.form.defaults = nil, nil
			m.receipt("new-thread defaults saved")
			return nil
		}
		return nil
	}
	if r.err != nil {
		m.form.defaults = nil
		m.fail(reviewError(r.err))
		return nil
	}
	if r.page.Unavailable != "" {
		m.form.defaults = nil
		m.fail(displaytext.SingleLine(r.page.Unavailable))
		return nil
	}
	s := r.page.Effective.Selection
	if !api.ValidSHA256(r.page.DefaultsRevision) || s == nil || s.Profile != v.profile || s.Account != m.draftProfile().AccountScope {
		m.form.defaults = nil
		m.fail("selected profile account changed · choose it again")
		return nil
	}
	v.page, v.editor = r.page, &newThreadEditor{}
	m.seedDefaultEditor()
	return m.previewCompaction()
}

var defaultEditorOrder = []int{0, 1, 6, 2, 3, 4, 5, 7}

var defaultScopes = []string{"this launch", "project default", "machine default"}

func readNewThreadDefaults(ctx context.Context, client *fleetclient.Client, host, cwd, profile string) (api.NewThreadDefaults, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	q := url.Values{"cwd": {cwd}, "profile": {profile}}
	var page api.NewThreadDefaults
	err := client.Review(ctx, host, http.MethodGet, "/v1/new-thread-defaults?"+q.Encode(), nil, &page)
	return page, err
}

func (m *model) openNewThreadEditor() tea.Cmd {
	v := &draftDefaults{host: m.form.machine.Handle, cwd: m.newThreadCWD(), profile: m.form.agent().profile,
		editor: &newThreadEditor{waiting: true}}
	m.form.defaults = v
	client, ctx := m.client, m.ctx
	return func() tea.Msg {
		page, err := readNewThreadDefaults(ctx, client, v.host, v.cwd, v.profile)
		return defaultsRead{owner: v, page: page, err: err}
	}
}

func (m *model) seedDefaultEditor() {
	v := m.form.defaults
	e := v.editor
	e.modelRead++
	e.modelNotice = ""
	prefs := v.page.Effective
	switch e.scope {
	case 1:
		prefs = v.page.Project
	case 2:
		prefs = v.page.Environment
	}
	e.profile, e.account, e.model, e.effort, e.models = "", "", field{}, field{}, nil
	if s := prefs.Selection; s != nil {
		e.profile, e.account = s.Profile, s.Account
		e.model, e.effort = newField(s.Model, textedit.Line, nil), newField(s.Effort, textedit.Line, nil)
	}
	if e.scope == 0 && e.profile == "" {
		p := m.draftProfile()
		e.profile, e.account = p.Key, p.AccountScope
	}
	e.permission = prefs.Permission
	e.suggestedPrompts = v.page.Environment.PromptSuggestionsEnabled != nil && *v.page.Environment.PromptSuggestionsEnabled
	if options := m.form.options; e.scope == 0 && options != nil && e.profile == options.Profile && e.account == options.Account {
		e.model, e.effort = newField(options.Model, textedit.Line, nil), newField(options.Effort, textedit.Line, nil)
	}
}

func (v *draftDefaults) modelChanged() tea.Cmd {
	e := v.editor
	e.effort = field{}
	if s := v.page.Effective.Selection; s != nil && s.Profile == e.profile && s.Account == e.account {
		e.effort = newField(v.page.ModelEfforts[e.model.text()], textedit.Line, nil)
	}
	return nil
}

func (m *model) newThreadField() (*field, func() tea.Cmd) {
	v := m.form.defaults
	e := v.editor
	if e == nil || e.waiting {
		return nil, nil
	}
	if w := e.window; w != nil && w.open {
		if w.saved != nil && !w.loading && !w.reselect {
			return &w.text, func() tea.Cmd { v.problem = ""; return nil }
		}
		return nil, nil
	}
	switch e.field {
	case 2:
		return &e.model, v.modelChanged
	case 3:
		return &e.effort, nil
	}
	return nil, nil
}

func (m *model) changeDefaultOption(dir int) tea.Cmd {
	v := m.form.defaults
	e := v.editor
	switch e.field {
	case 0:
		scopes := []int{0, 1, 2}
		if m.form.isScratch() {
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
		e.modelRead++
		e.modelNotice = ""
		e.profile = cycleChoice(options, e.profile, dir)
		e.account = ""
		for _, p := range peer.Profiles {
			if p.Key == e.profile {
				e.account = p.AccountScope
			}
		}
		e.model, e.effort, e.models = field{}, field{}, nil
		return m.previewCompaction()
	case 2:
		if len(e.models) > 0 {
			e.model.replace(cycleChoice(append([]string{""}, e.models...), e.model.text(), dir))
			return v.modelChanged()
		}
	case 4:
		e.permission = cycleChoice(append([]string{""}, m.editorProfile().Access[api.LaunchManaged].Levels()...), e.permission, dir)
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
				s = &api.NewThreadSelection{Profile: p.Key, Provider: p.Provider, Account: p.AccountScope, Model: e.model.text(), Effort: e.effort.text()}
			}
		}
		if s == nil {
			v.problem = "account changed · select a profile"
			return nil
		}
	} else if e.model.text() != "" || e.effort.text() != "" {
		v.problem = "choose a profile for these options"
		return nil
	}
	if e.scope == 0 {
		if s == nil || s.Profile != v.profile || s.Account != m.draftProfile().AccountScope {
			v.problem = "choose the enrolled profile for this launch"
			return nil
		}
		m.form.options = &reviewedLaunchOptions{NewThreadSelection: *s, revision: v.page.DefaultsRevision, host: v.host, cwd: v.cwd}
		m.form.defaults = nil
		return nil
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

func groupedDigits(n int) string {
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
	w.saved, w.text = r.window, field{}
	if n := r.window.AutoCompactWindow; n != nil {
		w.text = newField(strconv.Itoa(*n), textedit.Line, nil)
	}
	if !w.open && !r.saved {
		return
	}
	value := "profile default"
	if n := r.window.AutoCompactWindow; n != nil {
		value = groupedDigits(*n)
	}
	v.problem = ""
	if w.check {
		v.status = "saved window · " + value
		attempted := "profile default"
		if n, err := strconv.Atoi(strings.TrimSpace(previous.text())); err == nil {
			attempted = groupedDigits(n)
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
	return m.editorProfile().Provider == "Claude"
}

func (m *model) editorProfile() api.Profile {
	e := m.form.defaults.editor
	peer := m.draftPeer()
	if peer != nil && peer.OK && api.ValidSHA256(e.account) {
		for _, p := range peer.Profiles {
			if p.Supports(api.LaunchManaged) && p.Key == e.profile && p.AccountScope == e.account {
				return p
			}
		}
	}
	return api.Profile{}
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
		if raw := strings.TrimSpace(w.text.text()); raw != "" {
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
	back := key{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(m *model) tea.Cmd {
		m.form.defaults = nil
		return nil
	}}
	if e.waiting {
		if v.page.DefaultsRevision == "" {
			return []key{back}
		}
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
				if w.reselect && e.scope != 0 {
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
			keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "save", keep: true, act: func(*model) tea.Cmd { return m.compactionWindow(true) }})
		}
		return keys
	}
	step := func(delta int) tea.Cmd {
		m.selectField(nil)
		for {
			order := defaultEditorOrder
			e.field = order[(slices.Index(order, e.field)+len(order)+delta)%len(order)]
			if (e.field != 1 || e.scope != 0) && (e.field != 4 || e.scope != 0 && len(m.editorProfile().Access[api.LaunchManaged].Levels()) > 0) && (e.field != 5 || e.scope == 2) && (e.field != 6 || m.editorClaudeProfile() && v.page.SupportsClaudeCompactionWindow && (e.window == nil || !e.window.reselect)) {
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
		back,
		{keys: []string{"tab"}, keepsResult: true, show: "tab", label: "next", rank: 1, act: func(*model) tea.Cmd { return step(1) }},
		{keys: []string{"shift+tab"}, keepsResult: true, act: func(*model) tea.Cmd { return step(-1) }},
		apply,
	}
	if e.field == 0 || e.field == 1 || e.field == 4 || e.field == 5 || (e.field == 2 && len(e.models) > 0) {
		keys = append(keys,
			key{keys: []string{"up"}, keepsResult: true, show: "↑↓", label: "choose", rank: 2, act: func(*model) tea.Cmd { return m.changeDefaultOption(-1) }},
			key{keys: []string{"down"}, keepsResult: true, act: func(*model) tea.Cmd { return m.changeDefaultOption(1) }},
		)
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
			e.modelRead++
			read := e.modelRead
			e.modelNotice = "reading model suggestions…"
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
				defer cancel()
				models, err := client.AsideModels(ctx, v.host, p.Key, p.AccountScope)
				return defaultsRead{owner: v, editor: e, models: models, forProfile: p.Key, forAccount: p.AccountScope, modelRead: read, err: err}
			}
		}})
	}
	return keys
}

func (m *model) newThreadEditorLines(width int) []line {
	v := m.form.defaults
	e := v.editor
	if e.waiting && v.page.DefaultsRevision == "" {
		return []line{{{text: "reading new-thread settings…", role: quietRole}}}
	}
	if w := e.window; w != nil && w.open {
		value := line{{text: "tokens  ", role: quietRole}}
		if w.saved != nil && !w.loading && !w.reselect {
			value = settingsField("tokens", &w.text, "use profile default", width, true, nil)
		} else {
			value = append(value, span{text: cmp.Or(w.text.text(), "—")})
		}
		rows := []line{{{text: "summary window · " + m.newThreadProfileLabel(e.profile), bold: true}}, {{text: "new conversations only", role: quietRole}},
			value}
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
	values := []string{defaultScopes[e.scope], cmp.Or(m.newThreadProfileLabel(e.profile), "inherit"), cmp.Or(e.model.text(), "provider default"), cmp.Or(e.effort.text(), "provider default"), cmp.Or(e.permission, "inherit"), suggestion, "new conversations", ""}
	rows := []line{{{text: "new-thread settings", bold: true}}}
	access := m.editorProfile().Access[api.LaunchManaged]
	for _, i := range defaultEditorOrder {
		label := labels[i]
		if i == 4 && access.FixedPolicy() == api.AccessSandboxedReview {
			rows = append(rows, sessionFormField(label, "sandboxed · tool review required", width, false, false, false))
			continue
		}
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
					values[i] = groupedDigits(*w.saved.AutoCompactWindow) + " · profile"
				case w.saved != nil:
					values[i] = "profile default"
				case w.loading:
					values[i] = "reading profile…"
				default:
					values[i] = "unavailable · open to retry"
				}
			}
		}
		if i == 1 && e.scope == 0 || i == 4 && (e.scope == 0 || len(access.Levels()) == 0) || i == 5 && e.scope != 2 {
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
		if !e.waiting && (i == 2 || i == 3) {
			input := &e.model
			if i == 3 {
				input = &e.effort
			}
			rows = append(rows, settingsField(label, input, "provider default", width, e.field == i, func() bool { e.field = i; return true }))
			continue
		}
		rows = append(rows, sessionFormField(label, displaytext.SingleLine(values[i]), width, e.field == i, i == 0 || i == 1 || i == 4 || i == 5, false))
	}
	if e.field == 2 {
		rows = append(rows, line{{text: cmp.Or(e.modelNotice, "type a model id or use ctrl-l for available models"), role: quietRole}})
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

func settingsField(label string, f *field, placeholder string, width int, focused bool, focus func() bool) line {
	row := line{{text: label + "  ", role: quietRole}}
	if fields := f.paint(width-row.width(), 1, focused, focus); len(fields) > 0 {
		row = append(row, fields[0]...)
	}
	if f.text() == "" {
		row = append(row, span{text: placeholder, role: quietRole})
	}
	return row
}
