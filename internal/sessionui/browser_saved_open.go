package sessionui

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type savedOpenRead struct {
	search  *conversationSearch
	picker  *conversationPicker
	writer  *fleetclient.Row
	problem string
}

func (m *model) openRecoveryChoice(row browserRow) tea.Cmd {
	i := m.peerIndex(row.key.scope.machine)
	if row.recovery == nil || row.recovery.State.Kind != "choose" || row.recovery.Scope == nil || i < 0 || !m.peers[i].OK || m.peers[i].LifecycleAuthority == nil {
		return nil
	}
	choice := &recoveryChoice{slot: row.recovery.Slot, scope: row.key.scope, authority: m.peers[i].LifecycleAuthority.HostIdentity,
		useProfileSettings: row.recovery.State.Reason == "choose_reopen_settings"}
	if c := row.recovery.Candidate; c != nil {
		choice.query = c.NativeThread
	} else if choice.useProfileSettings {
		choice.query = strings.ReplaceAll(row.recovery.Name, "-", " ")
	}
	m.savedBrowser.recovery = choice
	return m.openScopedHistory("recent", false, row.key.scope)
}

type recoverySubmitted struct {
	host, message string
	err           error
}

func (m *model) currentRecoveryPeer(choice recoveryChoice, discard bool) *fleetclient.Peer {
	i := m.peerIndex(choice.scope.machine)
	if i < 0 || !m.peers[i].OK || m.peers[i].LifecycleAuthority == nil || m.peers[i].LifecycleAuthority.HostIdentity != choice.authority {
		return nil
	}
	for _, r := range m.peers[i].Pending {
		if r.Slot != choice.slot {
			continue
		}
		if discard {
			if r.State.Kind == "choose" || r.State.Kind == "blocked" {
				return &m.peers[i]
			}
			return nil
		}
		scope := api.RecoveryScope{Profile: choice.scope.profile, Provider: choice.scope.provider, Account: choice.scope.account}
		if r.State.Kind == "choose" && r.Scope != nil && *r.Scope == scope &&
			(r.State.Reason == "choose_reopen_settings") == choice.useProfileSettings {
			return &m.peers[i]
		}
	}
	return nil
}

func recoveryTerminal(session fleetclient.Session, selected api.ReviewConversation) (fleetclient.RawTerminalTarget, bool) {
	if session.Slot == nil || len(session.LiveTargets) != 1 || session.Scope == nil || session.Candidate == nil ||
		!selected.MatchesAccount(session.Scope.Provider, session.Scope.Account) ||
		selected.Thread != session.Candidate.Thread && selected.Thread != session.Candidate.NativeThread {
		return fleetclient.RawTerminalTarget{}, false
	}
	return fleetclient.RawTerminalForLive(session.LiveTargets[0])
}

func (m *model) visitRecovery(choice recoveryChoice, selected api.ReviewConversation, slot api.RecoverySlotRef, live api.LiveTarget) tea.Cmd {
	if peer := m.currentRecoveryPeer(choice, false); peer != nil && selected.MatchesAccount(choice.scope.provider, choice.scope.account) {
		for _, session := range peer.Sessions {
			raw, ok := recoveryTerminal(session, selected)
			if ok && *session.Slot == slot && *raw.Live == live {
				owner := peer.Row(session)
				back := m.leaveSavedBrowser()
				return tea.Batch(back, m.openShellTarget(&owner, raw, 0))
			}
		}
	}
	m.fail("the selected recovery terminal changed")
	return nil
}

func (m *model) submitRecovery(choice recoveryChoice, c *api.ReviewConversation) tea.Cmd {
	if m.currentRecoveryPeer(choice, c == nil) == nil || c != nil && !c.MatchesAccount(choice.scope.provider, choice.scope.account) {
		m.fail("recovery changed · select the session again")
		return nil
	}
	key := api.OperationKey{Incarnation: choice.authority.StoreIncarnation, ID: api.NewUUID()}
	m.fold = fold{}
	var back tea.Cmd
	if m.view.kind == viewResume {
		back = m.leaveSavedBrowser()
	}
	m.receipt("checking recovery…")
	client := m.client
	ctx := m.ctx
	return tea.Batch(back, func() tea.Msg {
		bounded, cancel := context.WithTimeout(ctx, fleetclient.Timeout)
		defer cancel()
		result := recoverySubmitted{host: choice.scope.machine}
		if c == nil {
			r, err := client.DiscardRecovery(bounded, choice.authority, key, choice.slot)
			result.message, result.err = r.Reason, err
		} else {
			r, err := client.ResolveRecovery(bounded, choice.authority, key, choice.slot, *c, choice.useProfileSettings)
			result.message, result.err = r.Reason, err
			if r.Phase == api.LaunchOpened {
				result.message = "conversation reopened"
			}
		}
		return result
	})
}

func (m *model) checkSavedWriter(p *conversationPicker) tea.Cmd {
	if p.search != nil || p.target == nil || p.target.row.Archived && p.screen != "restore" {
		return nil
	}
	s := *p.target
	if reason := m.savedScopeProblem(s.scope); reason != "" {
		p.problem = reason
		return nil
	}
	if refusal := m.attachRefusal(); refusal != "" {
		p.problem = refusal
		return nil
	}
	if s.row.NativePrior != nil {
		return m.acceptSavedOpen(savedOpenRead{picker: p})
	}
	p.screen, p.problem = "open", ""
	ctx, cancel := context.WithTimeout(m.ctx, 20*time.Second)
	search := &conversationSearch{cancel}
	p.search = search
	client := m.client
	return func() tea.Msg {
		defer cancel()
		msg := savedOpenRead{search: search, picker: p}
		var live struct {
			Conversation api.AgentConversation
			Pane         api.Target
		}
		err := client.Review(ctx, s.scope.machine, http.MethodGet, api.AgentConversationsPath+"/"+url.PathEscape(s.row.Conversation.Thread)+"/pane", nil, &live)
		var failure *fleetclient.Failure
		switch {
		case err == nil:
			if !live.Conversation.MatchesAccount(s.scope.provider, s.scope.account) || live.Conversation.Thread != s.row.Conversation.Thread {
				msg.problem = "conversation account or writer changed"
				return msg
			}
			// A retained writer record can still name an exited pane. Only a
			// current inventory and bound managed target authorize opening it.
			observed := client.InventoryMachine(ctx, s.scope.machine)
			if !observed.OK {
				msg.problem = "writer inventory unavailable"
				return msg
			}
			peer := observed.Value.(fleetclient.Peer)
			for _, session := range peer.Sessions {
				ref := session.Ref.Reference
				if ref.ConversationID != live.Pane.ConversationID || ref.TmuxID != live.Pane.TmuxID || ref.IdentityToken != live.Pane.IdentityToken || ref.PaneID != live.Pane.PaneID || !managedSession(session) {
					continue
				}
				result := client.Execute(ctx, fleetclient.Request{Operation: "info", Ref: ref})
				if result.OK {
					info := result.Value.(fleetclient.ObservedSession)
					if view := info.Managed; info.Session.Ref.Reference == ref && view != nil && boundSavedWriter(info.Session, view.Target) && view.Target.Thread == s.row.Conversation.Thread && s.row.Conversation.MatchesAccount(view.Target.Foreground.Provider, view.Target.Account) {
						row := peer.Row(info.Session)
						msg.writer = &row
						return msg
					}
				}
				msg.problem = "live writer could not be verified"
				return msg
			}
		case errors.As(err, &failure) && failure.Code == "ConversationPaneUnavailable":
			// The launch path checks native/app aliases and reserves or
			// reattaches the sole writer even if another client wins this race.
		default:
			msg.problem = "writer check unavailable · " + reviewError(err)
			return msg
		}
		return msg
	}
}

func boundSavedWriter(s fleetclient.Session, t *api.ReviewTarget) bool {
	a := s.Agent
	return t != nil && managedSession(s) && t.Session == s.Ref.SessionRef() && t.PaneID == s.Ref.PaneID && t.Profile == a.Profile &&
		t.Foreground == (api.PeerForeground{Provider: a.Provider, PID: a.PID, StartIdentity: a.StartIdentity}) &&
		api.ValidSHA256(t.Account) && api.ValidAgentThread(t.Thread)
}

func (m *model) acceptSavedOpen(msg savedOpenRead) tea.Cmd {
	p := msg.picker
	if m.fold.conversations != p || p.search != msg.search || p.target == nil {
		return nil
	}
	p.stop()
	if reason := m.savedScopeProblem(p.scope); reason != "" {
		p.problem = reason
		return nil
	}
	if m.blurred {
		p.problem = "resume paused · choose the chat again"
		return nil
	}
	if msg.problem != "" {
		p.problem = msg.problem
		return nil
	}
	if row := msg.writer; row != nil {
		m.fold = fold{}
		return m.openManaged(row)
	}
	r := *p.target
	i := m.peerIndex(r.scope.machine)
	m.createRecall = readCreateRecall(m.createRecallPath())
	mode := api.LaunchManaged
	if r.row.NativePrior != nil {
		mode = api.LaunchNative
	} else if r := m.createRecall; !p.target.row.Archived && r.Machine.Handle == p.target.scope.machine && r.Profile == p.target.scope.profile {
		mode = r.Interface
	}
	form := openCreateForm(m.createWorld(), createForm{machine: fleetclient.Machine{Handle: r.scope.machine, Label: m.peers[i].Label},
		target: agentTarget{profile: r.scope.profile, mode: mode}, place: folder{path: r.row.CWD}})
	form.focus = formInterface
	return m.openDraft(createDraft{createForm: form, retained: &r}, false)
}

type savedLiveRead struct {
	search *conversationSearch
	picker *conversationPicker
	ref    fleetclient.Reference
	result fleetclient.Result
}

func (m *model) savedVisibility(row *browserRow) tea.Cmd {
	if m.savedBrowser.recovery != nil || row == nil {
		return nil
	}
	if row.saved != nil {
		return m.openSavedVisibility(m.openSavedDetail(row, "visibility"))
	}
	if row.owner == nil || !row.owner.Available || !managedSession(row.owner.Session) {
		m.fail("visibility needs a verified conversation")
		return nil
	}
	ref := row.owner.Session.Ref.Reference
	p := m.openSavedDetail(row, "live visibility")
	ctx, cancel := context.WithTimeout(m.ctx, 12*time.Second)
	search := &conversationSearch{cancel}
	p.search = search
	client := m.client
	return func() tea.Msg {
		defer cancel()
		return savedLiveRead{search, p, ref, client.Execute(ctx, fleetclient.Request{Operation: "info", Ref: ref})}
	}
}

func (m *model) acceptSavedLive(msg savedLiveRead) tea.Cmd {
	p := msg.picker
	if p != m.fold.conversations || p.search != msg.search {
		return nil
	}
	p.stop()
	if !msg.result.OK {
		p.problem = "live visibility unavailable"
		return nil
	}
	info := msg.result.Value.(fleetclient.ObservedSession)
	row := m.rowForReference(msg.ref)
	if row == nil || !row.Available || row.Session.Ref.Reference != msg.ref || info.Session.Ref.Reference != msg.ref || info.Managed == nil ||
		!boundSavedWriter(row.Session, info.Managed.Target) {
		p.problem = "live conversation changed"
		return nil
	}
	t := info.Managed.Target
	scope := retainedScope{msg.ref.Machine, t.Profile, t.Foreground.Provider, t.Account}
	s := retainedSelection{scope: scope, row: api.AgentConversationRow{CWD: info.Session.CWD, Name: info.Session.Name, Lifecycle: info.Managed.Lifecycle, Conversation: api.AgentConversation{Provider: scope.provider, Account: scope.account, Thread: t.Thread}}}
	p.scope, p.target = scope, &s
	return m.openSavedVisibility(p)
}

func (m *model) openSavedVisibility(p *conversationPicker) tea.Cmd {
	if p.target == nil {
		return nil
	}
	p.screen, p.choice = "visibility", ""
	if reason := m.savedScopeProblem(p.scope); reason != "" {
		p.problem = reason
		return nil
	}
	r := p.target.row
	if p.anchor.kind != browserSession && (r.Lifecycle == nil || r.Archived && r.Lifecycle.State != "archived") {
		return nil
	}
	p.lifecycle = &lifecycleMenu{browser: m, undo: &m.triage, ctx: m.ctx, client: m.client, machine: p.scope.machine, thread: r.Conversation.Thread,
		provider: p.scope.provider, current: r.Lifecycle, selection: &api.SavedConversationScope{Profile: p.scope.profile, Account: p.scope.account, CWD: r.CWD}}
	return p.lifecycle.send(nil, true)
}

func (m *model) updateSavedBrowser(msg tea.Msg) (tea.Cmd, bool) {
	switch r := msg.(type) {
	case savedPageRead:
		b := &m.savedBrowser
		if r.catalog != b.catalog || !slices.Contains(r.catalog.sources, r.source) || r.source.cancel == nil || r.source.read != r.read {
			return nil, true
		}
		s := r.source
		s.stopRead()
		switch {
		case !r.result.OK:
			if accessRejected(r.result.Error) {
				m.invalidateAccess(s.scope.machine, r.result.Error)
				return m.refreshSavedBrowser(), true
			}
			reason, retain := "saved chats unavailable", false
			if failure := r.result.Error; failure != nil {
				if failure.Code == "InvalidRequest" {
					reason = "host cannot serve this history view"
				}
				retain = r.cursor != "" && failure.Code == "unavailable"
			}
			s.fail(reason, retain)
		case m.savedScopeProblem(s.scope) != "":
			m.retireSavedMachine(s.scope.machine)
			return m.refreshSavedBrowser(), true
		default:
			page := r.result.Value.(api.AgentConversationPage)
			s.accept(page, r.catalog.shelf)
		}
		m.rebuild()
		m.landSavedRows(true)
		return m.fetchSavedPages(), true
	case savedRemindersRead:
		if r.revision == m.savedBrowser.pendingRevision {
			b := &m.savedBrowser
			b.pendingProblem = ""
			if r.err == nil {
				b.pending = r.rows
			} else {
				b.pendingProblem = "could not read local reminders"
			}
			m.rebuild()
		}
		return nil, true
	case savedHistoryRead:
		if p := m.fold.conversations; p != nil && p.history == r.view {
			if reason := m.savedScopeProblem(p.scope); reason != "" {
				r.view.loading = false
				r.view.page = api.ThreadReferencePage{}
				r.view.problem = reason
			} else {
				r.view.accept(r)
			}
		}
		return nil, true
	case recoverySubmitted:
		if r.err != nil {
			m.fail(reviewError(r.err))
		} else {
			m.receipt(strings.ReplaceAll(r.message, "_", " "))
		}
		if i := m.peerIndex(r.host); i >= 0 {
			return m.refreshInventory(i, true), true
		}
		return nil, true
	case savedOpenRead:
		return m.acceptSavedOpen(r), true
	case savedLiveRead:
		return m.acceptSavedLive(r), true
	case savedOrderRead:
		return m.acceptSavedOrder(r), true
	case savedConversationActionMsg:
		return m.settleSavedConversationAction(r), true
	case triageBatch:
		if m.chat() == nil && r.notice == &m.triage {
			r.notice.accept(r)
			return tea.Batch(m.readSavedReminders(), m.invalidateSavedCatalog()), true
		}
	case triageSynced:
		if m.chat() == nil && bool(r) {
			return tea.Batch(m.readSavedReminders(), m.invalidateSavedCatalog()), true
		}
	case lifecycleReply:
		if p := m.fold.conversations; r.menu.browser == m || p != nil && p.lifecycle == r.menu {
			changed := r.menu.id != ""
			r.menu.accept(r)
			if changed {
				return tea.Batch(m.readSavedReminders(), m.invalidateSavedCatalog()), true
			}
			return nil, true
		}
	}
	return nil, false
}
