package sessionui

import (
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type worktreesScope struct {
	retainedScope
	host       api.HostIdentity
	route, cwd string
}

func (s worktreesScope) sameHost(t worktreesScope) bool {
	return s.retainedScope == t.retainedScope && s.host == t.host && s.route == t.route
}

func (s worktreesScope) refusal(m *model) string {
	if why := m.savedScopeProblem(s.retainedScope); why != "" {
		return why
	}
	host := m.peers[m.peerIndex(s.machine)].LifecycleAuthority
	if host == nil || host.HostIdentity != s.host || m.client.CurrentRoute(s.machine) != s.route {
		return "host changed · reopen worktrees"
	}
	return ""
}

type worktreesPlace struct {
	scope   worktreesScope
	pool    api.AgentWorktreePage
	read    uint64
	loading bool
	problem string
	offer   *worktreeOffer
}

type worktreesReadMsg struct {
	place  *page
	read   uint64
	result fleetclient.Result
}

func (w *worktreesPlace) load(m *model, p *page) tea.Cmd {
	w.read++
	w.loading, w.problem, w.pool = false, w.scope.refusal(m), api.AgentWorktreePage{}
	if w.problem != "" {
		return nil
	}
	w.loading = true
	read, s, client, ctx := w.read, w.scope, m.client, m.ctx
	return func() tea.Msg {
		result := client.Worktrees(ctx, s.machine, api.AgentWorktreesRequest{Profile: s.profile, Account: s.account, CWD: s.cwd})
		return worktreesReadMsg{p, read, result}
	}
}

func (m *model) settleWorktrees(msg worktreesReadMsg) {
	p := msg.place
	if m.page() != p {
		return
	}
	w := p.place.(*worktreesPlace)
	if msg.read != w.read {
		return
	}
	w.loading, w.problem = false, w.scope.refusal(m)
	if w.problem != "" {
		return
	}
	if !msg.result.OK {
		w.problem = "worktrees unavailable for this profile and folder"
		m.invalidateAccess(w.scope.machine, msg.result.Error)
		return
	}
	w.pool = msg.result.Value.(api.AgentWorktreePage)
	p.move(m, 0)
}

func (w *worktreesPlace) content() pageContent {
	c := pageContent{title: "worktrees", empty: "no worktrees"}
	switch {
	case w.loading:
		c.empty = "reading worktrees…"
	case w.problem != "":
		c.empty = w.problem
	}
	for _, row := range w.pool.Worktrees {
		owner := "owner could not be verified"
		if row.Owner != nil {
			owner = retainedLabel(*row.Owner)
		} else if row.State == "unowned" {
			owner = "no attached conversation"
		}
		c.rows = append(c.rows, line{{text: barValue(row.Root)}, {text: " · " + displaytext.SingleLine(owner), role: quietRole}})
	}
	return c
}

func (w *worktreesPlace) row(m *model, p *page) *api.AgentWorktree {
	_, _, _, height := m.stage()
	if height <= pageBody || p.cursor >= len(w.pool.Worktrees) {
		return nil
	}
	row := &w.pool.Worktrees[p.cursor]
	if row.State == "unavailable" {
		return nil
	}
	return row
}

func (w *worktreesPlace) keys(m *model, p *page) []key {
	keys := []key{{keys: []string{"ctrl+r"}, show: "ctrl-r", label: "refresh", act: func(m *model) tea.Cmd { return w.load(m, p) }}}
	if a := m.worktreeRemoval; a != nil && !a.running && a.scope.sameHost(w.scope) {
		keys = append(keys, key{keys: []string{"ctrl+o"}, show: "ctrl-o", label: "check removal", rank: 2,
			can: a.scope.refusal, act: func(m *model) tea.Cmd { return m.runWorktreeRemoval(a, true) }})
	}
	row := w.row(m, p)
	if row == nil {
		return keys
	}
	if a := m.worktreeRemoval; a == nil || !a.scope.sameHost(w.scope) || a.input.Root != row.Root {
		keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "use folder", rank: 1,
			can: w.scope.refusal, act: func(m *model) tea.Cmd { return m.returnWorktreePage(p, row.Root) }})
	}
	if m.worktreeRemoval == nil && row.Registration != "" {
		keys = append(keys, key{keys: []string{"x"}, show: "x", label: "remove", rank: 2,
			can: w.scope.refusal, act: func(m *model) tea.Cmd { m.askWorktreeRemoval(p, w, row); return nil }})
	}
	return keys
}

type worktreeOffer struct {
	id      string
	input   api.AgentWorktreeRemoval
	holders []api.Target
}

func (w *worktreesPlace) removal(row *api.AgentWorktree) api.AgentWorktreeRemoval {
	if row == nil || row.Registration == "" {
		return api.AgentWorktreeRemoval{}
	}
	in := api.AgentWorktreeRemoval{Profile: w.scope.profile, Account: w.scope.account, CWD: w.pool.CWD,
		Root: row.Root, Head: row.Head, Registration: row.Registration, Confirm: true}
	if row.Owner != nil {
		in.OwnerThread = row.Owner.Conversation.Thread
	}
	if o := w.offer; o != nil {
		prior := o.input
		prior.ConfirmHoldersOf = ""
		if prior == in {
			in.ConfirmHoldersOf = o.id
		}
	}
	return in
}

func (m *model) askWorktreeRemoval(p *page, w *worktreesPlace, row *api.AgentWorktree) {
	in := w.removal(row)
	evidence := in.Root + " · deletes checkout files"
	if in.ConfirmHoldersOf != "" {
		evidence = in.Root + " · deletes files under live"
		for _, h := range w.offer.holders {
			evidence += " " + h.TmuxID + "/" + h.PaneID
		}
	}
	m.ask(&question{verb: "remove", destructive: true, check: func(m *model) barFacts {
		if m.page() != p || w.removal(w.row(m, p)) != in || m.worktreeRemoval != nil {
			return barFacts{ended: statusFailure{"worktree selection changed"}}
		}
		if why := w.scope.refusal(m); why != "" {
			return barFacts{ended: statusFailure{why}}
		}
		return barFacts{subject: "worktree ‹" + filepath.Base(in.Root) + "›", evidence: []string{evidence}}
	}, perform: func(m *model) tea.Cmd {
		w.offer = nil
		a := &worktreeRemoval{id: newUUID(), scope: w.scope, input: in}
		m.worktreeRemoval = a
		return m.runWorktreeRemoval(a, false)
	}})
}

type worktreeRemoval struct {
	id        string
	scope     worktreesScope
	input     api.AgentWorktreeRemoval
	operation statusOperation
	running   bool
}

type worktreeRemovalMsg struct {
	operation statusOperation
	attempt   *worktreeRemoval
	result    fleetclient.Result
}

func (m *model) runWorktreeRemoval(a *worktreeRemoval, observe bool) tea.Cmd {
	text := "removing worktree…"
	if observe {
		text = "checking worktree removal…"
	}
	op, ctx, client := m.status.beginWork(text), m.ctx, m.client
	a.operation, a.running = op, true
	return func() tea.Msg {
		if observe {
			return worktreeRemovalMsg{op, a, client.WorktreeRemoval(ctx, a.scope.machine, a.id)}
		}
		return worktreeRemovalMsg{op, a, client.RemoveWorktree(ctx, a.scope.machine, a.id, a.input)}
	}
}

func (m *model) settleWorktreeRemoval(msg worktreeRemovalMsg) tea.Cmd {
	a := msg.attempt
	if m.worktreeRemoval != a || !a.running || msg.operation != a.operation {
		return nil
	}
	a.running = false
	r, ok := msg.result.Value.(api.AgentWorktreeRemovalReceipt)
	if !msg.result.OK || !ok || r.ActionID != a.id || r.State == "unknown" {
		m.status.finish(a.operation, statusFailure{"worktree removal unconfirmed · ctrl-o checks"})
		return nil
	}
	m.worktreeRemoval = nil
	p := m.page()
	var w *worktreesPlace
	if p != nil {
		w, _ = p.place.(*worktreesPlace)
	}
	visible := w != nil && w.scope.sameHost(a.scope)
	var result statusResult
	if r.State == "applied" || r.State == "observed" {
		if !visible {
			result = statusReceipt{"worktree removed"}
		}
	} else {
		result = statusFailure{"worktree removal · " + worktreeRemovalReason(r.Reason)}
	}
	m.status.finish(a.operation, result)
	if visible {
		if len(r.Holders) != 0 {
			w.offer = &worktreeOffer{r.ActionID, a.input, r.Holders}
		}
		return w.load(m, p)
	}
	return nil
}

func worktreeRemovalReason(reason string) string {
	switch reason {
	case "selection_changed":
		return "checkout changed"
	case "checkout_retained":
		return "checkout could not be removed cleanly"
	case "checkout_in_use", "holders_changed":
		return "live holders · x shows the exact panes"
	case "holder_confirmation_invalid":
		return "live holder confirmation unavailable"
	case "writer_unconfirmed":
		return "could not verify that the checkout is idle"
	case "removal_unavailable", "manager_unavailable":
		return "removal unavailable for this profile or host"
	case layoutUnapprovedCode:
		return layoutUnapproved
	default:
		return displaytext.SingleLine(strings.ReplaceAll(reason, "_", " "))
	}
}
