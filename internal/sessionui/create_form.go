package sessionui

import (
	"cmp"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview/identity"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
)

type formField int

const (
	formMachine formField = iota
	formProfile
	formInterface
	formDirectory
	formGroup
	formParent
	formName
	formPaths
	formFieldCount
)

type createTarget interface{ createTarget() }
type terminalTarget struct{}
type agentTarget struct {
	profile       string
	mode          api.LaunchMode
	enrollment    api.EnrollmentScope
	copiedAccount api.AccountBinding
}

func (terminalTarget) createTarget() {}
func (agentTarget) createTarget()    {}

func (a agentTarget) matchesCopiedAccount(profile api.Profile) bool {
	if a.copiedAccount == (api.AccountBinding{}) {
		return true
	}
	scope := profile.AccountScope
	if a.copiedAccount.OwnerHome() {
		scope = profile.ManagedAccountScope
	}
	return scope == a.copiedAccount.Scope()
}

type createPlace interface{ createPlace() }
type folder struct {
	path     string
	worktree bool
}
type scratch struct{ from folder }

func (folder) createPlace()  {}
func (scratch) createPlace() {}

type directorySearch interface{ directorySearch() }
type searchIdle struct{}
type searchLoading struct{ revision int }
type searchReady struct {
	directories []string
	omitted     bool
}
type searchFailed struct{ problem string }

func (searchIdle) directorySearch()    {}
func (searchLoading) directorySearch() {}
func (searchReady) directorySearch()   {}
func (searchFailed) directorySearch()  {}

type formValue interface{ formValue() }
type textValue string
type parentValue api.SessionRef
type terminalValue struct{}
type scratchValue struct{}

func (textValue) formValue()     {}
func (parentValue) formValue()   {}
func (terminalValue) formValue() {}
func (scratchValue) formValue()  {}

type formCandidate struct {
	key           formValue
	label, reason string
	words         string // what typing matches when the label is a profile's mark
}

type createForm struct {
	machine                  fleetclient.Machine
	target                   createTarget
	place                    createPlace
	group                    group.Label
	groupAccepted            bool
	parent                   api.SessionRef
	name                     field
	extraDirs, worktreeRepos directoryDraftList
	trustedExtraDirs         retainedScope
	focus                    formField
	filter                   field
	pick                     fieldSelection[formValue]
	search                   directorySearch
}

type createWorld struct {
	retained    func(string) *api.HostIdentity
	peers       []fleetclient.Peer
	viewGroup   group.Label
	directories map[string]string
}

func (w createWorld) peer(handle string) *fleetclient.Peer {
	if i := slices.IndexFunc(w.peers, func(p fleetclient.Peer) bool { return p.Machine == handle }); i >= 0 {
		return &w.peers[i]
	}
	return nil
}

func (f createForm) agent() agentTarget {
	a, _ := f.target.(agentTarget)
	return a
}

func (f createForm) checkout() folder {
	switch p := f.place.(type) {
	case scratch:
		return p.from
	case folder:
		return p
	default:
		return folder{path: "~"}
	}
}

func (f createForm) isScratch() bool {
	_, ok := f.place.(scratch)
	return ok
}

func (f *createForm) activePaths() *directoryDraftList {
	if f.checkout().worktree {
		return &f.worktreeRepos
	}
	return &f.extraDirs
}

func (f createForm) profile(w createWorld) api.Profile {
	if p := w.peer(f.machine.Handle); p != nil {
		if i := slices.IndexFunc(p.Profiles, func(p api.Profile) bool { return p.Key == f.agent().profile }); i >= 0 {
			return p.Profiles[i]
		}
	}
	return api.Profile{}
}

func (f createForm) supportsPlacement(w createWorld, place api.WorkspacePlacement) bool {
	return slices.Contains(f.profile(w).Placements[f.agent().mode], place)
}

func (f createForm) pathScope(w createWorld) retainedScope {
	p := f.profile(w)
	if p.ExtraDirectories[f.agent().mode].Allowed() {
		return retainedScope{f.machine.Handle, p.Key, p.Provider, p.RetainedAccountScope()}
	}
	return retainedScope{}
}

func (f createForm) fieldPresent(w createWorld, field formField) bool {
	switch field {
	case formInterface:
		return f.agent().profile != ""
	case formPaths:
		return f.pathScope(w).account != ""
	default:
		return true
	}
}

func defaultTarget(peer *fleetclient.Peer) createTarget {
	if peer == nil || len(peer.Profiles) == 0 {
		return terminalTarget{}
	}
	p := peer.Profiles[0]
	for _, candidate := range peer.Profiles {
		if len(candidate.Interfaces) > 0 && api.ValidSHA256(candidate.AccountScope) {
			p = candidate
			break
		}
	}
	return agentTarget{profile: p.Key, mode: preferredInterface(p, api.LaunchManaged), enrollment: api.EnrollmentScope(p.AccountScope)}
}

func preferredInterface(p api.Profile, current api.LaunchMode) api.LaunchMode {
	if !p.Supports(current) {
		if modes := interfaceChoices(p); len(modes) > 0 {
			return modes[0]
		}
	}
	return current
}

func preferredDirectory(w createWorld, handle string) string {
	if path := w.directories[handle]; path != "" {
		return path
	}
	if paths := knownFolders(w.peer(handle)); len(paths) > 0 {
		return paths[0]
	}
	return "~"
}

func openCreateForm(w createWorld, f createForm) createForm {
	if f.target == nil {
		f.target = defaultTarget(w.peer(f.machine.Handle))
	} else if a := f.agent(); a.profile != "" && a.enrollment == "" {
		a.enrollment = api.EnrollmentScope(f.profile(w).AccountScope)
		f.target = a
	}
	if f.place == nil {
		f.place = folder{path: preferredDirectory(w, f.machine.Handle)}
	}
	if !f.groupAccepted {
		f.group = directoryGroup(w, f.machine.Handle, f.checkout().path)
	}
	f.search, f.focus = searchIdle{}, formDirectory
	for _, field := range []formField{formMachine, formProfile, formInterface} {
		if f.fieldPresent(w, field) && f.current(w, field).reason != "" {
			f.focus = field
			break
		}
	}
	return f
}

func knownFolders(peer *fleetclient.Peer) []string {
	if peer == nil || !peer.OK {
		return nil
	}
	counts := make(map[string]int)
	for _, row := range peer.Sessions {
		if row.CWD != "" && row.CWD != "~" {
			counts[row.CWD]++
		}
	}
	paths := make([]string, 0, len(counts))
	for path := range counts {
		paths = append(paths, path)
	}
	slices.SortFunc(paths, func(a, b string) int {
		return cmp.Or(cmp.Compare(counts[b], counts[a]), strings.Compare(a, b))
	})
	return paths
}

func directoryGroup(w createWorld, handle, directory string) group.Label {
	counts := map[group.Label]int{}
	var best group.Label
	if p := w.peer(handle); p != nil && p.OK {
		for _, row := range p.Sessions {
			if row.CWD == directory {
				counts[row.Group]++
				if counts[row.Group] > counts[best] || counts[row.Group] == counts[best] && group.Compare(row.Group, best) < 0 {
					best = row.Group
				}
			}
		}
	}
	if counts[best] != 0 {
		return best
	}
	return w.viewGroup
}

func containsWords(text string, words []string) bool {
	return !slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(text, word) })
}

func parentCandidates(peers []fleetclient.Peer, query string) []formCandidate {
	var result []formCandidate
	if query == "" {
		result = append(result, formCandidate{key: parentValue{}, label: "—"})
	}
	terms := strings.Fields(strings.ToLower(query))
	for _, peer := range peers {
		if !peer.OK {
			continue
		}
		for _, s := range peer.Sessions {
			label := s.Name + " on " + peer.Label
			if !s.ParentUnresolved && containsWords(strings.ToLower(label), terms) {
				result = append(result, formCandidate{key: parentValue(s.Ref.SessionRef()), label: label})
			}
		}
	}
	return result
}

func (w createWorld) machineChoice(machine fleetclient.Machine, peer *fleetclient.Peer) formCandidate {
	c := formCandidate{key: textValue(machine.Handle), label: machine.Label}
	switch {
	case peer != nil && (peer.OK || w.retained != nil && w.retained(peer.Machine) != nil):
	case peer != nil && !peer.ObservedAt.IsZero():
		c.reason = "stale"
	default:
		c.reason = "unavailable"
	}
	return c
}

func profileChoice(p api.Profile) formCandidate {
	id := identity.Configured(p.Provider, p.Label)
	c := formCandidate{key: textValue(p.Key), label: id.Mark(), words: id.Words()}
	if len(p.Interfaces) == 0 {
		c.reason = cmp.Or(profileUnavailable(p), "unavailable")
	}
	return c
}

func interfaceChoice(p api.Profile, mode api.LaunchMode) formCandidate {
	c := formCandidate{key: textValue(mode), label: string(mode)}
	if !p.Supports(mode) {
		c.reason = cmp.Or(api.ProfileUnavailableText(p.Unavailable[mode]), "unavailable")
	}
	return c
}

func (f createForm) current(w createWorld, field formField) formCandidate {
	switch field {
	case formMachine:
		return w.machineChoice(f.machine, w.peer(f.machine.Handle))
	case formProfile:
		if a := f.agent(); a.profile != "" {
			if p := f.profile(w); p.Key != "" {
				choice := profileChoice(p)
				if !a.matchesCopiedAccount(p) {
					choice.reason = "profile account changed · use new session"
				} else if p.Provider != "" && (a.enrollment != api.EnrollmentScope(p.AccountScope) || !api.ValidSHA256(p.AccountScope)) {
					choice.reason = "the selected profile account changed · choose it again"
				}
				return choice
			}
			return formCandidate{key: textValue(a.profile), label: "profile unavailable", reason: "choose a profile"}
		}
		return formCandidate{key: terminalValue{}, label: "terminal"}
	case formInterface:
		if a := f.agent(); a.profile != "" {
			return interfaceChoice(f.profile(w), a.mode)
		}
		return formCandidate{key: textValue(""), label: "—"}
	case formDirectory:
		if f.isScratch() {
			return formCandidate{key: scratchValue{}, label: "no project · new scratch folder"}
		}
		path := f.checkout().path
		return formCandidate{key: textValue(path), label: path}
	case formGroup:
		return formCandidate{key: textValue(f.group.String()), label: groupDraftDisplay(f.group.String())}
	case formParent:
		key := parentValue(f.parent)
		if f.parent == (api.SessionRef{}) {
			return formCandidate{key: key, label: "—"}
		}
		if p := w.peer(f.parent.Machine); p != nil && p.OK {
			for _, row := range p.Sessions {
				if !row.ParentUnresolved && row.Ref.SessionRef() == f.parent {
					return formCandidate{key: key, label: row.Name + " on " + p.Label}
				}
			}
		}
		return formCandidate{key: key, label: f.parent.Handle(), reason: "unavailable"}

	default:
		panic("written field has no choices")
	}
}

func (f createForm) candidates(w createWorld) []formCandidate {
	peer := w.peer(f.machine.Handle)
	var out []formCandidate
	switch f.focus {
	case formMachine:
		for _, p := range w.peers {
			out = append(out, w.machineChoice(fleetclient.Machine{Label: p.Label, Handle: p.Machine}, &p))
		}
	case formProfile:
		if peer != nil {
			for _, p := range peer.Profiles {
				out = append(out, profileChoice(p))
			}
		}
		out = append(out, formCandidate{key: terminalValue{}, label: "terminal"})
	case formInterface:
		p := f.profile(w)
		for _, mode := range interfaceChoices(p) {
			out = append(out, interfaceChoice(p, mode))
		}
	case formDirectory:
		path, terms, problem := parseDirectoryDraft(f.filter.text())
		if problem != "" {
			return nil
		}
		if f.filter.text() != "" && path != "" {
			return []formCandidate{{key: textValue(path), label: path}}
		}
		paths := knownFolders(peer)
		if f.filter.text() == "" {
			if !f.isScratch() {
				paths = slices.DeleteFunc(paths, func(path string) bool { return path == f.checkout().path })
			}
			paths = append(paths[:min(4, len(paths))], "~")
		} else {
			if path := w.directories[f.machine.Handle]; path != "" && !slices.Contains(paths, path) {
				paths = append(paths, path)
			}
			for i := range terms {
				terms[i] = strings.ToLower(terms[i])
			}
			paths = slices.DeleteFunc(paths, func(path string) bool { return !containsWords(strings.ToLower(path), terms) })
			if s, ok := f.search.(searchReady); ok {
				for _, path := range s.directories {
					if !slices.Contains(paths, path) {
						paths = append(paths, path)
					}
				}
			}
		}
		for _, path := range paths {
			out = append(out, formCandidate{key: textValue(path), label: path})
		}
	case formGroup:
		for _, c := range groupChoices(f.filter.text(), fleetclient.ObservedGroups(w.peers)) {
			if f.filter.text() == "" || !c.label.IsUnassigned() {
				out = append(out, formCandidate{key: textValue(c.label.String()), label: groupDraftDisplay(c.label.String())})
			}
		}
	case formParent:
		out = parentCandidates(w.peers, f.filter.text())
	default:
		return nil
	}
	if f.filter.text() != "" {
		if f.focus <= formInterface {
			return rankChoices(f.filter.text(), out, func(c formCandidate) string { return cmp.Or(c.words, c.label) })
		}
		return out
	}
	current := f.current(w, f.focus)
	if f.focus == formDirectory || f.focus == formGroup {
		out = slices.DeleteFunc(out, func(c formCandidate) bool { return c.key == current.key })
	} else if slices.ContainsFunc(out, func(c formCandidate) bool { return c.key == current.key }) {
		return out
	}
	return append([]formCandidate{current}, out...)
}

func (f createForm) chosen(w createWorld, choices []formCandidate) (formCandidate, bool) {
	pick := f.pick.choice
	if pick != nil {
		if i := slices.IndexFunc(choices, func(c formCandidate) bool { return c.key == *pick }); i >= 0 {
			return choices[i], true
		}
	}
	if f.filter.text() == "" {
		return f.current(w, f.focus), true
	}
	if len(choices) > 0 {
		return choices[0], true
	}
	return formCandidate{}, false
}

func (f createForm) refreshPick(w createWorld) createForm {
	if f.filter.text() != "" {
		if picked, ok := f.chosen(w, f.candidates(w)); ok {
			f.pick.choice = &picked.key
		} else {
			f.pick.choice = nil
		}
	}
	return f
}

func (f createForm) move(w createWorld, step int) createForm {
	choices := f.candidates(w)
	if picked, ok := f.chosen(w, choices); ok {
		f.pick.choice = &picked.key
	}
	keys := make([]formValue, len(choices))
	for i, c := range choices {
		keys[i] = c.key
	}
	f.pick.cycle(keys, step < 0)
	return f
}

func (f *createForm) input() *field {
	switch f.focus {
	case formName:
		return &f.name
	case formPaths:
		return &f.activePaths().pending
	default:
		return &f.filter
	}
}

func (f createForm) afterInput(w createWorld) (createForm, bool) {
	switch f.focus {
	case formName:
	case formPaths:
		if !f.checkout().worktree {
			f.trustedExtraDirs = retainedScope{}
		}
	default:
		f.pick.choice, f.search = nil, searchIdle{}
		f = f.refreshPick(w)
		if f.focus == formDirectory {
			_, terms, _ := parseDirectoryDraft(f.filter.text())
			return f, len(terms) != 0
		}
	}
	return f, false
}

func (f createForm) admitted(machine, text string, revision int, reply directorySearch) (createForm, bool) {
	loading, ok := f.search.(searchLoading)
	if !ok || f.machine.Handle != machine || f.filter.text() != text || loading.revision != revision {
		return f, false
	}
	f.search = reply
	return f, true
}

func (f createForm) pickValue(w createWorld, field formField, value formValue) createForm {
	if field == formGroup {
		f.groupAccepted = true
	}
	if f.current(w, field).key == value &&
		(field != formProfile || f.agent().enrollment == api.EnrollmentScope(f.profile(w).AccountScope)) {
		return f
	}
	switch field {
	case formMachine:
		p := w.peer(string(value.(textValue)))
		f.machine = fleetclient.Machine{Handle: p.Machine, Label: p.Label}
		f.extraDirs, f.worktreeRepos, f.trustedExtraDirs = directoryDraftList{}, directoryDraftList{}, retainedScope{}
		f.place = folder{path: preferredDirectory(w, p.Machine)}
		if !f.groupAccepted {
			f.group = directoryGroup(w, p.Machine, f.checkout().path)
		}
	case formProfile:
		f.extraDirs, f.worktreeRepos, f.trustedExtraDirs = directoryDraftList{}, directoryDraftList{}, retainedScope{}
		if _, terminal := value.(terminalValue); terminal {
			f.target = terminalTarget{}
		} else {
			f.target = agentTarget{profile: string(value.(textValue)), mode: cmp.Or(f.agent().mode, api.LaunchManaged)}
			a, p := f.agent(), f.profile(w)
			a.mode, a.enrollment = preferredInterface(p, a.mode), api.EnrollmentScope(p.AccountScope)
			f.target = a
		}
	case formInterface:
		a := f.agent()
		if mode := api.LaunchMode(value.(textValue)); mode != a.mode {
			a.mode, a.copiedAccount = mode, api.AccountBinding{}
		}
		f.target = a
	case formDirectory:
		f = f.setFolder(w, string(value.(textValue)))
	case formGroup:
		f.group, _ = group.ParseDraft(string(value.(textValue)))
	case formParent:
		f.parent = api.SessionRef(value.(parentValue))
	}
	if field == formProfile || field == formInterface {
		if f.isScratch() && !f.supportsPlacement(w, api.PlacementScratch) ||
			f.checkout().worktree && !f.supportsPlacement(w, api.PlacementWorktree) {
			f.place = folder{path: f.checkout().path}
		}
	}
	return f
}

func (f createForm) setFolder(w createWorld, path string) createForm {
	if !f.groupAccepted && path != f.checkout().path {
		f.group = directoryGroup(w, f.machine.Handle, path)
	}
	f.place = folder{path: path, worktree: f.checkout().worktree}
	return f
}

func (f createForm) leave(w createWorld, to formField) createForm {
	if f.focus == formGroup {
		f.groupAccepted = true
	}
	if f.focus < formName && f.fieldPresent(w, f.focus) &&
		(f.focus != formProfile || f.filter.text() != "" || f.pick.choice != nil) {
		if c, ok := f.chosen(w, f.candidates(w)); ok {
			f = f.pickValue(w, f.focus, c.key)
		}
	}
	f.focus, f.filter, f.pick.choice, f.search = to, field{}, nil, searchIdle{}
	return f
}

func (f createForm) choiceProblem() string {
	if f.focus == formDirectory {
		if _, _, problem := parseDirectoryDraft(f.filter.text()); problem != "" {
			return problem
		}
		switch s := f.search.(type) {
		case searchLoading:
			return "searching…"
		case searchFailed:
			return s.problem
		}
	}
	return "no matching " + [...]string{"machines", "profiles", "interfaces", "directories", "groups", "sessions"}[f.focus]
}

func (f createForm) request(w createWorld) (fleetclient.Request, formField, string) {
	for _, field := range []formField{formMachine, formProfile, formInterface, formParent} {
		if c := f.current(w, field); f.fieldPresent(w, field) && c.reason != "" {
			if field == formProfile && f.profile(w).Key == "" {
				return fleetclient.Request{}, field, c.reason
			}
			return fleetclient.Request{}, field, c.label + " · " + c.reason
		}
	}
	id, err := machine.Parse(f.machine.Handle)
	if err != nil {
		return fleetclient.Request{}, formMachine, "invalid destination machine; nothing was sent."
	}
	request := fleetclient.Request{Operation: "start", Kind: fleetclient.LaunchTerminal, MachineID: id, CWD: f.checkout().path, Name: f.name.text(), Group: f.group}
	if f.parent != (api.SessionRef{}) {
		request.Parent = &f.parent
	}
	if a, ok := f.target.(agentTarget); ok {
		request.Kind, request.Profile, request.Interface = fleetclient.LaunchAgent, a.profile, a.mode
		request.EnrollmentScope = a.enrollment
		request.ExpectedAccount, request.Interactive = string(a.enrollment), a.mode == api.LaunchManaged && request.Parent == nil
		request.NewWorktree, request.Scratch = f.checkout().worktree, f.isScratch()
		if request.NewWorktree && !f.supportsPlacement(w, api.PlacementWorktree) ||
			request.Scratch && !f.supportsPlacement(w, api.PlacementScratch) {
			return fleetclient.Request{}, formDirectory, "choose an existing folder"
		}
		if request.Scratch {
			request.CWD = ""
		}
	}
	if scope := f.pathScope(w); scope.account != "" {
		paths := f.activePaths()
		if paths.pending.text() != "" && !paths.canKeep() {
			return fleetclient.Request{}, formPaths, "enter a distinct absolute directory"
		}
		selected := paths.selected()
		if len(selected) > 0 && request.ExpectedAccount != scope.account {
			return fleetclient.Request{}, formProfile, "the selected profile account is unavailable for these directories"
		}
		if request.NewWorktree {
			request.WorktreeRepositories = selected
		} else if len(selected) > 0 {
			request.AdditionalDirectories, request.TrustAdditionalDirs = selected, f.trustedExtraDirs == scope
		}
	}
	return request, formMachine, ""
}
