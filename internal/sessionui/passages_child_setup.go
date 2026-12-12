package sessionui

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

type childEndpoint struct {
	parent api.LiveTarget
	writer api.ReviewTarget
	epoch  string
}

func (p *passageView) currentChildEndpoint() (childEndpoint, bool) {
	if p.live == nil || !p.live.Valid() || p.latest.Target == nil || p.localUnavailable ||
		!p.workScope(*p.latest.Target, p.latest.Epoch) || !p.candidatePage() {
		return childEndpoint{}, false
	}
	binding, managed := p.live.Binding.(api.ManagedBinding)
	return childEndpoint{*p.live, *p.latest.Target, p.latest.Epoch}, managed && binding.Epoch == p.latest.Epoch &&
		binding.Conversation == p.latest.Target.Thread && binding.Account.Scope() == p.latest.Target.Account
}

type childDestination struct {
	host    api.HostIdentity
	route   string
	profile passageChildProfile
	dir     string
	model   string
	history *api.ReviewContextRange
}

type childChoiceScope struct {
	host                              api.HostIdentity
	route, profile, provider, account string
}

type childMachine struct {
	identity api.HostIdentity
	route    string
	profiles []passageChildProfile
}

// These are the six setup slots of the child, not launch state. The rich
// question remains in its own journalled editor.
type childSetup struct {
	q                                            *question
	child                                        *passageChild
	endpoint                                     childEndpoint
	machine, profile, dir, model, context, start *slot
	machines                                     []barOption
	hosts                                        map[string]childMachine
	starts                                       []api.ReviewSource
	scope                                        childChoiceScope
	query                                        string
	models, paths                                []string
	modelRead, dirRead                           uint64
	cancelSearch                                 context.CancelFunc
}

func childProfiles(peer fleetclient.Peer) []passageChildProfile {
	var result []passageChildProfile
	if peer.OK && peer.LifecycleAuthority != nil {
		for _, profile := range peer.Profiles {
			if profile.Supports(api.LaunchManaged) && api.ValidSHA256(profile.AccountScope) &&
				(profile.Provider == "Codex" || profile.Provider == "Claude") {
				result = append(result, passageChildProfile{peer.Machine, peer.Label, profile})
			}
		}
	}
	return result
}

func (p *passageView) openChildSetup(child *passageChild) tea.Cmd {
	endpoint, ok := p.currentChildEndpoint()
	if !ok || endpoint != child.endpoint || !child.editable() {
		p.fail("parent changed · reopen the child question")
		return nil
	}
	s := &childSetup{child: child, endpoint: endpoint, hosts: map[string]childMachine{}}
	for _, peer := range p.browser.peers {
		if choices, route := childProfiles(peer), p.client.CurrentRoute(peer.Machine); len(choices) != 0 && route != "" {
			s.hosts[peer.Machine] = childMachine{peer.LifecycleAuthority.HostIdentity, route, choices}
			candidate := p.browser.createWorld().machineChoice(fleetclient.Machine{Handle: peer.Machine, Label: peer.Label}, &peer)
			s.machines = append(s.machines, barOption{key: peer.Machine, label: candidate.label})
		}
	}
	s.machine = &slot{kind: pickSlot, label: "on", selected: barOption{key: child.Profile.Machine}}
	s.profile = &slot{kind: pickSlot, label: "profile", selected: barOption{key: child.Profile.Profile.Key}}
	if _, ok := s.hosts[s.machine.selected.key]; !ok {
		s.machine.selected = barOption{key: p.ref.Machine}
	}
	s.dir = &slot{kind: textSlot, label: "in", input: newBarField(child.CWD), placeholder: "absolute path"}
	s.model = &slot{kind: textSlot, label: "model", input: newBarField(child.Model), placeholder: "profile default"}
	s.dir.input.accept = func(text string) bool { return len(text) <= 4096 && validReaderQuery(text) }
	s.model.input.accept = func(text string) bool { return len(text) <= 256 && validReaderQuery(text) }
	s.context = &slot{kind: pickSlot, label: "context", selected: barOption{key: "excerpts"}}
	s.start = &slot{kind: pickSlot, label: "start", selected: barOption{key: "earliest"}}
	if child.Include {
		s.context.selected.key = "history"
	}
	if rng := p.childRange(child); rng != nil {
		s.starts = p.childStarts(rng)
		for i, source := range s.starts {
			if child.Start != nil && source == *child.Start {
				s.start.selected.key = strconv.Itoa(i)
			}
		}
	}
	s.q = &question{verb: "preview", slots: []*slot{s.profile, s.machine, s.dir, s.model, s.context}}
	if child.Include {
		s.q.slots = append(s.q.slots, s.start)
	}
	s.scope, _ = s.choice(p)
	s.q.check = func(*model) barFacts { return s.facts(p) }
	s.q.changed = func(*model) tea.Cmd { return s.changed(p) }
	s.q.perform = func(*model) tea.Cmd {
		caps, profile := s.choice(p)
		var history *api.ReviewContextRange
		if s.context.selected.key == "history" {
			history = p.childRange(child)
			if i, err := strconv.Atoi(s.start.selected.key); err == nil && i >= 0 && i < len(s.starts) {
				history.Start = &s.starts[i]
			}
		}
		return p.prepareChild(child, childDestination{host: caps.host, route: caps.route, profile: profile,
			dir: s.dir.text(), model: s.model.text(), history: history})
	}
	p.askInBar(s.q)
	if p.browser.bar != s.q {
		return nil
	}
	return s.discoverModels(p)
}

func (s *childSetup) choice(p *passageView) (childChoiceScope, passageChildProfile) {
	handle := s.machine.selected.key
	machine, found := s.hosts[handle]
	host := machine.identity
	peer := p.browser.createWorld().peer(handle)
	if !found || peer == nil || peer.LifecycleAuthority == nil || peer.LifecycleAuthority.HostIdentity != host ||
		p.client.CurrentRoute(handle) != machine.route {
		return childChoiceScope{}, passageChildProfile{}
	}
	for _, frozen := range machine.profiles {
		if frozen.Profile.Key == s.profile.selected.key {
			for _, now := range childProfiles(*peer) {
				if now.same(frozen) {
					return childChoiceScope{host, machine.route, frozen.Profile.Key, frozen.Profile.Provider, frozen.Profile.AccountScope}, now
				}
			}
		}
	}
	return childChoiceScope{host: host, route: machine.route}, passageChildProfile{}
}

func (s *childSetup) facts(p *passageView) barFacts {
	endpoint, ok := p.currentChildEndpoint()
	if !ok || endpoint != s.endpoint || p.child != s.child || p.local.Child != s.child.passageChildDraft || !s.child.editable() {
		return barFacts{ended: statusFailure{"parent or child draft changed · reopen preview"}}
	}
	scope, profile := s.choice(p)
	dir, _, directoryProblem := parseDirectoryDraft(s.dir.text())
	f := barFacts{subject: "child of " + p.name, grant: strings.Join([]string{s.child.AsideID, scope.host.Enrollment, string(scope.host.StoreIncarnation),
		scope.profile, scope.account, s.dir.text(), s.model.text(), s.context.selected.key, s.start.selected.key}, "\x00")}
	profileLabel := profileChoice(profile.Profile).label + " · " + shortID(profile.Profile.AccountScope)
	var starts []barOption
	if s.context.selected.key == "history" {
		starts = []barOption{{key: "earliest", label: "earliest available"}}
		for i, source := range s.starts {
			starts = append(starts, barOption{key: strconv.Itoa(i), label: "from " + shortID(source.Item)})
		}
	}
	history := ""
	if index := s.start.index(starts); index >= 0 {
		history = starts[index].label
	}
	var summary []string
	for _, item := range []struct {
		slot *slot
		text string
	}{
		{s.profile, profileLabel}, {s.machine, profile.Host}, {s.dir, s.dir.text()}, {s.model, defaultLabel(s.model.text(), "profile default")},
		{s.context, s.context.selected.key}, {s.start, history},
	} {
		if item.slot != s.q.slot && item.text != "" {
			summary = append(summary, item.text)
		}
	}
	if len(summary) != 0 {
		f.evidence = []string{strings.Join(summary, " · ")}
	}
	switch s.q.slot {
	case s.profile:
		for _, profile := range s.hosts[s.machine.selected.key].profiles {
			f.options = append(f.options, barOption{key: profile.Profile.Key, label: profileChoice(profile.Profile).label + " · " + shortID(profile.Profile.AccountScope)})
		}
	case s.machine:
		f.options = s.machines
	case s.dir:
		for _, path := range s.paths {
			f.options = append(f.options, barOption{key: path, label: path})
		}
		if peer := p.browser.createWorld().peer(s.machine.selected.key); peer != nil {
			for _, path := range knownFolders(peer) {
				if filepath.IsAbs(path) && !strings.ContainsRune(path, 0) && !slices.Contains(s.paths, path) {
					f.options = append(f.options, barOption{key: path, label: path})
				}
			}
		}
	case s.model:
		f.options = modelOptions(s.models)
	case s.context:
		f.options = []barOption{{key: "excerpts", label: "excerpts only"}, {key: "history", label: "include history"}}
	case s.start:
		f.options = starts
	}
	switch {
	case scope.host.Host == "":
		f.why, f.refusalSlot = "choose a currently observed machine", s.machine
	case profile.Machine == "":
		f.why, f.refusalSlot = "choose a managed profile on this machine", s.profile
	case directoryProblem != "" || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir:
		f.why, f.refusalSlot = "choose an absolute folder on this machine", s.dir
	case !validReaderQuery(s.model.text()) || len(s.model.text()) > 256:
		f.why, f.refusalSlot = "enter an exact model id or leave blank for the profile default", s.model
	case s.context.selected.key == "history" && p.childRange(s.child) == nil:
		f.why, f.refusalSlot = "select a finished reply or tool passage before including history", s.context
	case !api.ValidReviewContextFiles(profile.Profile.Provider, attachmentDescriptors(s.child.Files)):
		f.why = "these pasted files exceed the selected provider limits"
	case len(s.child.Segments) == 0 && len(s.child.Files) == 0:
		f.why = "write the child question first"
	}
	return f
}

func (s *childSetup) changed(p *passageView) tea.Cmd {
	scope, _ := s.choice(p)
	var models, dirs tea.Cmd
	if scope.host != s.scope.host {
		if s.machine.selected.key != s.scope.host.Host && s.q.slot == s.machine {
			s.profile.selected, s.profile.query, s.profile.input = barOption{}, "", nil
			*s.dir.input = field{format: barValue, accept: s.dir.input.accept}
			s.dir.selected, s.dir.query = barOption{}, ""
			scope, _ = s.choice(p)
		}
		s.paths, s.query = nil, ""
	}
	if scope != s.scope {
		s.scope = scope
		*s.model.input = field{format: barValue, accept: s.model.input.accept}
		s.model.selected, s.model.query = barOption{}, ""
		models = s.discoverModels(p)
	}
	if s.context.selected.key == "history" {
		s.q.slots = append(s.q.slots[:5], s.start)
	} else {
		s.q.slots = s.q.slots[:5]
	}
	s.start.steps = true
	if s.q.slot == s.dir && s.dir.query != s.query {
		s.query, s.paths = s.dir.query, nil
		if s.cancelSearch != nil {
			s.cancelSearch()
		}
		s.dirRead++
		_, terms, _ := parseDirectoryDraft(s.query)
		if len(terms) != 0 && scope.host.Host != "" {
			ctx, cancel := context.WithCancel(p.ctx)
			s.cancelSearch = cancel
			read, client := s.dirRead, p.client
			dirs = func() tea.Msg {
				defer cancel()
				timer := time.NewTimer(150 * time.Millisecond)
				defer timer.Stop()
				select {
				case <-ctx.Done():
					return nil
				case <-timer.C:
				}
				response := passageChildResponse{view: p, child: s.child, setup: s, dirRead: read, choice: scope}
				result := client.SearchDirectoriesAt(ctx, scope.host, scope.route, terms)
				if result.OK {
					response.paths = result.Value.(workdir.SearchResult).Directories
				}
				return response
			}
		}
	}
	return tea.Batch(models, dirs)
}

func (s *childSetup) discoverModels(p *passageView) tea.Cmd {
	s.models = nil
	s.modelRead++
	scope, read := s.scope, s.modelRead
	if scope.profile == "" {
		return nil
	}
	return func() tea.Msg {
		models, err := p.client.AsideModels(p.ctx, scope.host, scope.route, scope.profile, scope.account)
		return passageChildResponse{view: p, child: s.child, setup: s, choice: scope, modelRead: read, models: models, err: err}
	}
}
