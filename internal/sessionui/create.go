package sessionui

import (
	"cmp"
	"context"
	"path"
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
	reviewed     *api.HostIdentity
	route        string
	retained     *retainedSelection
	parentTarget *api.ParentEndpoint
	trust        *createTrust
	editors      [formFieldCount]*field
	repoEditor   *field
	id           string
	refusalField formField
	setup        *createSetup
	refusal      string
}

type directoryDraftList struct {
	pending string
	kept    []string
}

func (paths directoryDraftList) canKeep() bool {
	return path.IsAbs(paths.pending) && utf8.ValidString(paths.pending) && len(paths.pending) <= 4096 &&
		!strings.ContainsFunc(paths.pending, displaytext.IsControl) && !slices.Contains(paths.kept, path.Clean(paths.pending))
}

func (paths directoryDraftList) selected() []string {
	result := slices.Clone(paths.kept)
	if paths.pending != "" {
		result = append(result, path.Clean(paths.pending))
	}
	return result
}

func (m *model) createWorld() createWorld {
	return createWorld{peers: m.peers, viewGroup: m.view.label, directories: m.createRecall.Directories, retained: m.retainedAuthority}
}

func (d *createDraft) peer(m *model) *fleetclient.Peer { return m.createWorld().peer(d.machine.Handle) }

// checking is a peer without a current inventory that has not failed a read:
// unobserved, or invalidated by a write until its next inventory.
func checking(peer fleetclient.Peer) bool { return !peer.OK && peer.Error == nil }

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

func (m *model) openDraft(d *createDraft, origin navBinding) *question {
	q := &question{verb: "new", origin: origin, create: d}
	q.check = func(m *model) barFacts { return d.facts(m, q) }
	q.perform = func(m *model) tea.Cmd { return d.perform(m, q) }
	d.id = newUUID()
	d.trust = nil
	d.editors, d.repoEditor = [formFieldCount]*field{}, nil
	d.pinHost(m)
	m.ask(q)
	return q
}

func (d *createDraft) pinHost(m *model) {
	peer := d.peer(m)
	d.reviewed = nil
	i := m.peerIndex(d.machine.Handle)
	if peer != nil && peer.LifecycleAuthority != nil && i >= 0 && i < len(m.inventoryLanes) && m.inventoryLanes[i] != nil {
		d.reviewed = &peer.LifecycleAuthority.HostIdentity
		d.route = m.inventoryLanes[i].route
	}
}

func (d *createDraft) reviewedHost(m *model) *api.HostIdentity {
	peer := d.peer(m)
	caps := d.reviewed
	if peer == nil || caps == nil || peer.LifecycleAuthority == nil || *caps != peer.LifecycleAuthority.HostIdentity || d.route != m.client.CurrentRoute(peer.Machine) || !peer.OK && m.retainedAuthority(peer.Machine) == nil {
		return nil
	}
	return caps
}

func (m *model) openNewDraft(terminal bool, origin navBinding) {
	m.createRecall = readCreateRecall(m.createRecallPath())
	seed := createForm{machine: m.client.DefaultMachine()}
	if terminal {
		seed.target, seed.place, seed.profileSet = terminalTarget{}, folder{path: "~"}, true
	} else if r := m.createRecall; r.Profile != "" {
		seed.machine = fleetclient.Machine{Handle: r.Machine.Handle, Label: r.Machine.Label}
		seed.target = agentTarget{profile: r.Profile, mode: r.Interface}
	}
	m.openDraft(&createDraft{createForm: openCreateForm(m.createWorld(), seed)}, origin)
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

func (m *model) nativeCreateSeed(seed createForm, setup api.NativeLaunchSetup) (createForm, string) {
	if setup.Profile == "" {
		seed.target = terminalTarget{}
	} else {
		if _, drawer := seed.target.(terminalTarget); drawer {
			return createForm{}, "setup unavailable · drawer is not a shell"
		}
		seed.target = agentTarget{profile: setup.Profile, mode: api.LaunchNative}
		profile := seed.profile(m.createWorld())
		if profile.Key == "" || !profile.Supports(api.LaunchNative) || profile.Provider != setup.Provider ||
			profile.Provider != "" && !api.ValidSHA256(profile.AccountScope) {
			return createForm{}, "setup unavailable · launch profile unavailable"
		}
	}
	return m.setCreateCWD(seed, setup.CWD)
}

func (m *model) setCreateCWD(seed createForm, cwd string) (createForm, string) {
	if path, _, _ := parseDirectoryDraft(cwd); path != cwd || !strings.HasPrefix(path, "/") {
		return createForm{}, "setup unavailable · directory not proved"
	}
	m.createRecall = readCreateRecall(m.createRecallPath())
	seed.place = folder{path: cwd}
	return openCreateForm(m.createWorld(), seed), ""
}

// parentRow is the available session a parent choice names, or nil.
func (m *model) parentRow(id api.SessionRef) *fleetclient.Row {
	if node := m.tree[id]; node != nil && node.row.Available && !node.row.Session.ParentUnresolved {
		return &node.row
	}
	return nil
}

func (d *createDraft) request(m *model, f createForm) (fleetclient.Request, string, formField) {
	request, field, problem := f.request(m.createWorld())
	if problem != "" {
		return fleetclient.Request{}, problem, field
	}
	if request.Parent != nil {
		row := m.parentRow(*request.Parent)
		if row == nil || d.parentTarget == nil || !slices.Contains(row.Session.LiveTargets, d.parentTarget.Target) {
			return fleetclient.Request{}, "selected parent changed · choose it again or clear the field", formParent
		}
		request.LiveParent, request.Parent = &d.parentTarget.Target, nil
	}
	if request.Interface == api.LaunchNative && d.retained != nil && d.retained.row.Archived {
		return fleetclient.Request{}, "choose managed to restore an archived conversation", formInterface
	}
	if !m.standalone {
		if refusal := m.attachRefusal(); refusal != "" {
			return fleetclient.Request{}, refusal, f.focus
		}
	}
	if selected := d.retained; selected != nil {
		scope, _ := f.retainedScope(m.createWorld())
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
	return request, "", f.focus
}

func (d *createDraft) apply(m *model, next createForm) {
	old := d.createForm
	if old.parent != next.parent {
		d.parentTarget = nil
		if next.parent != (api.SessionRef{}) {
			endpoint, err := m.exactParentRow(m.parentRow(next.parent))
			if err == nil {
				d.parentTarget = &endpoint
			}
		}
	}
	changedScope := old.machine.Handle != next.machine.Handle || old.agent().profile != next.agent().profile ||
		old.agent().enrollment != next.agent().enrollment
	if changedScope || old.checkout().path != next.checkout().path {
		d.retained = nil
	}
	if changedScope || old.agent().mode != next.agent().mode {
		d.editors[formPaths], d.repoEditor = nil, nil
	}
	d.createForm, d.refusal = next, ""
	if old.machine.Handle != next.machine.Handle || old.focus == formMachine && (old.text != "" || old.pick.choice != nil) {
		d.pinHost(m)
	}
}

func (d *createDraft) focusField(field formField) {
	d.focus, d.text, d.pick.choice, d.search = field, "", nil, searchIdle{}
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

func (d *createDraft) searchDirectory(m *model) tea.Cmd {
	_, terms, _ := parseDirectoryDraft(d.text)
	if m.blurred || len(terms) == 0 {
		return nil
	}
	if c := d.current(m.createWorld(), formMachine); c.reason != "" {
		d.search = searchFailed{problem: cmp.Or(c.label, "machine") + " · " + c.reason}
		return nil
	}
	m.searchRevision++
	revision, handle, query := m.searchRevision, d.machine.Handle, d.text
	d.search = searchLoading{revision}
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
