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
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
)

type directorySearchState uint8

const (
	directorySearchIdle directorySearchState = iota
	directorySearchLoading
	directorySearchReady
	directorySearchFailed
)

// The create form's fields in focus order; formCreate is the create button after them.
const (
	formProfile = iota
	formInterface
	formMachine
	formName
	formDirectory
	formGroup
	formParent
	formPaths
	formCreate
)

type createDraft struct {
	defaults               *draftDefaults
	options                *reviewedLaunchOptions
	send                   *createPrompt
	machine                fleetclient.Machine
	name, directory, group string
	extraDirs              directoryDraftList
	worktreeRepos          directoryDraftList
	trustedExtraDirs       retainedScope
	launch                 launchChoice
	scratch                bool
	newWorktree            bool
	retained               *retainedSelection
	agentLaunch            string
	trust                  *createTrust
	trustOffset            int
	inspection             fleetclient.Ref
	parent                 *api.SessionRef
	parentTarget           *api.LiveTarget
	parentQuery            string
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

func (draft *createDraft) activePaths() *directoryDraftList {
	if draft.newWorktree {
		return &draft.worktreeRepos
	}
	return &draft.extraDirs
}

type launchChoice struct {
	mode    api.LaunchMode
	kind    fleetclient.LaunchKind
	profile string
	account string
}

func (m *model) draftPeer() *fleetclient.Peer {
	if index := m.peerIndex(m.form.machine.Handle); index >= 0 {
		return &m.peers[index]
	}
	return nil
}

// checking is a peer without a current inventory that has not failed a read:
// unobserved, or invalidated by a write until its next inventory.
func checking(peer fleetclient.Peer) bool { return !peer.OK && peer.Error == nil }

func (m *model) hostRefusal() string {
	label := m.form.machine.Label
	peer := m.draftPeer()
	switch {
	case label == "":
		return "no destination machine is selected; nothing was sent."
	case peer == nil:
		return label + " is no longer listed; nothing was sent."
	case checking(*peer):
		return label + " is checking inventory; nothing was sent."
	case !peer.OK:
		return label + " is unavailable; nothing was sent."
	default:
		return ""
	}
}

func (m *model) directoryAvailable() bool {
	peer := m.draftPeer()
	return peer != nil && peer.OK
}

func profileChoices(profiles []api.Profile) []string {
	keys := make([]string, 0, len(profiles))
	for _, profile := range profiles {
		keys = append(keys, profile.Key)
	}
	return keys
}

func (m *model) draftProfile() api.Profile {
	key := m.resolvedDraftProfile()
	if peer := m.draftPeer(); peer != nil {
		for _, p := range peer.Profiles {
			if p.Key == key {
				return p
			}
		}
	}
	return api.Profile{}
}

func (m *model) draftProfileLabel() string {
	key := m.resolvedDraftProfile()
	profile := m.draftProfile()
	if len(profile.Interfaces) == 0 && profile.Label != "" {
		return profile.Label
	}
	provider := strings.ToLower(profile.Provider)
	if provider == "" || key == provider || strings.HasPrefix(key, provider+"-") {
		return key
	}
	if provider == "antigravity" && (key == "agy" || strings.HasPrefix(key, "agy-")) {
		return key
	}
	qualified := provider + "-" + key
	// A configured key owns its exact spelling in the picker.
	if slices.ContainsFunc(m.draftPeer().Profiles, func(p api.Profile) bool { return p.Key == qualified }) {
		return key
	}
	return qualified
}

func interfaceChoices(p api.Profile) []api.LaunchMode {
	var modes []api.LaunchMode
	for _, mode := range []api.LaunchMode{api.LaunchNative, api.LaunchManaged} {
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

func (m *model) openDraft(form createDraft, field int, seeded bool) tea.Cmd {
	m.fold = fold{kind: foldDraft, seeded: seeded}
	m.form, m.field = form, field
	if !seeded && field == formProfile && form.parent == nil && form.launch == (launchChoice{kind: fleetclient.LaunchAgent}) {
		if peer := m.draftPeer(); peer != nil && peer.OK {
			for _, p := range peer.Profiles {
				mode := api.LaunchNative
				if p.Supports(api.LaunchManaged) {
					mode = api.LaunchManaged
				}
				if p.Supports(mode) {
					m.form.launch = launchChoice{mode: mode, kind: fleetclient.LaunchAgent, profile: p.Key, account: p.AccountScope}
					m.field = formCreate
					break
				}
			}
		}
	}
	m.defaultDirectories()
	m.startCandidate()
	return nil
}

func (m *model) seededDraft() tea.Cmd {
	row := m.selectedRow()
	session := row.Session
	launch := launchChoice{}
	switch {
	case session.LaunchProfile != "":
		for _, p := range m.peers[m.peerIndex(row.Machine)].Profiles {
			if p.Key == session.LaunchProfile && (p.Supports(api.LaunchManaged) || p.Supports(api.LaunchNative)) {
				launch = launchChoice{kind: fleetclient.LaunchAgent, profile: p.Key, account: p.AccountScope}
				break
			}
		}
	case session.LaunchProfile == "" && session.Agent == nil:
		launch = launchChoice{kind: fleetclient.LaunchTerminal}
	}
	field := formCreate
	if launch.kind != fleetclient.LaunchTerminal {
		field = formProfile
		if launch.profile != "" {
			field = formInterface
		}
	}
	return m.openDraft(createDraft{machine: fleetclient.Machine{Label: row.Label, Handle: row.Machine}, launch: launch, directory: session.CWD, group: session.Group.String()}, field, true)
}

// The choice is provisional until tab or enter accepts it.
func (m *model) defaultDirectories() {
	m.clearDirectorySearch()
	own := m.form.directory
	if own == "" {
		own = "~"
	}
	choices := []string{own}
	if own != "~" {
		choices = append(choices, "~")
	}
	if peer := m.draftPeer(); peer != nil {
		counts := make(map[string]int)
		var paths []string
		for _, session := range peer.Sessions {
			path := session.CWD
			if path == "" || slices.Contains(choices, path) {
				continue
			}
			if counts[path] == 0 {
				paths = append(paths, path)
			}
			counts[path]++
		}
		slices.SortFunc(paths, func(a, b string) int {
			if rank := cmp.Compare(counts[b], counts[a]); rank != 0 {
				return rank
			}
			return strings.Compare(a, b)
		})
		choices = append(choices, paths[:min(4, len(paths))]...)
	}
	m.searchDirectories, m.directorySelection.choice = choices, &choices[0]
}

// The zero reference is no parent, offered while nothing is typed.
func (m *model) parentChoices(query string, excluded *api.SessionRef) []api.SessionRef {
	var choices []api.SessionRef
	if query == "" {
		choices = append(choices, api.SessionRef{})
	}
	terms := strings.Fields(strings.ToLower(query))
	for _, peer := range m.peers {
		if !peer.OK {
			continue
		}
		for _, s := range peer.Sessions {
			if s.ParentUnresolved {
				continue
			}
			label := strings.ToLower(s.Name + " on " + peer.Label)
			if slices.ContainsFunc(terms, func(word string) bool { return !strings.Contains(label, word) }) {
				continue
			}
			id := s.Ref.SessionRef()
			if excluded == nil || !m.parentMoveExcluded(id, *excluded) {
				choices = append(choices, id)
			}
		}
	}
	return choices
}

// parentRow is the available session a parent choice names, or nil.
func (m *model) parentRow(id api.SessionRef) *fleetclient.Row {
	if node := m.tree[id]; node != nil && node.row.Available && !node.row.Session.ParentUnresolved {
		return &node.row
	}
	return nil
}

func (m *model) draftRequest() (fleetclient.Request, string, int) {
	label := m.form.machine.Label
	cwd, terms, problem := parseDirectoryDraft(m.form.directory)
	if m.form.scratch {
		cwd, terms, problem = "", nil, ""
	}
	if problem == "" && len(terms) != 0 {
		problem = "choose a matching directory"
	}
	if problem != "" {
		return fleetclient.Request{}, label + ": " + problem + "; nothing was sent.", formDirectory
	}
	groupLabel, err := group.ParseDraft(m.form.group)
	if err != nil {
		return fleetclient.Request{}, label + ": " + group.ErrInvalid.Error() + "; nothing was sent.", formGroup
	}
	if m.form.parentQuery != "" {
		if len(m.parentChoices(m.form.parentQuery, nil)) > 0 {
			return fleetclient.Request{}, "confirm the selected parent before creating.", formParent
		}
		return fleetclient.Request{}, "choose a matching parent or clear the field.", formParent
	}
	if m.form.parent != nil {
		row := m.parentRow(*m.form.parent)
		if row == nil || m.form.parentTarget == nil || !slices.Contains(row.Session.LiveTargets, *m.form.parentTarget) {
			return fleetclient.Request{}, "selected parent changed · choose it again or clear the field", formParent
		}
	}
	if refusal := m.hostRefusal(); refusal != "" {
		return fleetclient.Request{}, refusal, formCreate
	}
	launch := m.form.launch
	profile := m.draftProfile()
	if launch.kind != fleetclient.LaunchTerminal {
		if profile.Key == "" || launch.kind != fleetclient.LaunchAgent {
			return fleetclient.Request{}, "choose a profile on " + label, formProfile
		}
		if !launch.mode.Valid() || !profile.Supports(launch.mode) {
			return fleetclient.Request{}, cmp.Or(profileUnavailable(profile), "choose an available interface for "+profile.Key), formInterface
		}
		if launch.mode == api.LaunchNative && m.form.retained != nil && m.form.retained.row.Archived {
			return fleetclient.Request{}, "choose managed to restore an archived conversation", formInterface
		}
		if launch.mode == api.LaunchNative && m.form.send.hasDraft() {
			return fleetclient.Request{}, "choose managed to edit or send the initial message", formInterface
		}
	}
	if refusal := m.foldRoom(m.fold); refusal != "" {
		return fleetclient.Request{}, refusal, formCreate
	}
	if refusal := m.attachRefusal(); refusal != "" {
		return fleetclient.Request{}, refusal, formCreate
	}
	id, err := machine.Parse(m.form.machine.Handle)
	if err != nil {
		return fleetclient.Request{}, "invalid destination machine; nothing was sent.", formMachine
	}
	request := fleetclient.Request{Operation: "start", Interface: launch.mode, Kind: launch.kind, MachineID: id, Profile: launch.profile, Name: m.form.name, CWD: cwd, Group: groupLabel, LiveParent: m.form.parentTarget, Interactive: launch.mode == api.LaunchManaged && m.form.parent == nil}
	if launch.kind == fleetclient.LaunchAgent && m.form.retained == nil {
		if launch.account != profile.AccountScope {
			return fleetclient.Request{}, "the selected profile account changed · choose it again", formProfile
		}
		if profile.Provider != "" && !api.ValidSHA256(launch.account) {
			return fleetclient.Request{}, "the selected profile account is unavailable", formProfile
		}
		request.ExpectedAccount = launch.account
		if options := m.form.options; launch.mode == api.LaunchManaged && options != nil {
			if !options.matches(m.form.machine.Handle, m.newThreadCWD(), launch) {
				return fleetclient.Request{}, "launch settings changed · ctrl-e to review", formProfile
			}
			request.Model, request.Effort = &options.Model, &options.Effort
			request.DefaultsRevision = options.revision
		}
	}
	request.NewWorktree, request.Scratch = m.form.newWorktree, m.form.scratch
	paths := m.form.activePaths()
	if paths.pending != "" && !paths.canKeep() {
		return fleetclient.Request{}, "enter a distinct absolute directory", formPaths
	}
	if selected := paths.selected(); len(selected) > 0 {
		scope := m.draftPathsScope()
		if scope.account == "" || request.ExpectedAccount != "" && request.ExpectedAccount != scope.account {
			return fleetclient.Request{}, "the selected profile account is unavailable for these directories", formProfile
		}
		request.ExpectedAccount = scope.account
		if request.NewWorktree {
			request.WorktreeRepositories = selected
		} else {
			request.AdditionalDirectories = selected
			request.TrustAdditionalDirs = m.form.trustedExtraDirs == scope
		}
	}
	if selected := m.form.retained; selected != nil {
		scope, _ := m.retainedScope()
		row := selected.row
		if scope != selected.scope || row.CWD != cwd {
			return fleetclient.Request{}, "saved conversation selection changed · choose again", formProfile
		}
		if request.NewWorktree {
			if row.Archived {
				return fleetclient.Request{}, "choose an active saved conversation to fork", formProfile
			}
			request.ForkFrom = &row.Conversation
		} else {
			request.SelectedRetained = true
			request.Conversation = &row.Conversation
		}
		request.Profile = scope.profile
		request.EnrollmentScope = api.EnrollmentScope(profile.AccountScope)
		request.ExpectedAccount = row.Conversation.Account
		request.RestoreArchive = row.Archived
	}
	return request, "", formCreate
}

func (m *model) advanceChoice() (string, string) {
	switch m.field {
	case formInterface:
		profile := m.draftProfile()
		if profile.Key != "" && len(interfaceChoices(profile)) == 0 {
			return "", cmp.Or(profileUnavailable(profile), "no supported launch interface")
		}
		if m.form.launch.mode == "" && len(interfaceChoices(profile)) > 0 {
			return "", "choose an interface with ← or →"
		}
		return "", ""
	case formDirectory:
		return m.directoryAcceptance()
	case formParent:
		switch choice := m.parentSelection.choice; {
		case choice == nil:
			return "", "choose a matching parent or clear the field."
		case *choice != (api.SessionRef{}) && m.parentRow(*choice) == nil:
			return "", "selected parent is unavailable. choose a parent or clear the field."
		}
		return "", ""
	case formGroup:
		label, err := m.groupSelection.accept(m.form.group, m.groupChoices(m.form.group))
		if err != nil {
			return "", group.ErrInvalid.Error()
		}
		return label, ""
	default:
		return "", ""
	}
}

func (m *model) advanceForm() tea.Cmd {
	switch m.field {
	case formDirectory:
		directory, _ := m.directoryAcceptance()
		if m.form.directory != directory {
			m.form.retained = nil
		}
		m.form.directory = directory
		m.clearDirectorySearch()
	case formParent:
		choice := *m.parentSelection.choice
		m.form.parent, m.form.parentTarget, m.form.parentQuery = nil, nil, ""
		if choice != (api.SessionRef{}) {
			endpoint, err := m.exactParentRow(m.parentRow(choice))
			if err != nil {
				m.fail(err.Error())
				return nil
			}
			m.form.parent, m.form.parentTarget = &choice, &endpoint.Target
		}
	case formGroup:
		m.form.group, _ = m.advanceChoice()
	}
	return m.stepForm(1)
}

func (m *model) stepForm(step int) tea.Cmd {
	next := m.field
	for {
		next = (next + step + formCreate + 1) % (formCreate + 1)
		if m.showsDraftField(next) {
			return m.focusForm(next)
		}
	}
}

func (m *model) draftPathsScope() retainedScope {
	if m.form.launch.mode == api.LaunchManaged {
		scope, _ := m.retainedScope()
		if scope.provider == "Codex" || scope.provider == "Claude" {
			return scope
		}
	}
	return retainedScope{}
}

func (m *model) showsDraftField(field int) bool {
	switch field {
	case formProfile, formInterface:
		return m.form.launch.kind != fleetclient.LaunchTerminal
	case formPaths:
		return m.draftPathsScope().account != ""
	default:
		return true
	}
}

func (m *model) focusForm(field int) tea.Cmd {
	if m.field == formDirectory && field != formDirectory && m.searchState == directorySearchLoading {
		m.clearDirectorySearch()
	}
	m.field = field
	m.startCandidate()
	if field == formDirectory && m.searchState == directorySearchIdle && len(m.searchDirectories) == 0 {
		if _, terms, problem := parseDirectoryDraft(m.form.directory); problem == "" && len(terms) == 0 {
			m.defaultDirectories()
		} else {
			return m.searchDirectory()
		}
	}
	return nil
}

// A focused group or parent starts its candidate at the accepted value, so tab
// alone changes nothing; typed parent text starts it at the first match.
func (m *model) startCandidate() {
	switch {
	case m.field == formGroup:
		m.groupSelection.prefill(m.form.group, m.groupChoices(m.form.group))
	case m.field == formParent && m.form.parentQuery == "":
		m.parentSelection.choice = cmp.Or(m.form.parent, &api.SessionRef{})
	case m.field == formParent:
		m.parentSelection.choice = nil
		if choices := m.parentChoices(m.form.parentQuery, nil); len(choices) > 0 {
			m.parentSelection.choice = &choices[0]
		}
	}
}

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

func (m *model) chooseForm(direction int) tea.Cmd {
	switch m.field {
	case formDirectory:
		m.directorySelection.cycle(m.searchDirectories, direction < 0)
	case formParent:
		m.parentSelection.cycle(m.parentChoices(m.form.parentQuery, nil), direction < 0)
	case formGroup:
		m.groupSelection.cycle(m.groupChoices(m.form.group), direction < 0)
	case formProfile, formInterface:
		peer := m.draftPeer()
		if peer == nil || m.field == formInterface && !peer.OK {
			return nil
		}
		launch := m.form.launch
		profile := m.draftProfile()
		if m.field == formProfile {
			launch.kind = fleetclient.LaunchAgent
			launch.profile = cycleChoice(profileChoices(peer.Profiles), profile.Key, direction)
			for _, p := range peer.Profiles {
				if p.Key == launch.profile {
					launch.account = p.AccountScope
					if !p.Supports(launch.mode) {
						launch.mode = ""
					}
					break
				}
			}
		} else {
			launch.mode = cycleChoice(interfaceChoices(profile), launch.mode, direction)
		}
		if launch == m.form.launch {
			return nil
		}
		if m.form.retained != nil && m.form.retained.scope.profile != launch.profile {
			m.form.retained = nil
		}
		m.form.launch, m.form.options, m.form.defaults = launch, nil, nil
		m.form.extraDirs, m.form.worktreeRepos, m.form.trustedExtraDirs = directoryDraftList{}, directoryDraftList{}, retainedScope{}
		m.form.newWorktree, m.form.scratch = false, false
		return nil
	case formMachine:
		previous := m.form.machine.Handle
		m.cycleMachine(direction)
		if m.form.machine.Handle != previous {
			m.form.extraDirs, m.form.worktreeRepos, m.form.trustedExtraDirs = directoryDraftList{}, directoryDraftList{}, retainedScope{}
			m.form.newWorktree, m.form.scratch = false, false
			m.form.retained = nil
			m.form.directory = ""
			if m.form.launch.kind == fleetclient.LaunchAgent {
				profile := m.draftProfile()
				if !profile.Supports(m.form.launch.mode) {
					m.form.launch.mode = ""
				}
			}
			m.defaultDirectories()
			m.form.options, m.form.defaults = nil, nil
		}
	}
	return nil
}

func (m *model) draftText() string {
	switch m.field {
	case formName:
		return m.form.name
	case formDirectory:
		return m.form.directory
	case formParent:
		return m.form.parentQuery
	case formGroup:
		return m.form.group
	case formPaths:
		return m.form.activePaths().pending
	default:
		return ""
	}
}

func (m *model) setDraftText(value string) tea.Cmd {
	switch m.field {
	case formName:
		m.form.name = value
	case formDirectory:
		if m.form.directory != value {
			m.form.scratch = false
			m.form.retained = nil
		}
		m.form.directory = value
		return m.searchDirectory()
	case formParent:
		m.form.parentQuery = value
		m.startCandidate()
	case formGroup:
		m.form.group = value
		m.groupSelection.reset(value, m.groupChoices(value))
	case formPaths:
		m.form.activePaths().pending = value
		if !m.form.newWorktree {
			m.form.trustedExtraDirs = retainedScope{}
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
	if v := m.form.defaults; v != nil && v.editor != nil {
		return m.newThreadEditorKeys()
	}
	if p := m.form.send; p != nil && p.open {
		return m.initialPromptKeys()
	}
	if m.form.agentLaunch != "" {
		return []key{
			{keys: []string{"enter"}, show: "enter", label: "check launch", rank: 1,
				act: func(m *model) tea.Cmd {
					for _, run := range m.launches {
						if run.draft.ID == m.form.agentLaunch {
							return m.settleForegroundLaunch(run)
						}
					}
					return nil
				}},
			{keys: []string{"esc"}, show: "esc", label: "park launch", keep: true,
				act: func(m *model) tea.Cmd {
					return m.parkCreateDraft("launch parked · N checks the same launch")
				}},
		}
	}

	advance := key{keys: []string{"tab", "enter"}, keepsResult: true, show: "tab", label: "next", rank: 1,
		can: func(m *model) string { _, refusal := m.advanceChoice(); return refusal },
		act: (*model).advanceForm}
	keys := []key{advance,
		{keys: []string{"shift+tab"}, keepsResult: true, show: "shift-tab", label: "back", rank: 3,
			act: func(m *model) tea.Cmd { return m.stepForm(-1) }},
		{keys: []string{"esc"}, show: "esc", label: "cancel", keep: true,
			act: func(m *model) tea.Cmd {
				if p := m.form.send; p != nil {
					p.releaseFiles()
					m.form.send = nil
				}
				m.fold = fold{}
				m.clearDirectorySearch()
				return nil
			}},
	}
	if m.form.launch.mode == api.LaunchManaged && m.form.retained == nil {
		if scope, _ := m.retainedScope(); scope.provider != "" || m.form.launch.profile == "" {
			keys = append(keys, key{keys: []string{"ctrl+p"}, show: "ctrl-p", label: "initial message", rank: 2, act: (*model).openInitialPrompt})
		}
		keys = append(keys, key{keys: []string{"ctrl+e"}, show: "ctrl-e", label: "new-thread settings", keep: true, act: (*model).openNewThreadEditor})
	}
	if m.field == formPaths {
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
					if !m.form.newWorktree {
						m.form.trustedExtraDirs = retainedScope{}
					}
					return nil
				}})
		if scope := m.draftPathsScope(); !m.form.newWorktree && scope.provider == "Claude" && (paths.pending != "" || len(paths.kept) != 0) {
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
	placements := m.draftProfile().Placements[m.form.launch.mode]
	canWorktree := slices.Contains(placements, api.PlacementWorktree)
	if m.field == formDirectory && (m.form.retained == nil || !m.form.retained.row.Archived) {
		if m.form.retained == nil && slices.Contains(placements, api.PlacementScratch) {
			label := "no project"
			if m.form.scratch {
				label = "choose a folder"
			}
			keys = append(keys, key{keys: []string{"alt+s"}, show: "alt-s", label: label, rank: 2,
				act: func(m *model) tea.Cmd {
					m.form.scratch, m.form.newWorktree = !m.form.scratch, false
					return nil
				}})
		}
		if canWorktree {
			label := "new worktree"
			if m.form.retained != nil {
				label = "fork in a new worktree"
			}
			if m.form.newWorktree {
				label = "use this checkout"
			}
			keys = append(keys, key{keys: []string{"ctrl+w"}, show: "ctrl-w", label: label, rank: 2,
				act: func(m *model) tea.Cmd {
					m.form.newWorktree, m.form.scratch = !m.form.newWorktree, false
					return nil
				}})
		}
	}
	if m.field == formDirectory && canWorktree {
		keys = append(keys, key{keys: []string{"ctrl+t"}, show: "ctrl-t", label: "browse worktrees", rank: 2,
			can: func(m *model) string {
				cwd, _, _ := parseDirectoryDraft(m.form.directory)
				if m.form.directory == "" || cwd == "" {
					return "choose a repository directory"
				}
				return m.foldRoom(fold{kind: foldConversations})
			},
			act: (*model).openWorktrees})
	}
	if m.form.retained != nil {
		keys = append(keys, key{keys: []string{"ctrl+n"}, show: "ctrl-n", label: "new conversation", rank: 3,
			act: func(m *model) tea.Cmd {
				m.form.retained = nil
				return nil
			}})
	}
	switch m.field {
	case formCreate:
		keys[0].keys, keys[0].rank = []string{"tab"}, 2
		request, refusal, field := m.draftRequest()
		keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: m.draftCreateLabel(), rank: 1,
			can: func(*model) string { return refusal },
			onRefusal: func(m *model) {
				m.field = field
				m.startCandidate()
			},
			act: func(m *model) tea.Cmd {
				if request.Interface == api.LaunchManaged && m.form.send.hasDraft() {
					return m.submitInitialPrompt(false)
				}
				if request.Kind == fleetclient.LaunchAgent {
					peer := m.draftPeer()
					if peer == nil || peer.LifecycleAuthority == nil {
						m.fail("host state unavailable · select the machine again")
						return nil
					}
					request.LaunchEnrollment = peer.LifecycleAuthority.Enrollment
					request.ID = (api.OperationKey{Incarnation: peer.LifecycleAuthority.StoreIncarnation, ID: newUUID()}).String()
					profile := m.draftProfile()
					if request.Interface == api.LaunchManaged && profile.Provider == "Claude" {
						account := profile.AccountScope
						if !api.ValidSHA256(account) {
							m.fail("the selected Claude account could not be verified")
							return nil
						}
						return m.inspectCreateWorkspace(request, account)
					}
					return m.submitDraftLaunches([]fleetclient.Request{request}, "", nil, false)
				}
				return m.execute(request, m.form.machine.Label)
			}})
	case formMachine, formProfile, formInterface, formDirectory, formGroup, formParent:
		keys = append(keys,
			key{keys: []string{"left"}, keepsResult: true, show: "←→", label: "choose", rank: 2,
				act: func(m *model) tea.Cmd { return m.chooseForm(-1) }},
			key{keys: []string{"right"}, keepsResult: true, act: func(m *model) tea.Cmd { return m.chooseForm(1) }},
		)
	}
	if m.field >= formName && m.field < formCreate {
		keys = append(keys, key{keys: []string{"backspace"}, keepsResult: true, act: (*model).backspace})
	}
	switch m.field {
	case formDirectory, formGroup, formParent:
		keys = append(keys, key{keys: []string{"ctrl+u"}, show: "ctrl-u", label: "clear", rank: 4,
			act: func(m *model) tea.Cmd {
				// Erased parent text leaves the accepted parent; clearing drops it.
				if m.field == formParent {
					m.form.parent, m.form.parentTarget = nil, nil
				}
				return m.setDraftText("")
			}})
	}
	return keys
}

func (m *model) terminalKeys() []key {
	request, refusal, _ := m.draftRequest()
	return []key{
		{keys: []string{"p"}, show: "p", label: "choose parent", rank: 3,
			act: func(m *model) tea.Cmd {
				return m.openDraft(m.form, formParent, false)
			}},

		{keys: []string{"enter"}, show: "enter", label: "create", rank: 1, can: func(*model) string { return refusal },
			act: func(m *model) tea.Cmd {
				m.fold = fold{}
				return m.execute(request, m.form.machine.Label)
			}},
		{keys: []string{"left"}, keepsResult: true, show: "←→", label: "machine", rank: 2,
			act: func(m *model) tea.Cmd { m.cycleMachine(-1); return nil }},
		{keys: []string{"right"}, keepsResult: true,
			act: func(m *model) tea.Cmd { m.cycleMachine(1); return nil }},
		{keys: []string{"esc", "q"}, show: "esc", label: "cancel", keep: true,
			act: func(m *model) tea.Cmd { m.fold = fold{}; return nil }},
	}
}

func (m *model) cycleMachine(direction int) {
	var choices []int
	for index, peer := range m.peers {
		if peer.OK || m.fold.kind == foldTerminal || m.fold.kind == foldDraft {
			choices = append(choices, index)
		}
	}
	if index := cycleChoice(choices, m.peerIndex(m.form.machine.Handle), direction); index >= 0 {
		peer := m.peers[index]
		m.form.machine = fleetclient.Machine{Label: peer.Label, Handle: peer.Machine}
	}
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

func (m *model) clearDirectorySearch() {
	if m.searchCancel != nil {
		m.searchCancel()
		m.searchCancel = nil
	}
	m.searchRevision++
	m.searchState, m.searchDirectories, m.directorySelection.choice = directorySearchIdle, nil, nil
	m.searchProblem, m.searchOmitted = "", false
}

func (m *model) searchDirectory() tea.Cmd {
	m.clearDirectorySearch()
	_, terms, problem := parseDirectoryDraft(m.form.directory)
	m.fail(problem)
	if problem != "" || len(terms) == 0 || m.blurred {
		return nil
	}
	if refusal := m.hostRefusal(); refusal != "" {
		m.fail(refusal)
		return nil
	}
	m.searchState = directorySearchLoading
	ctx, cancel := context.WithCancel(m.ctx)
	m.searchCancel = cancel
	client, machine, revision := m.client, m.form.machine.Handle, m.searchRevision
	return func() tea.Msg {
		defer cancel()
		timer := time.NewTimer(150 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			return searchMsg{machine: machine, revision: revision, result: client.SearchDirectories(ctx, machine, terms)}
		}
	}
}

// Suggestions never edit the query. Advancing accepts the current choice once.
func (m *model) directoryAcceptance() (string, string) {
	draft := m.form.directory
	_, terms, problem := parseDirectoryDraft(draft)
	if problem != "" {
		return "", problem
	}
	if choice, _, selected := m.directorySelection.current(m.searchDirectories); selected {
		return choice, ""
	}
	if len(terms) == 0 {
		return draft, ""
	}
	if m.searchState == directorySearchLoading {
		return "", m.directoryStatus()
	}
	return "", "choose a matching directory"
}

func (m *model) directoryStatus() string {
	_, terms, problem := parseDirectoryDraft(m.form.directory)
	if problem != "" || len(terms) == 0 {
		return problem
	}
	if refusal := m.hostRefusal(); refusal != "" {
		return refusal
	}
	switch m.searchState {
	case directorySearchIdle:
		return "choose a matching directory"
	case directorySearchLoading:
		return "searching…"
	case directorySearchFailed:
		return m.searchProblem
	case directorySearchReady:
		if len(m.searchDirectories) == 0 {
			return "no matching directories"
		}
		if m.searchOmitted {
			return "some directories are not shown"
		}
		return ""
	default:
		panic("invalid directory search state")
	}
}
