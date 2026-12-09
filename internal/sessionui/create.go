package sessionui

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type createDraft struct {
	createForm
	reviewed     *api.HostCapabilities
	route        string
	defaults     *draftDefaults
	options      *reviewedLaunchOptions
	send         *createPrompt
	retained     *retainedSelection
	submission   formSubmission
	parentTarget *api.LiveTarget
	trust        *createTrust
	trustOffset  int
	inspection   fleetclient.Ref
	refusal      string
}

type formSubmission interface{ operationKey() api.OperationKey }

type agentFlight struct {
	draft string
	key   api.OperationKey
}

func (a agentFlight) operationKey() api.OperationKey { return a.key }

func (m *model) formLaunchKey() api.OperationKey {
	if m.form.submission != nil && m.fold.kind == foldDraft {
		return m.form.submission.operationKey()
	}
	return api.OperationKey{}
}

func (f createDraft) isAgentFlight(id string) bool {
	a, ok := f.submission.(agentFlight)
	return ok && a.draft == id
}

type directoryDraftList struct {
	pending string
	kept    []string
}

func (paths directoryDraftList) canKeep() bool {
	return strings.HasPrefix(paths.pending, "/") && !slices.Contains(paths.kept, paths.pending)
}

func (paths directoryDraftList) selected() []string {
	result := slices.Clone(paths.kept)
	if paths.pending != "" {
		result = append(result, paths.pending)
	}
	return result
}

func (m *model) createWorld() createWorld {
	return createWorld{peers: m.peers, viewGroup: m.view.label, directories: m.createRecall.Directories, retained: m.retainedAuthority}
}

func (m *model) draftPeer() *fleetclient.Peer { return m.createWorld().peer(m.form.machine.Handle) }

// checking is a peer without a current inventory that has not failed a read:
// unobserved, or invalidated by a write until its next inventory.
func checking(peer fleetclient.Peer) bool { return !peer.OK && peer.Error == nil }

func (m *model) hostRefusal() string {
	if c := m.form.current(m.createWorld(), formMachine); c.reason != "" {
		return cmp.Or(c.label, "machine") + " · " + c.reason
	}
	return ""
}

func (m *model) draftProfile() api.Profile { return m.form.profile(m.createWorld()) }

func interfaceChoices(p api.Profile) []api.LaunchMode {
	var modes []api.LaunchMode
	for _, mode := range []api.LaunchMode{api.LaunchManaged, api.LaunchNative} {
		if p.Supports(mode) {
			modes = append(modes, mode)
		}
	}
	return modes
}

func profileUnavailable(p api.Profile) string {
	var notes []string
	for _, mode := range []api.LaunchMode{api.LaunchNative, api.LaunchManaged} {
		if reason := p.Unavailable[mode]; !p.Supports(mode) && reason != "" {
			notes = append(notes, string(mode)+" · "+cmp.Or(api.ProfileUnavailableText(reason), "unavailable"))
		}
	}
	return strings.Join(notes, " / ")
}

func (m *model) openDraft(form createDraft, seeded bool) tea.Cmd {
	m.fold = fold{kind: foldDraft, seeded: seeded}
	m.form = form
	if m.form.reviewed == nil {
		m.pinDraftHost()
	}
	return nil
}

func (m *model) pinDraftHost() {
	peer := m.draftPeer()
	m.form.reviewed = nil
	i := m.peerIndex(m.form.machine.Handle)
	if peer != nil && peer.LifecycleAuthority != nil && i >= 0 && i < len(m.inventoryLanes) && m.inventoryLanes[i] != nil {
		m.form.reviewed = peer.LifecycleAuthority
		m.form.route = m.inventoryLanes[i].route
	}
}

func (m *model) reviewedLaunchHost() *api.HostCapabilities {
	peer := m.draftPeer()
	caps := m.form.reviewed
	if peer == nil || caps == nil || peer.LifecycleAuthority == nil || *caps != *peer.LifecycleAuthority || m.form.route != m.client.CurrentRoute(peer.Machine) || !peer.OK && m.retainedAuthority(peer.Machine) == nil {
		return nil
	}
	return caps
}

func (m *model) openNewDraft() tea.Cmd {
	draft := m.parkedLaunch
	m.parkedLaunch = nil
	if draft == nil {
		if saved := m.recoverableShell(); saved != nil {
			draft = &createDraft{createForm: openCreateForm(m.createWorld(), saved.receipt.form(m)), submission: saved}
		}
	}
	if draft != nil {
		m.openDraft(*draft, false)
		if flight, shell := draft.submission.(*shellFlight); shell {
			flight.result = nil
			return m.checkShell(flight)
		}
		return nil
	}
	if m.shellReceipts == nil {
		m.receipt("checking saved launches…")
		return nil
	}
	m.createRecall = readCreateRecall(m.createRecallPath())
	seed := createForm{machine: m.client.DefaultMachine()}
	if r := m.createRecall; r.Profile != "" {
		seed.machine = fleetclient.Machine{Handle: r.Machine.Handle, Label: r.Machine.Label}
		seed.target = agentTarget{profile: r.Profile, mode: r.Interface}
	}
	return m.openDraft(createDraft{createForm: openCreateForm(m.createWorld(), seed)}, false)
}

func (m *model) launchSeed(target api.LiveTarget, drawer bool, origin navBinding) (createForm, string) {
	const unavailable = "setup unavailable"
	if !target.Valid() {
		return createForm{}, unavailable
	}
	peer := m.createWorld().peer(target.Address.Host)
	if peer == nil || !peer.OK || peer.LifecycleAuthority == nil || peer.LifecycleAuthority.Enrollment != target.Address.Enrollment {
		return createForm{}, unavailable + " · machine observation unavailable"
	}
	index := slices.IndexFunc(peer.Sessions, func(s fleetclient.Session) bool { return slices.Contains(s.LiveTargets, target) })
	if index < 0 {
		return createForm{}, unavailable + " · session not listed at its exact binding"
	}
	session := peer.Sessions[index]
	if session.Connection != nil {
		return createForm{}, unavailable
	}
	seed := createForm{machine: fleetclient.Machine{Handle: peer.Machine, Label: peer.Label},
		group: session.Group, groupAccepted: true}
	if drawer {
		if _, native := target.BindingTarget(); !native {
			return createForm{}, unavailable
		}
		seed.target = terminalTarget{}
		return seed, ""
	}
	if t, native := target.BindingTarget(); native {
		if session.ActivePaneID != t.PaneID {
			return createForm{}, unavailable
		}
		return seed, ""
	}
	binding, managed := target.Binding.(api.ManagedBinding)
	if !managed {
		return createForm{}, unavailable
	}
	profile := session.LaunchProfile
	if read, ok := origin.(navManaged); ok {
		writer := read.reader.latest.Target
		if writer == nil || read.epoch != binding.Epoch || writer.Thread != binding.Conversation ||
			writer.Account != binding.Account.Scope() || writer.Session.Machine != target.Address.Host {
			return createForm{}, unavailable + " · focused writer changed"
		}
		profile = writer.Profile
	} else if agent := session.Agent; agent != nil {
		if profile != "" && agent.Profile != "" && profile != agent.Profile {
			return createForm{}, unavailable
		}
		profile = cmp.Or(profile, agent.Profile)
	}
	a := agentTarget{profile: profile, mode: api.LaunchManaged, copiedAccount: binding.Account}
	seed.place = folder{path: session.CWD}
	seed.target = a
	p := seed.profile(m.createWorld())
	if p.Key == "" || !p.Supports(a.mode) || p.Provider != "" && !api.ValidSHA256(p.AccountScope) ||
		session.Agent != nil && session.Agent.Provider != p.Provider {
		return createForm{}, unavailable + " · launch profile unavailable"
	}
	if !a.matchesCopiedAccount(p) {
		return createForm{}, "profile account changed · use new session"
	}
	return seed, ""
}

func (m *model) openNativeSeededDraft(seed createForm, setup api.NativeLaunchSetup) string {
	if setup.Profile == "" {
		seed.target = terminalTarget{}
	} else {
		if _, drawer := seed.target.(terminalTarget); drawer {
			return "setup unavailable · drawer is not a shell"
		}
		seed.target = agentTarget{profile: setup.Profile, mode: api.LaunchNative}
		profile := seed.profile(m.createWorld())
		if profile.Key == "" || !profile.Supports(api.LaunchNative) || profile.Provider != setup.Provider ||
			profile.Provider != "" && !api.ValidSHA256(profile.AccountScope) {
			return "setup unavailable · launch profile unavailable"
		}
	}
	return m.openSeededDraft(seed, setup.CWD)
}

func (m *model) openSeededDraft(seed createForm, cwd string) string {
	if path, _, _ := parseDirectoryDraft(cwd); path != cwd || !strings.HasPrefix(path, "/") {
		return "setup unavailable · directory not proved"
	}
	m.createRecall = readCreateRecall(m.createRecallPath())
	seed.place = folder{path: cwd}
	m.openDraft(createDraft{createForm: openCreateForm(m.createWorld(), seed)}, true)
	return ""
}

func (m *model) parentChoices(query string, excluded *api.SessionRef) []api.SessionRef {
	var refs []api.SessionRef
	for _, choice := range parentCandidates(m.peers, query) {
		id := api.SessionRef(choice.key.(parentValue))
		if excluded == nil || !m.parentMoveExcluded(id, *excluded) {
			refs = append(refs, id)
		}
	}
	return refs
}

// parentRow is the available session a parent choice names, or nil.
func (m *model) parentRow(id api.SessionRef) *fleetclient.Row {
	if node := m.tree[id]; node != nil && node.row.Available && !node.row.Session.ParentUnresolved {
		return &node.row
	}
	return nil
}

func (m *model) draftRequest() (fleetclient.Request, string, formField) {
	request, field, problem := m.form.request(m.createWorld())
	if problem != "" {
		return fleetclient.Request{}, problem, field
	}
	if request.Parent != nil {
		row := m.parentRow(*request.Parent)
		if row == nil || m.form.parentTarget == nil || !slices.Contains(row.Session.LiveTargets, *m.form.parentTarget) {
			return fleetclient.Request{}, "selected parent changed · choose it again or clear the field", formParent
		}
		request.LiveParent, request.Parent = m.form.parentTarget, nil
	}
	if request.Interface == api.LaunchNative && m.form.retained != nil && m.form.retained.row.Archived {
		return fleetclient.Request{}, "choose managed to restore an archived conversation", formInterface
	}
	if request.Interface != api.LaunchManaged && m.form.send.hasDraft() {
		field := formInterface
		if request.Kind == fleetclient.LaunchTerminal {
			field = formProfile
		}
		return fleetclient.Request{}, "choose managed to edit or send the initial message", field
	}
	var refusal string
	if m.launchVisit == nil {
		refusal = m.foldRoom(m.fold)
	} else if !launchFormFits(m.windowSize()) {
		refusal = "enlarge for session draft"
	}
	if refusal == "" && !m.standalone {
		refusal = m.attachRefusal()
	}
	if refusal != "" {
		return fleetclient.Request{}, refusal, m.form.focus
	}
	if options := m.form.options; request.Interface == api.LaunchManaged && m.form.retained == nil && options != nil {
		if options.host != m.form.machine.Handle || options.cwd != m.newThreadCWD() ||
			options.Account != request.ExpectedAccount || options.Profile != request.Profile {
			return fleetclient.Request{}, "launch settings changed · ctrl-e to review", formProfile
		}
		request.Model, request.Effort, request.DefaultsRevision = &options.Model, &options.Effort, options.revision
	}
	if selected := m.form.retained; selected != nil {
		scope, _ := m.retainedScope()
		row := selected.row
		if scope != selected.scope || row.CWD != request.CWD {
			return fleetclient.Request{}, "saved conversation selection changed · choose again", formProfile
		}
		if row.NativePrior != nil {
			if request.Interface != api.LaunchNative || request.NewWorktree || request.Scratch || request.LiveParent != nil ||
				request.Name != "" || !request.Group.IsUnassigned() {
				return fleetclient.Request{}, "this native conversation reopens with its original settings", formInterface
			}
			request.ResumeFrom, request.Interactive = row.NativePrior.String(), true
			request.Conversation = &row.Conversation
		} else if request.NewWorktree {
			if row.Archived {
				return fleetclient.Request{}, "choose an active saved conversation to fork", formProfile
			}
			request.ForkFrom = &row.Conversation
		} else {
			request.SelectedRetained = true
			request.Conversation = &row.Conversation
		}
		request.Profile = scope.profile
		request.ExpectedAccount = row.Conversation.Account
		request.RestoreArchive = row.Archived
	}
	return request, "", m.form.focus
}

func (m *model) focusForm(field formField) tea.Cmd {
	m.clearDirectorySearch()
	m.form.focus, m.form.text, m.form.pick.choice = field, "", nil
	return nil
}

func (m *model) settleForm(step int) tea.Cmd {
	m.clearDirectorySearchCommand()
	old := m.form.createForm
	w := m.createWorld()
	next := old.leave(w, old.focus)
	m.applyForm(next)
	if step != 0 {
		for {
			next.focus = (next.focus + formField(step) + formFieldCount) % formFieldCount
			if next.fieldPresent(w, next.focus) {
				break
			}
		}
		m.form.focus = next.focus
	}
	return nil
}

func (m *model) applyForm(next createForm) {
	old := m.form.createForm
	if old.parent != next.parent {
		m.form.parentTarget = nil
		if next.parent != (api.SessionRef{}) {
			endpoint, err := m.exactParentRow(m.parentRow(next.parent))
			if err == nil {
				m.form.parentTarget = &endpoint.Target
			}
		}
	}
	changedScope := old.machine.Handle != next.machine.Handle || old.agent().profile != next.agent().profile ||
		old.agent().enrollment != next.agent().enrollment
	if changedScope || old.checkout().path != next.checkout().path {
		m.form.retained = nil
	}
	if changedScope || old.agent().mode != next.agent().mode {
		m.form.options = nil
	}
	m.form.createForm, m.form.defaults, m.form.refusal = next, nil, ""
	if old.machine.Handle != next.machine.Handle || old.focus == formMachine && (old.text != "" || old.pick.choice != nil) {
		m.pinDraftHost()
	}
}

func (m *model) settleForCreate() string {
	f := m.form.createForm
	if f.text != "" {
		w := m.createWorld()
		if _, ok := f.chosen(w, f.candidates(w)); !ok {
			return f.choiceProblem()
		}
	}
	m.settleForm(0)
	return ""
}

func (m *model) submitForm() tea.Cmd {
	if refusal := m.settleForCreate(); refusal != "" {
		return m.refuseForm(m.form.focus, refusal)
	}
	request, refusal, field := m.draftRequest()
	if refusal != "" {
		return m.refuseForm(field, refusal)
	}
	if request.Interface == api.LaunchManaged && m.form.send.hasDraft() {
		return m.startInitialPrompt(request, false)
	}
	m.form.defaults = nil
	if request.Kind != fleetclient.LaunchAgent {
		return m.submitShell(request)
	}
	if request.Interface == api.LaunchManaged && m.draftProfile().Provider == "Claude" {
		if !api.ValidSHA256(request.ExpectedAccount) {
			return m.refuseForm(formProfile, "the selected Claude account could not be verified")
		}
		request.ID = newUUID()
		return m.inspectCreateWorkspace(request, request.ExpectedAccount)
	}
	return m.submitDraftLaunches([]fleetclient.Request{request}, "", nil, false, m.captureRecall(request))
}

func (m *model) refuseForm(field formField, refusal string) tea.Cmd {
	if m.form.focus != field {
		m.focusForm(field)
	}
	m.form.refusal = refusal
	return nil
}

func (m *model) draftPathsScope() retainedScope { return m.form.pathScope(m.createWorld()) }

func cycleChoice[T comparable](choices []T, current T, direction int) T {
	if len(choices) == 0 {
		return current
	}
	index := slices.Index(choices, current)
	if index < 0 && direction < 0 {
		index = 0
	}
	return choices[(index+len(choices)+direction)%len(choices)]
}

func (m *model) editForm(change func(string) string, erase bool) tea.Cmd {
	f := m.form.createForm
	if !f.fieldPresent(m.createWorld(), f.focus) {
		return nil
	}
	value := f.text
	switch f.focus {
	case formName:
		value = f.name
	case formPaths:
		value = f.activePaths().pending
	case formDirectory:
		if erase && value == "" {
			value = f.checkout().path
		}
	case formGroup:
		if erase && value == "" {
			value = f.group.String()
		}
	}
	if next := change(value); next != value {
		m.clearDirectorySearchCommand()
		next, search := f.typed(m.createWorld(), next)
		m.applyForm(next)
		if search {
			return m.searchDirectory()
		}
	}
	return nil
}

func (m *model) parkCreateDraft(notice string) tea.Cmd {
	draft := m.form
	m.parkedLaunch = &draft
	m.fold = fold{}
	m.clearDirectorySearch()
	m.receipt(notice)
	return nil
}

func (m *model) draftKeys() []key {
	if m.form.trust != nil {
		return m.createTrustKeys()
	}
	if v := m.form.defaults; v != nil {
		if v.editor != nil {
			return m.newThreadEditorKeys()
		}
		return []key{{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(m *model) tea.Cmd {
			m.form.defaults = nil
			return nil
		}}}
	}
	if p := m.form.send; p != nil && p.open {
		return m.initialPromptKeys()
	}
	if flight := m.form.submission; flight != nil {
		return []key{
			{keys: []string{"enter"}, show: "enter", label: "check launch", rank: 1,
				act: func(m *model) tea.Cmd {
					switch submitted := flight.(type) {
					case agentFlight:
						for _, run := range m.launches {
							if run.draft.ID == submitted.draft {
								return m.settleForegroundLaunch(run)
							}
						}
					case *shellFlight:
						return m.checkShell(submitted)
					}
					return nil
				}},
			{keys: []string{"esc"}, show: "esc", label: "park launch", keep: true,
				act: func(m *model) tea.Cmd { return m.parkCreateDraft("launch parked · N checks the same launch") }},
		}
	}

	keys := []key{
		{keys: []string{"enter"}, show: "enter", label: m.draftCreateLabel(), rank: 1, act: (*model).submitForm},
		{keys: []string{"tab", "down"}, show: "tab", label: "next", rank: 2, act: func(m *model) tea.Cmd { return m.settleForm(1) }},
		{keys: []string{"shift+tab", "up"}, act: func(m *model) tea.Cmd { return m.settleForm(-1) }},
		{keys: []string{"esc"}, show: "esc", label: "cancel", keep: true, act: func(m *model) tea.Cmd {
			if p := m.form.send; p != nil {
				p.releaseFiles()
			}
			m.clearDirectorySearch()
			m.form, m.fold = createDraft{}, fold{}
			return nil
		}},
		{keys: []string{"backspace"}, keepsResult: true, act: (*model).backspace},
		{keys: []string{"ctrl+u"}, act: (*model).clearFormField},
	}
	if m.form.focus < formName {
		keys = append(keys,
			key{keys: []string{"left"}, show: "←→", label: "choose", rank: 3, act: func(m *model) tea.Cmd {
				m.form.createForm, m.form.refusal = m.form.move(m.createWorld(), -1), ""
				return nil
			}},
			key{keys: []string{"right"}, act: func(m *model) tea.Cmd {
				m.form.createForm, m.form.refusal = m.form.move(m.createWorld(), 1), ""
				return nil
			}})
	}

	if m.form.agent().mode == api.LaunchManaged && m.form.retained == nil {
		if scope, _ := m.retainedScope(); scope.provider != "" {
			keys = append(keys, key{keys: []string{"ctrl+p"}, show: "ctrl-p", label: "initial message", rank: 2, act: (*model).openInitialPrompt})
		}
		keys = append(keys, key{keys: []string{"ctrl+e"}, show: "ctrl-e", label: "new-thread settings", keep: true, act: (*model).openNewThreadEditor})
	}
	if m.form.focus == formPaths {
		paths := m.form.activePaths()
		keys = append(keys,
			key{keys: []string{"ctrl+a"}, show: "ctrl-a", label: "keep path and add another", rank: 2,
				can: func(m *model) string {
					if !paths.canKeep() {
						return "enter a distinct absolute directory"
					}
					return ""
				}, act: func(m *model) tea.Cmd {
					paths.kept = append(paths.kept, paths.pending)
					paths.pending = ""
					return nil
				}},
			key{keys: []string{"ctrl+x"}, show: "ctrl-x", label: "remove last kept path", rank: 3,
				can: func(m *model) string {
					if len(paths.kept) == 0 {
						return "no kept path"
					}
					return ""
				}, act: func(m *model) tea.Cmd {
					paths.kept = paths.kept[:len(paths.kept)-1]
					if !m.form.checkout().worktree {
						m.form.trustedExtraDirs = retainedScope{}
					}
					return nil
				}})
		if scope := m.draftPathsScope(); !m.form.checkout().worktree && scope.provider == "Claude" && (paths.pending != "" || len(paths.kept) != 0) {
			label := "trust listed dirs for this launch"
			if m.form.trustedExtraDirs == scope {
				label = "clear additional dir trust"
			}
			keys = append(keys, key{keys: []string{"ctrl+t"}, show: "ctrl-t", label: label, rank: 2,
				act: func(m *model) tea.Cmd {
					if m.form.trustedExtraDirs == scope {
						m.form.trustedExtraDirs = retainedScope{}
					} else {
						m.form.trustedExtraDirs = scope
					}
					return nil
				}})
		}
	}
	if !m.form.inspection.IsZero() {
		keys = append(keys, key{keys: []string{"ctrl+o"}, show: "ctrl-o", label: "inspect terminal", rank: 4,
			act: func(m *model) tea.Cmd { return m.enter(m.form.inspection.Reference) }})
	}
	if m.form.focus == formDirectory {
		world := m.createWorld()
		worktrees := m.form.supportsPlacement(world, api.PlacementWorktree)
		if worktrees {
			keys = append(keys, key{keys: []string{"ctrl+t"}, show: "ctrl-t", label: "browse worktrees", rank: 2,
				can: func(m *model) string { return m.foldRoom(fold{kind: foldConversations}) }, act: (*model).openWorktrees})
		}
		if m.form.retained == nil && m.form.supportsPlacement(world, api.PlacementScratch) {
			label := "no project"
			if m.form.isScratch() {
				label = "choose a folder"
			}
			keys = append(keys, key{keys: []string{"alt+s"}, show: "alt-s", label: label, rank: 2, act: func(m *model) tea.Cmd {
				next := m.form.createForm
				p := folder{path: next.checkout().path}
				if next.isScratch() {
					next.place = p
				} else {
					next.place = scratch{p}
				}
				m.applyForm(next)
				return nil
			}})
		}
		if worktrees && (m.form.retained == nil || !m.form.retained.row.Archived) {
			label := "new worktree"
			switch {
			case m.form.checkout().worktree:
				label = "use this checkout"
			case m.form.retained != nil:
				label = "fork in a new worktree"
			}
			keys = append(keys, key{keys: []string{"ctrl+w"}, show: "ctrl-w", label: label, rank: 2, act: func(m *model) tea.Cmd {
				next := m.form.createForm
				next.place = folder{path: next.checkout().path, worktree: !next.checkout().worktree}
				m.applyForm(next)
				return nil
			}})
		}
	}
	if m.form.retained != nil {
		keys = append(keys, key{keys: []string{"ctrl+n"}, show: "ctrl-n", label: "new conversation", rank: 3,
			act: func(m *model) tea.Cmd {
				m.form.retained = nil
				return nil
			}})
	}
	return keys
}

func (m *model) clearFormField() tea.Cmd {
	f := m.form.createForm
	m.clearDirectorySearchCommand()
	f.search, f.pick.choice = searchIdle{}, nil
	if f.text != "" {
		f.text = ""
	} else {
		switch f.focus {
		case formDirectory:
			f.place = folder{path: f.checkout().path}
			f = f.setFolder(m.createWorld(), "~")
		case formGroup:
			f = f.pickValue(m.createWorld(), formGroup, textValue(""))
		case formParent:
			f.parent = api.SessionRef{}
		case formName, formPaths:
			f, _ = f.typed(m.createWorld(), "")
		}
	}
	m.applyForm(f)
	return nil
}

// Exactly one of path, terms or problem is present. This is lexical admission;
// only the selected host can expand home, normalize and validate existence.
func parseDirectoryDraft(draft string) (path string, terms []string, problem string) {
	if draft == "" {
		return "~", nil, ""
	}
	if !utf8.ValidString(draft) || strings.ContainsFunc(draft, displaytext.IsControl) {
		return "", nil, "directory must not contain controls or directional formatting"
	}
	if strings.HasPrefix(draft, "/") || strings.HasPrefix(draft, "~") {
		if len(draft) > 4096 || draft != "~" && !strings.HasPrefix(draft, "~/") && !strings.HasPrefix(draft, "/") {
			return "", nil, "use ~, ~/… or an absolute path, at most 4096 bytes"
		}
		return draft, nil, ""
	}
	trimmed := strings.TrimLeftFunc(draft, unicode.IsSpace)
	if strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "~") {
		return "", nil, "remove leading whitespace before the directory path"
	}
	terms = strings.Fields(draft)
	if len(terms) == 0 {
		return "", nil, "clear the directory for home or enter a path or search words"
	}
	bytes := 0
	for _, term := range terms {
		bytes += len(term)
	}
	if len(terms) > 8 || bytes > 256 {
		return "", nil, "enter 1–8 search words, at most 256 bytes"
	}
	return "", terms, ""
}

func (m *model) clearDirectorySearchCommand() {
	if m.searchCancel != nil {
		m.searchCancel()
		m.searchCancel = nil
	}
}

func (m *model) clearDirectorySearch() {
	m.clearDirectorySearchCommand()
	m.form.search = searchIdle{}
}

func (m *model) searchDirectory() tea.Cmd {
	_, terms, _ := parseDirectoryDraft(m.form.text)
	if m.blurred || len(terms) == 0 {
		return nil
	}
	if refusal := m.hostRefusal(); refusal != "" {
		m.form.search = searchFailed{problem: refusal}
		return nil
	}
	m.searchRevision++
	revision, handle, query := m.searchRevision, m.form.machine.Handle, m.form.text
	m.form.search = searchLoading{revision}
	ctx, cancel := context.WithCancel(m.ctx)
	m.searchCancel = cancel
	client := m.client
	return func() tea.Msg {
		defer cancel()
		timer := time.NewTimer(150 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			return searchMsg{machine: handle, text: query, revision: revision, result: client.SearchDirectories(ctx, handle, terms)}
		}
	}
}
