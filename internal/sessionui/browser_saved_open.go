package sessionui

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
)

type savedOpenRead struct {
	search  *conversationSearch
	picker  *conversationPicker
	writer  *fleetclient.Row
	request fleetclient.Request
	trust   *workspaceApproval
	problem string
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
	host, err := machine.Parse(s.scope.machine)
	if err != nil {
		p.problem = "invalid machine"
		return nil
	}
	p.screen, p.problem = "open", ""
	ctx, cancel := context.WithTimeout(m.ctx, 20*time.Second)
	search := &conversationSearch{cancel}
	p.search = search
	client := m.client
	req := fleetclient.Request{Operation: "start", Kind: fleetclient.LaunchAgent, MachineID: host, ID: newUUID(),
		Profile: s.scope.profile, CWD: s.row.CWD, ExpectedAccount: s.scope.account, Conversation: &s.row.Conversation,
		SelectedRetained: true, RestoreArchive: s.row.Archived, Interactive: s.scope.provider == "Antigravity"}
	return func() tea.Msg {
		defer cancel()
		msg := savedOpenRead{search: search, picker: p, request: req}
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
		if s.scope.provider == "Claude" {
			msg.trust, msg.problem = inspectWorkspace(ctx, client, host, s.scope.profile, s.scope.account, s.row.CWD, req.ID, true, false)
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
	m.form = createDraft{machine: fleetclient.Machine{Handle: r.scope.machine, Label: m.peers[i].Label},
		launch: launchChoice{kind: fleetclient.LaunchAgent, profile: r.scope.profile}, directory: r.row.CWD, retained: &r}
	m.field, m.fold = formInterface, fold{kind: foldDraft}
	m.startCandidate()
	return nil
}

type savedLiveRead struct {
	search *conversationSearch
	picker *conversationPicker
	ref    fleetclient.Reference
	result fleetclient.Result
}

func (m *model) savedVisibility(row *browserRow) tea.Cmd {
	if row == nil {
		return nil
	}
	if row.saved != nil {
		return m.openSavedVisibility(m.openSavedDetail(row, "visibility"))
	}
	if row.owner == nil || !row.owner.Available || !managedSession(row.owner.Session) {
		m.inform("visibility needs a verified conversation")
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
		if r.catalog != b.catalog && r.catalog != b.previous || !slices.Contains(r.catalog.sources, r.source) || !r.source.loading || r.source.next != r.cursor {
			return nil, true
		}
		s := r.source
		s.loading = false
		s.cancel = nil
		switch {
		case !r.result.OK:
			s.next = ""
			if r.cursor == "" || r.result.Error == nil || r.result.Error.Code != "unavailable" {
				s.rows, s.partial = nil, nil
			}
			s.problem = "catalog unavailable"
			if r.result.Error != nil {
				if r.result.Error.Code == "InvalidRequest" {
					s.problem = "host cannot serve this history view"
				} else {
					s.problem += " · " + r.result.Error.Code
				}
				if accessRejected(r.result.Error) {
					m.invalidateAccess(s.scope.machine, r.result.Error)
					return m.refreshSavedBrowser(), true
				}
			}
		case m.savedScopeProblem(s.scope) != "":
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
	case savedOpenRead:
		return m.acceptSavedOpen(r), true
	case savedLiveRead:
		return m.acceptSavedLive(r), true
	case savedOrderRead:
		return m.acceptSavedOrder(r), true
	case savedConversationActionMsg:
		return m.settleSavedConversationAction(r), true
	case triageBatch:
		if m.managed == nil && r.notice == &m.triage {
			r.notice.accept(r)
			return tea.Batch(m.readSavedReminders(), m.invalidateSavedCatalog()), true
		}
	case triageSynced:
		if m.managed == nil && bool(r) {
			return tea.Batch(m.readSavedReminders(), m.invalidateSavedCatalog()), true
		}
	case lifecycleReply:
		if r.menu.browser == m && (m.fold.conversations == nil || m.fold.conversations.lifecycle != r.menu) {
			if r.menu.id != "" {
				return tea.Batch(m.readSavedReminders(), m.invalidateSavedCatalog()), true
			}
			return nil, true
		}
		if p := m.fold.conversations; p != nil && p.lifecycle == r.menu {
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
