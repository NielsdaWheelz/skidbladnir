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
	formTrust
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
type folder struct{ path string }
type scratch struct{ from folder }
type newWorktree struct{ source folder }

func (folder) createPlace()      {}
func (scratch) createPlace()     {}
func (newWorktree) createPlace() {}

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
type newWorktreeValue struct{}

func (textValue) formValue()        {}
func (parentValue) formValue()      {}
func (terminalValue) formValue()    {}
func (scratchValue) formValue()     {}
func (newWorktreeValue) formValue() {}

type formCandidate struct {
	key           formValue
	label, reason string
	words         string // what typing matches when the label is a profile's mark
}

type createForm struct {
	machine                                               fleetclient.Machine
	target                                                createTarget
	place                                                 createPlace
	group                                                 group.Label
	groupAccepted, profileSet, interfaceSet, directorySet bool
	parent                                                api.SessionRef
	name                                                  string
	extraDirs, worktreeRepos                              directoryDraftList
	focus                                                 formField
	text                                                  string
	pick                                                  fieldSelection[formValue]
	search                                                directorySearch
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
	case newWorktree:
		return p.source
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

func (f createForm) isWorktree() bool {
	_, ok := f.place.(newWorktree)
	return ok
}

func (f *createForm) activePaths() *directoryDraftList {
	if f.isWorktree() {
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

func (f createForm) retainedScope(w createWorld) (retainedScope, string) {
	if c := f.current(w, formMachine); c.reason != "" {
		return retainedScope{}, c.label + " · " + c.reason
	}
	p := f.profile(w)
	if p.Supports(api.LaunchManaged) && p.Provider != "" && p.RetainedAccountScope() != "" {
		return retainedScope{f.machine.Handle, p.Key, p.Provider, p.RetainedAccountScope()}, ""
	}
	return retainedScope{}, "saved conversations unavailable for this profile"
}

func (f createForm) fieldPresent(w createWorld, field formField) bool {
	switch field {
	case formInterface:
		return f.agent().profile != ""
	case formPaths:
		return f.pathScope(w).account != ""
	case formTrust:
		return false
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
	f.search, f.focus = searchIdle{}, formProfile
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
			return formCandidate{key: scratchValue{}, label: "scratch"}
		}
		if f.isWorktree() {
			return formCandidate{key: newWorktreeValue{}, label: "new worktree"}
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
		path, terms, problem := parseDirectoryDraft(f.text)
		if problem != "" {
			return nil
		}
		if f.text != "" && path != "" {
			return []formCandidate{{key: textValue(path), label: path}}
		}
		paths := knownFolders(peer)
		if f.text == "" {
			if !f.isScratch() {
				paths = slices.DeleteFunc(paths, func(path string) bool { return path == f.checkout().path })
			}
			paths = append(paths[:min(4, len(paths))], "~")
			if f.supportsPlacement(w, api.PlacementScratch) {
				out = append(out, formCandidate{key: scratchValue{}, label: "scratch"})
			}
			if f.supportsPlacement(w, api.PlacementWorktree) {
				out = append(out, formCandidate{key: newWorktreeValue{}, label: "new worktree"})
			}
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
		for _, c := range groupChoices(f.text, fleetclient.ObservedGroups(w.peers)) {
			if f.text == "" || !c.label.IsUnassigned() {
				out = append(out, formCandidate{key: textValue(c.label.String()), label: groupDraftDisplay(c.label.String())})
			}
		}
	case formParent:
		out = parentCandidates(w.peers, f.text)
	default:
		return nil
	}
	if f.text != "" {
		if f.focus <= formInterface {
			return rankChoices(f.text, out, func(c formCandidate) string { return cmp.Or(c.words, c.label) })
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
	if f.text == "" {
		return f.current(w, f.focus), true
	}
	if len(choices) > 0 {
		return choices[0], true
	}
	return formCandidate{}, false
}

func (f createForm) refreshPick(w createWorld) createForm {
	if f.text != "" {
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

func (f createForm) typed(w createWorld, text string) (createForm, bool) {
	switch f.focus {
	case formName:
		f.name = text
	case formPaths:
		f.activePaths().pending = text
	default:
		f.text, f.pick.choice, f.search = text, nil, searchIdle{}
		f = f.refreshPick(w)
		if f.focus == formDirectory {
			_, terms, _ := parseDirectoryDraft(text)
			return f, len(terms) != 0
		}
	}
	return f, false
}

func (f createForm) admitted(machine, text string, revision int, reply directorySearch) (createForm, bool) {
	loading, ok := f.search.(searchLoading)
	if !ok || f.machine.Handle != machine || f.text != text || loading.revision != revision {
		return f, false
	}
	f.search = reply
	return f, true
}

func (f createForm) pickValue(w createWorld, field formField, value formValue) createForm {
	switch field {
	case formGroup:
		f.groupAccepted = true
	case formProfile:
		f.profileSet = true
	case formInterface:
		f.interfaceSet = true
	case formDirectory:
		f.directorySet = true
	}
	worktree := f.isWorktree()
	if f.current(w, field).key == value &&
		(field != formProfile || f.agent().enrollment == api.EnrollmentScope(f.profile(w).AccountScope)) {
		return f
	}
	switch field {
	case formMachine:
		p := w.peer(string(value.(textValue)))
		f.machine = fleetclient.Machine{Handle: p.Machine, Label: p.Label}
		f.extraDirs, f.worktreeRepos = directoryDraftList{}, directoryDraftList{}
		a := f.agent()
		profile := f.profile(w)
		switch {
		case f.profileSet && profile.Key != "" && profile.Supports(preferredInterface(profile, a.mode)) && a.matchesCopiedAccount(profile):
			a.enrollment = api.EnrollmentScope(profile.AccountScope)
			a.mode = preferredInterface(profile, a.mode)
			f.target = a
		case f.profileSet && a.profile == "":
		default:
			f.target, f.profileSet, f.interfaceSet = defaultTarget(p), false, false
		}
		if !f.directorySet {
			f.place = folder{path: preferredDirectory(w, p.Machine)}
		}
		if !f.groupAccepted {
			f.group = directoryGroup(w, p.Machine, f.checkout().path)
		}
	case formProfile:
		f.extraDirs, f.worktreeRepos = directoryDraftList{}, directoryDraftList{}
		if _, terminal := value.(terminalValue); terminal {
			f.target = terminalTarget{}
		} else {
			mode := api.LaunchManaged
			if f.interfaceSet {
				mode = f.agent().mode
			}
			f.target = agentTarget{profile: string(value.(textValue)), mode: mode}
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
		switch value := value.(type) {
		case scratchValue:
			f.place = scratch{f.checkout()}
			if !f.groupAccepted {
				f.group = directoryGroup(w, f.machine.Handle, "")
			}
		case newWorktreeValue:
			f.place = newWorktree{f.checkout()}
		case textValue:
			f = f.setFolder(w, string(value))
		}
	case formGroup:
		f.group, _ = group.ParseDraft(string(value.(textValue)))
	case formParent:
		f.parent = api.SessionRef(value.(parentValue))
	}
	if field == formMachine || field == formProfile || field == formInterface {
		if f.isScratch() && !f.supportsPlacement(w, api.PlacementScratch) ||
			f.isWorktree() && !f.supportsPlacement(w, api.PlacementWorktree) {
			f.place = folder{path: f.checkout().path}
		}
		if f.pathScope(w).account == "" {
			f.extraDirs, f.worktreeRepos = directoryDraftList{}, directoryDraftList{}
		}
	}
	if worktree != f.isWorktree() {
		f.extraDirs, f.worktreeRepos = directoryDraftList{}, directoryDraftList{}
	}
	return f
}

func (f createForm) setFolder(w createWorld, path string) createForm {
	if !f.groupAccepted && path != f.checkout().path {
		f.group = directoryGroup(w, f.machine.Handle, path)
	}
	f.place = folder{path: path}
	return f
}

func (f createForm) leave(w createWorld, to formField) createForm {
	if f.focus < formName && f.fieldPresent(w, f.focus) && (f.text != "" || f.pick.choice != nil) {
		if c, ok := f.chosen(w, f.candidates(w)); ok {
			f = f.pickValue(w, f.focus, c.key)
		}
	}
	f.focus, f.text, f.pick.choice, f.search = to, "", nil, searchIdle{}
	return f
}

func (f createForm) choiceProblem() string {
	if f.focus == formDirectory {
		if _, _, problem := parseDirectoryDraft(f.text); problem != "" {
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
	for _, field := range []formField{formMachine, formProfile, formInterface} {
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
	request := fleetclient.Request{Operation: "start", Kind: fleetclient.LaunchTerminal, MachineID: id, CWD: f.checkout().path, Name: f.name, Group: f.group}
	if f.parent != (api.SessionRef{}) {
		request.Parent = &f.parent
	}
	if a, ok := f.target.(agentTarget); ok {
		request.Kind, request.Profile, request.Interface = fleetclient.LaunchAgent, a.profile, a.mode
		request.EnrollmentScope = a.enrollment
		request.ExpectedAccount, request.Interactive = string(a.enrollment), a.mode == api.LaunchManaged && request.Parent == nil
		request.NewWorktree, request.Scratch = f.isWorktree(), f.isScratch()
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
		if paths.pending != "" && !paths.canKeep() {
			return fleetclient.Request{}, formPaths, "enter a distinct absolute directory"
		}
		selected := paths.selected()
		if len(selected) > 0 && request.ExpectedAccount != scope.account {
			return fleetclient.Request{}, formProfile, "the selected profile account is unavailable for these directories"
		}
		if request.NewWorktree {
			request.WorktreeRepositories = selected
		} else if len(selected) > 0 {
			request.AdditionalDirectories = selected
		}
	}
	if parent := f.current(w, formParent); parent.reason != "" {
		return fleetclient.Request{}, formParent, parent.label + " · " + parent.reason
	}
	return request, formMachine, ""
}
