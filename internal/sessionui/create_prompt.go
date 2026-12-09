package sessionui

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

// The unsent message belongs to this form. Each selected model is a distinct
// profile/account/model in the current machine's live catalogue.
type createPrompt struct {
	recall                    *recallLaunch
	preview                   *attachmentPreview
	fileRow                   int
	captureCancel             context.CancelFunc
	windowPicker              string
	plainPaste                bool
	pasteSequence             int
	open, waiting, background bool
	field, text, path, base   string
	choices, selected         []draftModel
	modelReads                []*draftProfileModels
	row                       int
	files                     []*fleetclient.ReviewAttachmentFile
	requests                  []fleetclient.Request
	next                      int
	notice                    string
}

type draftModel struct{ machine, profile, account, provider, model string }

type draftProfileModels struct {
	profile string
	done    bool
	models  []draftModel
	problem string
}

type draftPromptRead struct {
	owner        *createPrompt
	modelRead    *draftProfileModels
	models       []draftModel
	file         *fleetclient.ReviewAttachmentFile
	files        []*fleetclient.ReviewAttachmentFile
	requests     []fleetclient.Request
	problem      string
	captureScope retainedScope
	captureCWD   string
}

func (p *createPrompt) hasDraft() bool {
	return p != nil && (p.text != "" || len(p.files) > 0 || len(p.selected) > 0)
}

func (p *createPrompt) releaseFiles() {
	for _, f := range p.files {
		_ = f.Close()
	}
	p.files = nil
}

func (m *model) openInitialPrompt() tea.Cmd {
	if m.form.send == nil {
		m.form.send = &createPrompt{}
	}
	p := m.form.send
	p.windowPicker = localWindowPicker()
	p.open, p.field, p.notice = true, "", ""
	return nil
}

// An initial message owns local file selections until the user chooses to start it.
func (m *model) pasteInitialPrompt(text string) tea.Cmd {
	p := m.form.send
	plain := p.plainPaste
	p.plainPaste = false
	overflow := api.PromptTextLength(p.text)+api.PromptTextLength(text) > api.PromptTextLimit
	if !plain && text != "" && (len(text) >= 32<<10 || overflow) && len(text) <= api.ReviewFileLimit && len(p.files) < api.ReviewAttachmentCount {
		if scope, _ := m.retainedScope(); scope.provider != "" && m.form.retained == nil {
			name := nextPasteName(&p.pasteSequence, func(name string) bool {
				return slices.ContainsFunc(p.files, func(f *fleetclient.ReviewAttachmentFile) bool { return strings.EqualFold(name, f.Descriptor.Name) })
			})
			p.waiting, p.notice = true, "saving pasted text…"
			return func() tea.Msg {
				result := draftPromptRead{owner: p}
				dir, err := os.MkdirTemp("", "skid-initial-attachment-")
				if err == nil {
					defer os.RemoveAll(dir)
					path := filepath.Join(dir, name)
					if err = privatefile.WriteFile(path, []byte(text)); err == nil {
						result.file, err = fleetclient.OpenReviewAttachment(path, "file")
					}
				}
				if err != nil {
					result.problem = "could not preserve pasted text · draft kept"
				}
				return result
			}
		}
	}
	if overflow {
		p.notice = promptLengthNotice
		return nil
	}
	p.text += text
	p.notice = ""
	return nil
}

func (m *model) editInitialPrompt(change func(string) string) tea.Cmd {
	p := m.form.send
	if p.waiting {
		return nil
	}
	switch p.field {
	case "":
		p.text = change(p.text)
	case "file":
		if p.preview == nil && p.fileRow == 0 {
			p.path = change(p.path)
		}
	case "base":
		p.base = change(p.base)
	}
	p.notice = ""
	return nil
}

func (m *model) loadDraftModels() tea.Cmd {
	p := m.form.send
	peer := m.draftPeer()
	if peer == nil || !peer.OK && m.retainedAuthority(peer.Machine) == nil {
		p.notice = "host unavailable"
		return nil
	}
	p.field, p.row, p.notice = "models", 0, ""
	p.choices, p.modelReads = nil, nil
	var reads []tea.Cmd
	for _, profile := range peer.Profiles {
		if !profile.Supports(api.LaunchManaged) || profile.Provider == "Antigravity" || !api.ValidSHA256(profile.AccountScope) {
			continue
		}
		read := &draftProfileModels{profile: profile.Key}
		p.modelReads = append(p.modelReads, read)
		client, host, parent := m.client, peer.Machine, m.ctx
		reads = append(reads, func() tea.Msg {
			ctx, cancel := context.WithTimeout(parent, 12*time.Second)
			defer cancel()
			models, err := client.AsideModels(ctx, host, profile.Key, profile.AccountScope)
			out := draftPromptRead{owner: p, modelRead: read}
			if err != nil {
				out.problem = reviewError(err)
			}
			for _, name := range models {
				out.models = append(out.models, draftModel{host, profile.Key, profile.AccountScope, profile.Provider, name})
			}
			return out
		})
	}
	return tea.Batch(reads...)
}

func (m *model) pickDraftFile() tea.Cmd {
	p := m.form.send
	if strings.TrimSpace(p.path) == "" {
		p.notice = "enter a local file path"
		return nil
	}
	paths := selectedFilePaths(p.path)
	if len(paths) == 0 || len(p.files)+len(paths) > api.ReviewAttachmentCount {
		p.notice = "up to 100 attachments per message"
		return nil
	}
	scope, _ := m.retainedScope()
	if scope.provider == "" {
		p.notice = "choose a destination for the initial message"
		return nil
	}
	cwd := m.newThreadCWD()
	routes := []fleetclient.AttachmentRoute{fleetclient.InitialAttachmentRoute(scope.provider)}
	if len(p.selected) > 0 {
		routes = nil
		for _, target := range p.selected {
			routes = append(routes, fleetclient.InitialAttachmentRoute(target.provider))
		}
	}
	var prior []api.ReviewAttachment
	for _, f := range p.files {
		prior = append(prior, f.Descriptor)
	}
	p.waiting, p.notice = true, "preparing "+filepath.Base(paths[0])+"…"
	return func() tea.Msg {
		result := draftPromptRead{owner: p, captureScope: scope, captureCWD: cwd}
		for _, path := range paths {
			file, err := fleetclient.PrepareInitialAttachment(m.ctx, path, routes, prior)
			if err != nil {
				result.problem = filepath.Base(path) + " · " + err.Error()
				break
			}
			result.files = append(result.files, file)
			prior = append(prior, file.Descriptor)
		}
		return result
	}
}

func (m *model) acceptDraftPrompt(r draftPromptRead) tea.Cmd {
	p := m.form.send
	if r.file != nil {
		r.files = append(r.files, r.file)
	}
	discard := func() {
		for _, f := range r.files {
			f.Close()
		}
	}
	if p != r.owner || !p.open || m.fold.kind != foldDraft || m.standalone || m.chat() != nil {
		discard()
		return nil
	}
	if r.modelRead != nil {
		if p.field != "models" || !slices.Contains(p.modelReads, r.modelRead) {
			return nil
		}
		var cursor draftModel
		if p.row < len(p.choices) {
			cursor = p.choices[p.row]
		}
		r.modelRead.done, r.modelRead.models, r.modelRead.problem = true, r.models, r.problem
		p.choices = p.choices[:0]
		for _, read := range p.modelReads {
			p.choices = append(p.choices, read.models...)
		}
		if i := slices.Index(p.choices, cursor); i >= 0 {
			p.row = i
		}
		return nil
	}
	p.waiting = false
	p.captureCancel = nil
	if r.captureScope.machine != "" {
		if scope, _ := m.retainedScope(); scope != r.captureScope || m.newThreadCWD() != r.captureCWD {
			discard()
			p.notice = "destination changed during attachment selection"
			return nil
		}
	}
	switch {
	case r.problem != "":
		discard()
		p.notice = r.problem
	case len(r.files) != 0:
		p.files = append(p.files, r.files...)
		p.field, p.path, p.notice = "", "", ""
	case len(r.requests) > 0:
		p.requests, p.next, p.notice = r.requests, 0, ""
		return m.checkNextDraftWorkspace()
	}
	return nil
}

func (m *model) submitInitialPrompt(background bool) tea.Cmd {
	p := m.form.send
	p.open = true
	if refusal := m.settleForCreate(); refusal != "" {
		p.notice = refusal
		return nil
	}
	request, refusal, field := m.draftRequest()
	if refusal != "" {
		p.open = false
		return m.refuseForm(field, refusal)
	}
	return m.startInitialPrompt(request, background)
}

func (m *model) startInitialPrompt(request fleetclient.Request, background bool) tea.Cmd {
	p := m.form.send
	p.open = true
	scope, _ := m.retainedScope()
	if scope.provider == "" || m.form.retained != nil {
		p.notice = "choose a new managed session"
		return nil
	}
	if api.TrimPromptText(p.text) == "" && len(p.files) == 0 {
		p.notice = "enter a message or attach a file"
		return nil
	}
	if problem := promptProblem(p.text); problem != "" {
		p.notice = problem
		return nil
	}
	targets := slices.Clone(p.selected)
	isolated := len(targets) > 0
	if len(p.files) == 0 {
		words := strings.Fields(p.text)
		if !isolated && scope.provider == "Codex" && len(words) > 0 && strings.EqualFold(words[0], "/feedback") {
			p.notice = "open a codex conversation before submitting feedback"
			return nil
		}
		if strings.EqualFold(strings.TrimSpace(p.text), "/usage-limits") {
			q := m.quotaProfile(scope.profile)
			if q != nil && q.Provider == scope.provider && q.State == api.QuotaReady && (q.FiveHour != nil || q.SevenDay != nil || q.ClaudeUsage != nil || len(q.Meters) > 0) {
				open := m.usageKey(0)
				if p.notice = open.can(m); p.notice != "" {
					return nil
				}
				p.text = ""
				if !m.band {
					return open.act(m)
				}
				return nil
			}
		}
	}
	if isolated && (m.form.isScratch() || strings.TrimSpace(p.base) == "") {
		p.notice = "choose a git project and a base branch for isolated models"
		return nil
	}
	if isolated && len(request.AdditionalDirectories) != 0 {
		p.notice = "select new worktree on the directory field, then confirm its repos"
		return nil
	}
	if _, side := sideChatQuestion([]api.ReviewSegment{{Text: &p.text}}); side {
		p.notice = "open a conversation before starting a side chat"
		return nil
	}
	if !isolated {
		targets = []draftModel{{scope.machine, scope.profile, scope.account, scope.provider, ""}}
	}
	parts := make([]api.ReviewAttachment, len(p.files))
	for i, f := range p.files {
		parts[i] = f.Descriptor
	}
	for _, t := range targets {
		if problem := api.ReviewAttachmentLimitError(t.provider, parts); problem != "" {
			p.notice = problem
			return nil
		}
		if !api.ReviewAttachmentFitsFrame(t.provider, "send", parts) {
			p.notice = t.profile + " cannot fit these attachments in the provider input"
			return nil
		}
		if t.machine != scope.machine || !slices.ContainsFunc(m.draftPeer().Profiles, func(profile api.Profile) bool {
			return profile.Supports(api.LaunchManaged) && profile.Key == t.profile && profile.Provider == t.provider && profile.RetainedAccountScope() == t.account && api.ValidSHA256(t.account)
		}) {
			p.notice = "selected provider account changed · choose the models again"
			return nil
		}
		for _, f := range p.files {
			if !f.Descriptor.Valid(t.provider) {
				p.notice = t.profile + " cannot receive " + f.Descriptor.Name
				return nil
			}
		}
	}
	p.recall = nil
	if !isolated {
		p.recall = m.captureRecall(request)
	}
	p.waiting, p.background, p.notice = true, background || isolated, "starting…"
	base := strings.TrimSpace(p.base)
	profiles := slices.Clone(m.draftPeer().Profiles)
	parent, client := m.ctx, m.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, 15*time.Second)
		defer cancel()
		res := draftPromptRead{owner: p}
		for _, t := range targets {
			member := request
			member.ID = newUUID()
			if isolated {
				member.ExpectedAccount = t.account
				for _, profile := range profiles {
					if profile.Key == t.profile {
						member.EnrollmentScope = api.EnrollmentScope(profile.AccountScope)
						break
					}
				}
				member.Profile, member.DefaultsRevision, member.Effort = t.profile, "", nil
				opts, err := client.AsideModels(ctx, scope.machine, t.profile, t.account)
				if err != nil || !slices.Contains(opts, t.model) {
					res.problem = "selected model is no longer ready · " + t.profile + " · " + t.model
					return res
				}
				member.Model, member.RequireGitProject, member.NewWorktree = new(t.model), true, true
			}
			if member.NewWorktree && base != "" {
				out := client.Worktrees(ctx, scope.machine, api.AgentWorktreesRequest{Profile: t.profile, Account: t.account, CWD: request.CWD, InspectBaseRef: &base})
				if !out.OK {
					res.problem = "could not inspect the selected git project · " + reviewError(out.Error)
					return res
				}
				page := out.Value.(api.AgentWorktreePage)
				if page.Project == nil || page.Project.Head == "" || page.Project.BaseRef == "" || page.Project.BaseOID == "" {
					res.problem = "choose a git project with a commit and an available base branch"
					return res
				}
				member.WorktreeBaseRef = page.Project.BaseRef
				member.CWD = page.CWD
			}
			res.requests = append(res.requests, member)
		}
		return res
	}
}

func (m *model) checkNextDraftWorkspace() tea.Cmd {
	p := m.form.send
	peer := m.draftPeer()
	for p.next < len(p.requests) {
		req := p.requests[p.next]
		if peer == nil || !peer.OK && m.retainedAuthority(peer.Machine) == nil {
			p.notice = "host unavailable"
			return nil
		}
		profile := req.Profile
		i := slices.IndexFunc(peer.Profiles, func(t api.Profile) bool {
			return t.Supports(api.LaunchManaged) && t.Key == profile && t.AccountScope == req.ExpectedAccount
		})
		if i < 0 {
			p.notice = "selected provider account changed"
			return nil
		}
		if peer.Profiles[i].Provider == "Claude" {
			return m.inspectCreateWorkspace(req, req.ExpectedAccount)
		}
		p.next++
	}
	return m.submitDraftLaunches(p.requests, p.text, p.files, p.background, p.recall)
}

func (m *model) advanceSubmittedDraft(background bool) {
	p := m.form.send
	if p == nil {
		return
	}
	p.releaseFiles()
	p.text, p.path, p.field, p.notice = "", "", "", ""
	p.requests, p.selected = nil, nil
	p.waiting, p.open = false, !background
	if !background {
		p.field = "status"
		p.row = 0
	}
}

func (m *model) initialPromptKeys() []key {
	p := m.form.send
	if v := p.preview; v != nil {
		return []key{{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(*model) tea.Cmd { v.cancel(); p.preview = nil; return nil }},
			{keys: []string{"up"}, keepsResult: true, show: "↑↓", label: "scroll", act: func(*model) tea.Cmd { v.scroll("up", 1); return nil }},
			{keys: []string{"down"}, keepsResult: true, act: func(*model) tea.Cmd { v.scroll("down", 1); return nil }}}
	}
	if p.waiting {
		return []key{{keys: []string{"esc"}, show: "esc", label: "cancel check", keep: true, act: func(m *model) tea.Cmd {
			if p.captureCancel != nil {
				p.captureCancel()
				p.captureCancel = nil
			}
			next := *p
			next.open, next.waiting, next.field, next.notice = false, false, "", ""
			m.form.send = &next
			return nil
		}}}
	}
	back := key{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(m *model) tea.Cmd {
		if p.field == "status" {
			for _, run := range m.launches {
				run.open = false
			}
		}
		if p.field == "" {
			p.open = false
		} else {
			p.field = ""
		}
		p.notice = ""
		return nil
	}}
	erase := key{keys: []string{"backspace"}, keepsResult: true, act: (*model).backspace}
	switch p.field {
	case "status":
		keys := []key{back, {keys: []string{"up"}, keepsResult: true, show: "↑↓", label: "select", rank: 1, act: func(*model) tea.Cmd { p.row = max(0, p.row-1); return nil }},
			{keys: []string{"down"}, keepsResult: true, act: func(m *model) tea.Cmd { p.row = max(0, min(len(m.draftLaunchStatus())-1, p.row+1)); return nil }},
			{keys: []string{"ctrl+r"}, show: "ctrl-r", label: "check", rank: 2, act: (*model).retryDraftLaunches}}
		if run, i := m.retryableDraftLaunchAt(p.row); run != nil {
			keys = append(keys, key{keys: []string{"r"}, show: "r", label: "retry this model", rank: 3, act: func(m *model) tea.Cmd {
				return m.advanceDraftRow(run, i, true)
			}})
		}
		return keys
	case "models":
		return []key{back, {keys: []string{"up"}, keepsResult: true, show: "↑↓", label: "model", rank: 1, act: func(*model) tea.Cmd { p.row = max(0, p.row-1); return nil }},
			{keys: []string{"down"}, keepsResult: true, act: func(*model) tea.Cmd { p.row = max(0, min(len(p.choices)-1, p.row+1)); return nil }},
			{keys: []string{"space", " "}, show: "space", label: "toggle", rank: 2, act: func(*model) tea.Cmd {
				if len(p.choices) > 0 {
					v := p.choices[p.row]
					if i := slices.Index(p.selected, v); i >= 0 {
						p.selected = slices.Delete(p.selected, i, i+1)
					} else {
						p.selected = append(p.selected, v)
					}
				}
				return nil
			}},
			{keys: []string{"enter"}, show: "enter", label: "done", rank: 3, act: func(*model) tea.Cmd { p.field = ""; return nil }},
			{keys: []string{"ctrl+x"}, show: "ctrl-x", label: "clear models", rank: 4, act: func(*model) tea.Cmd { p.selected = nil; return nil }}}
	case "file":
		browse := []key{back, {keys: []string{"up"}, keepsResult: true, show: "↑↓", label: "select", rank: 1, act: func(*model) tea.Cmd { p.fileRow = max(0, p.fileRow-1); return nil }},
			{keys: []string{"down"}, keepsResult: true, act: func(*model) tea.Cmd { p.fileRow = min(len(p.files), p.fileRow+1); return nil }}}
		if p.fileRow > 0 && p.fileRow <= len(p.files) {
			f := p.files[p.fileRow-1]
			return append(browse, key{keys: []string{"enter"}, show: "enter", label: "preview", rank: 2, act: func(m *model) tea.Cmd {
				return readAttachmentPreview(m.ctx, &p.preview, f.Descriptor, func(_ context.Context, path string) error {
					copy, err := f.Snapshot(path)
					if err != nil {
						return err
					}
					return copy.Close()
				})
			}}, key{keys: []string{"x", "delete"}, show: "x", label: "remove", rank: 3, act: func(*model) tea.Cmd {
				_ = f.Close()
				p.files = slices.Delete(p.files, p.fileRow-1, p.fileRow)
				p.fileRow = min(p.fileRow, len(p.files))
				return nil
			}})
		}
		keys := append(browse, erase, key{keys: []string{"enter"}, show: "enter", label: "attach file", rank: 1, act: (*model).pickDraftFile})
		if p.windowPicker != "" {
			keys = append(keys, key{keys: []string{"ctrl+w"}, show: "ctrl-w", label: "capture a window", rank: 2, act: (*model).captureInitialWindow})
		}
		return keys
	case "base":
		return []key{back, erase, {keys: []string{"enter"}, show: "enter", label: "keep base", rank: 1, act: func(*model) tea.Cmd { p.field = ""; return nil }}}
	}
	sendLabel := "send"
	if len(p.selected) > 0 {
		sendLabel = "start isolated models"
	}
	return []key{back, erase, {keys: []string{"ctrl+v"}, show: "ctrl-v", label: "paste next inline", rank: 9, act: func(*model) tea.Cmd { p.plainPaste = true; p.notice = "next paste stays inline"; return nil }}, {keys: []string{"enter"}, show: "enter", label: sendLabel, rank: 1, act: func(m *model) tea.Cmd { return m.submitInitialPrompt(false) }},
		{keys: []string{"ctrl+b", "f6"}, show: "F6", label: "send + next draft", rank: 2, act: func(m *model) tea.Cmd { return m.submitInitialPrompt(true) }},
		{keys: []string{"ctrl+t"}, show: "ctrl-t", label: "isolated models", rank: 3, act: (*model).loadDraftModels},
		{keys: []string{"ctrl+a"}, show: "ctrl-a", label: "attach file", rank: 4, act: func(*model) tea.Cmd { p.field, p.fileRow = "file", 0; return nil }},
		{keys: []string{"ctrl+g"}, show: "ctrl-g", label: "base branch", rank: 5, act: func(*model) tea.Cmd { p.field = "base"; return nil }},
		{keys: []string{"alt+enter"}, show: "alt-enter", label: "new line", rank: 6, act: func(*model) tea.Cmd { p.text += "\n"; return nil }},
		{keys: []string{"ctrl+r"}, show: "ctrl-r", label: "check submitted", rank: 7, act: func(m *model) tea.Cmd { p.field = "status"; p.row = 0; return m.retryDraftLaunches() }}}
}

func (m *model) initialPromptLines(capacity, width int) []line {
	p := m.form.send
	var rows []line
	add := func(text string, focused bool) {
		rows = append(rows, line{{text: displaytext.SingleLine(text), bold: focused}})
	}
	if v := p.preview; v != nil {
		add("preview · "+v.name, true)
		for _, row := range v.rows(width, max(1, capacity-1)) {
			add(row, false)
		}
		return rows
	}
	switch p.field {
	case "models":
		add("isolated models · space selects", true)
		pending := false
		for _, read := range p.modelReads {
			if !read.done {
				pending = true
				add(read.profile+" · reading models…", false)
			} else if read.problem != "" {
				add(read.profile+" · "+read.problem, false)
			}
		}
		if !pending && len(p.choices) == 0 && !slices.ContainsFunc(p.modelReads, func(read *draftProfileModels) bool { return read.problem != "" }) {
			add("no ready profile reported models", false)
		}
		room := max(1, capacity-2)
		start := max(0, p.row-room+1)
		for i := start; i < min(len(p.choices), start+room); i++ {
			t := p.choices[i]
			mark := "[ ] "
			if slices.Contains(p.selected, t) {
				mark = "[x] "
			}
			add(mark+t.profile+" · "+t.model, i == p.row)
		}
	case "status":
		status := m.draftLaunchStatus()
		if len(status) == 0 {
			add("no submitted sessions", true)
			break
		}
		at := min(p.row, len(status)-1)
		add(fmt.Sprintf("selected %d/%d · submitted sessions", at+1, len(status)), true)
		available := max(1, capacity-1)
		retry, _ := m.retryableDraftLaunchAt(at)
		if retry != nil {
			available = max(1, available-1)
		}
		selected := wrapped("› "+status[at], width)
		selected = selected[:min(len(selected), available)]
		room := available - len(selected) + 1
		pos := max(0, min(len(status)-room, at-room+1))
		for i := pos; i < min(len(status), pos+room); i++ {
			if i == at {
				for _, text := range selected {
					add(text, true)
				}
			} else {
				add(status[i], false)
			}
		}
		if retry != nil {
			saved := "saved input"
			if n := len(retry.draft.Files); n == 1 {
				saved += " · 1 file"
			} else if n > 1 {
				saved += fmt.Sprintf(" · %d files", n)
			}
			add(saved, false)
		}
	case "file":
		first := max(0, p.fileRow-max(1, capacity-1)+1)
		for i := first; i <= len(p.files) && i < first+max(1, capacity-1); i++ {
			label := "attach file · " + cmp.Or(strings.ReplaceAll(p.path, "\n", " · "), "local path (one per line)")
			if i > 0 {
				f := p.files[i-1]
				label = selectionLabel(f.Descriptor, f.SourceName, f.FileOnly)
			}
			if i == p.fileRow {
				label = "› " + label
			}
			add(label, i == p.fileRow)
		}
	case "base":
		add("base branch · "+cmp.Or(p.base, "…"), true)
	default:
		if status := m.draftLaunchStatus(); len(status) > 0 {
			add("previous submission · "+status[len(status)-1], false)
		}
		add("initial message", true)
		for _, text := range wrapped("ctrl-a attach · ctrl-t models · ctrl-g base", width) {
			add(text, false)
		}
		lines := wrapped(cmp.Or(p.text, "…"), width)
		if room := max(1, capacity-len(rows)-3); len(lines) > room {
			add(fmt.Sprintf("… %d characters", api.PromptTextLength(p.text)), false)
			lines = lines[len(lines)-room:]
		}
		for _, text := range lines {
			add(text, false)
		}
		if len(p.files) > 0 {
			var names []string
			for _, f := range p.files {
				names = append(names, f.Descriptor.Name)
			}
			add("files · "+strings.Join(names, ", "), false)
		}
		if len(p.selected) > 0 {
			var labels []string
			for _, t := range p.selected {
				labels = append(labels, t.profile+" · "+t.model)
			}
			add("isolated · "+strings.Join(labels, ", "), false)
			add("base · "+cmp.Or(p.base, "choose with ctrl-g"), false)
			if m.form.checkout().worktree {
				if repos := m.form.worktreeRepos.selected(); len(repos) > 0 {
					add("repos · "+strings.Join(repos, ", "), false)
				}
			}
		}
	}
	if p.waiting {
		add("checking…", false)
	}
	if len(rows) > capacity && capacity > 0 {
		return rows[len(rows)-capacity:]
	}
	return rows
}
