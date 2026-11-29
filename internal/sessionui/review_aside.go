package sessionui

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// Save the exact question and launch choice before a possibly ambiguous first contact.
type localAside struct {
	ID, Action string
	Request    api.ReviewAsideTurnRequest
}
type asideEditor struct {
	draft                               string
	caret                               int
	interaction                         api.Interaction
	revision                            int
	id, action, markID, through, answer string
	setup                               api.ReviewAsideSetup
	turn                                api.ReviewAsideTurn
	controls                            api.ReviewControls
	scroll                              int
	observing                           bool
}

func (a asideEditor) has(mark string) bool { return a.markID == mark && a.id != "" }
func (a asideEditor) heading() string {
	if a.setup.Scope == "through" {
		return "through turn " + a.through + " · includes turn end"
	}
	return "excerpt only"
}
func (a asideEditor) contextLine() string {
	state := ""
	if a.turn.Receipt != nil {
		state = " · " + a.turn.Receipt.State
	}
	if a.turn.Result != nil {
		state = " · " + string(a.turn.Result.State)
	}
	return a.setup.Profile + " · can act in " + a.setup.CWD + state
}
func (a asideEditor) modes() ([]string, bool) {
	if a.turn.Child == nil && a.action == "" && a.setup.Profile != "" && a.setup.CWD != "" {
		return []string{"direct"}, false
	}
	return a.controls.AvailableModes, a.controls.CurrentRoot != "" || a.controls.Activity == "working"
}
func (m *reader) openQuestion(mark api.ReviewMark) tea.Cmd {
	if m.aside.has(mark.ID) && m.aside.revision == mark.Revision {
		m.field, m.fieldCaret = m.aside.draft, m.aside.caret
		m.panel, m.focus = "question", "question"
		if m.aside.action != "" {
			return m.observeAside(0)
		}
		return nil
	}
	// An edited collection note is a fresh question about that revision.
	m.aside = asideEditor{id: reviewID(), markID: mark.ID, revision: mark.Revision, setup: api.ReviewAsideSetup{Scope: "excerpt", Machine: m.home.Ref.Machine, Supervisor: m.home.Ref.SessionRef(), Profile: m.home.Profile, CWD: m.home.CWD}}
	m.panel, m.focus, m.field, m.fieldCaret = "question", "question", "", 0
	if !slices.Contains(m.opening.Profiles[m.home.Ref.Machine], m.aside.setup.Profile) {
		m.aside.setup.Profile = ""
	}
	if pending := m.local.Aside; pending != nil && pending.Request.Mark != nil && pending.Request.Mark.ID == mark.ID {
		m.aside.id, m.aside.action = pending.ID, pending.Action
		m.aside.setup = *pending.Request.Setup
		m.field = pending.Request.Question
		m.fieldCaret = len(m.field)
		return m.observeAside(0)
	}
	parts := mark.Snapshot.Parts
	if len(parts) == 0 {
		return nil
	}
	last := parts[len(parts)-1].Source
	for _, p := range parts {
		if p.Source.Kind != "item" || p.Source.Provider != last.Provider || p.Source.Thread != last.Thread || p.Source.Cutoff == "" {
			return nil
		}
	}
	m.aside.through = last.Turn
	for _, r := range m.opening.Sessions {
		if r.Ref.SessionRef() != mark.Snapshot.Session {
			continue
		}
		return m.task(func() (reviewReply, error) {
			controls, _, err := m.inspectRef(r.Ref)
			return func(m *reader) tea.Cmd {
				if err == nil && controls.Target.Thread == last.Thread && strings.EqualFold(controls.Target.Foreground.Provider, last.Provider) {
					m.aside.setup.Origin = &controls.Target
					m.aside.setup.Scope = "through"
					m.aside.setup.Machine = mark.Snapshot.Session.Machine
					m.aside.setup.Profile = controls.Target.Profile
					m.aside.setup.CWD = r.CWD
				}
				return nil
			}, nil
		})
	}
	return nil
}
func (m *reader) asideActions() []readerAction {
	a := &m.aside
	actions := []readerAction{{"back to passage", m.back}, {"edit question", func() tea.Cmd { m.focus = "question"; return nil }}, {"newline", func() tea.Cmd { m.typeText("\n"); return nil }}}
	if a.action == "" {
		if a.through != "" {
			label := "excerpt only"
			if a.setup.Scope == "excerpt" {
				label = "through turn " + a.through
			}
			actions = append(actions, readerAction{label, func() tea.Cmd {
				if a.setup.Scope == "through" {
					a.setup.Scope = "excerpt"
					a.setup.Origin = nil
				} else {
					a.setup.Scope = "through"
					a.setup.Machine = m.mark.Snapshot.Session.Machine
				}
				return nil
			}})
		}
		actions = append(actions, readerAction{"execution profile and directory", func() tea.Cmd {
			var c []reviewChoice
			for _, r := range m.opening.Sessions {
				if a.setup.Scope == "through" && r.Ref.SessionRef() != m.mark.Snapshot.Session {
					continue
				}
				for _, p := range m.opening.Profiles[r.Ref.Machine] {
					c = append(c, reviewChoice{p + " · " + r.Host + " · can act in " + r.CWD, func() tea.Cmd {
						a.setup.Machine, a.setup.Profile, a.setup.CWD = r.Ref.Machine, p, r.CWD
						m.panel, m.focus = "question", "question"
						return nil
					}})
				}
			}
			m.choose("execution profile and directory", c)
			return nil
		}}, readerAction{"supervisor · " + a.setup.Supervisor.TmuxID, func() tea.Cmd {
			var c []reviewChoice
			for _, r := range m.opening.Sessions {
				c = append(c, reviewChoice{r.label(), func() tea.Cmd {
					a.setup.Supervisor = r.Ref.SessionRef()
					m.panel, m.focus = "question", "question"
					return nil
				}})
			}
			m.choose("choose live supervisor", c)
			return nil
		}})
	}
	modes, busy := a.modes()
	for _, mode := range modes {
		if mode != "direct" && mode != "queue" {
			continue
		}
		label := "ask"
		if busy {
			label = "steer follow-up"
		}
		if mode == "queue" {
			label = "queue follow-up"
		}
		actions = append(actions, readerAction{label, func() tea.Cmd { return m.ask(mode) }})
	}
	if a.action != "" {
		actions = append(actions, readerAction{"refresh answer", func() tea.Cmd { return m.observeAside(0) }})
		if p := m.local.Aside; p != nil && p.ID == a.id && p.Action == a.action {
			actions = append(actions, readerAction{"resume same question", m.resumeAside})
		}
	}
	if t := a.turn.Child; t != nil {
		label := "open aside terminal"
		if len(a.controls.AvailableModes) == 0 && a.turn.Result == nil {
			label = "inspect aside terminal"
		}
		if a.approval() {
			label = "needs approval · open aside"
		}
		actions = append(actions, readerAction{label, func() tea.Cmd {
			command, err := os.Executable()
			if err != nil {
				m.notice = reviewError(err)
				return nil
			}
			// The ordinary terminal client owns approval input. Its detach chord
			// returns to this same reading position and leaves the parent attached.
			ref := childRef(a.turn)
			cmd := exec.CommandContext(m.ctx, command, "enter", "--config", m.opening.StateDir, "--ref", ref.Encode())
			return tea.ExecProcess(cmd, func(err error) tea.Msg {
				return reviewReply(func(m *reader) tea.Cmd {
					if err != nil {
						m.notice = "aside terminal closed with an error"
						return nil
					}
					return m.observeAside(0)
				})
			})
		}})
	}
	if r := a.turn.Receipt; r != nil && r.ActualRoot != "" && a.turn.Result == nil {
		actions = append(actions, readerAction{"stop turn " + r.ActualRoot, func() tea.Cmd {
			id, action, root, home := a.id, a.action, r.ActualRoot, m.home.Ref
			return m.task(func() (reviewReply, error) {
				out, err := m.client.StopAside(m.ctx, home.Machine, home.Handle(), id, action, root)
				return func(m *reader) tea.Cmd { m.notice = out.State + " " + out.Reason; return m.observeAside(0) }, err
			})
		}})
	}
	if a.answer != "" {
		actions = append(actions, readerAction{"read answer", func() tea.Cmd { return m.answerPage(false) }}, readerAction{"quote answer", func() tea.Cmd { return m.answerPage(true) }})
	}
	return actions
}
func (a asideEditor) approval() bool { return a.interaction == api.InteractionPermission }
func childRef(t api.ReviewAsideTurn) fleetclient.Reference {
	if t.Child == nil {
		return fleetclient.Reference{}
	}
	return fleetclient.Reference{Machine: t.Launch.Setup.Machine, TmuxID: t.Child.TmuxID, IdentityToken: t.Child.IdentityToken, PaneID: t.Child.PaneID}
}
func (m *reader) ask(mode string) tea.Cmd {
	if strings.TrimSpace(m.field) == "" || m.mark == nil {
		return nil
	}
	a := &m.aside
	modes, _ := a.modes()
	if !slices.Contains(modes, mode) {
		m.notice = "this aside does not offer " + mode
		return nil
	}
	if m.local.Aside != nil {
		m.notice = "reconcile the pending question first"
		return nil
	}
	req := api.ReviewAsideTurnRequest{Mode: mode, Question: m.field, ObservedRoot: a.controls.CurrentRoot}
	if a.turn.Child == nil {
		if a.setup.Profile == "" || a.setup.CWD == "" {
			m.notice = "choose an execution profile and directory"
			return nil
		}
		if !slices.ContainsFunc(m.opening.Sessions, func(r reviewSession) bool { return r.Ref.SessionRef() == a.setup.Supervisor }) {
			m.notice = "choose a live supervisor"
			return nil
		}
		setup, mark := a.setup, markRef(*m.mark)
		req.Setup, req.Mark = &setup, &mark
	}
	d := m.local
	p := &localAside{ID: a.id, Action: reviewID(), Request: req}
	d.Aside = p
	if !m.save(d) {
		return nil
	}
	a.action = p.Action
	a.turn = api.ReviewAsideTurn{}
	a.answer = ""
	a.observing = false
	home := m.home.Ref
	return m.task(func() (reviewReply, error) {
		t, err := m.client.SubmitAside(m.ctx, home.Machine, home.Handle(), p.ID, p.Action, p.Request)
		return func(m *reader) tea.Cmd { m.aside.turn = t; return m.observeAside(0) }, err
	})
}
func (m *reader) resumeAside() tea.Cmd {
	p := m.local.Aside
	if p == nil {
		return nil
	}
	home := m.home.Ref
	return m.task(func() (reviewReply, error) {
		t, err := m.client.ResumeAside(m.ctx, home.Machine, home.Handle(), p.ID, p.Action)
		if missingReview(err) {
			t, err = m.client.SubmitAside(m.ctx, home.Machine, home.Handle(), p.ID, p.Action, p.Request)
		}
		return func(m *reader) tea.Cmd { m.aside.turn = t; return m.observeAside(0) }, err
	})
}

type asideUpdate struct {
	interaction api.Interaction
	home        fleetclient.Reference
	id, action  string
	turn        api.ReviewAsideTurn
	controls    api.ReviewControls
	answer      string
	err         error
}

func (m *reader) observeAside(delay time.Duration) tea.Cmd {
	a := &m.aside
	if a.observing || a.action == "" {
		return nil
	}
	a.observing = true
	home, id, action := m.home.Ref, a.id, a.action
	// Observe a visible exchange after each completed read. Folding or closing
	// stops the cadence. ReadAside only reconciles the existing action and result.
	return func() tea.Msg {
		msg := asideUpdate{home: home, id: id, action: action}
		if delay > 0 {
			t := time.NewTimer(delay)
			defer t.Stop()
			select {
			case <-t.C:
			case <-m.ctx.Done():
				return nil
			}
		}
		ctx, cancel := context.WithTimeout(m.ctx, 15*time.Second)
		defer cancel()
		msg.turn, msg.err = m.client.ReadAside(ctx, home.Machine, home.Handle(), id, action)
		if msg.err != nil {
			return msg
		}
		if ref := childRef(msg.turn); !ref.IsZero() {
			msg.controls, msg.interaction, _ = m.inspectRef(ref)
		}
		if r := msg.turn.Result; r != nil && r.State == api.JobAnswered {
			path := "/v1/reviews/" + home.Handle() + "/asides/" + id + "/turns/" + action + "/result?offset="
			var data []byte
			for pos := 0; pos < r.Length; {
				var page api.ReviewAsidePage
				if err := m.client.Review(ctx, home.Machine, "GET", path+strconv.Itoa(pos), nil, &page); err != nil {
					msg.err = err
					return msg
				}
				part, err := base64.StdEncoding.DecodeString(page.Page)
				if err != nil || page.Offset != pos || len(part) == 0 || len(part) > r.Length-pos || r.Length > api.JobAnswerLimit {
					msg.err = errors.New("aside answer page unavailable")
					return msg
				}
				data = append(data, part...)
				pos += len(part)
			}
			if fmt.Sprintf("%x", sha256.Sum256(data)) != r.SHA256 {
				msg.err = errors.New("aside answer digest changed")
				return msg
			}
			msg.answer = string(data)
		}
		return msg
	}
}
func (m *reader) acceptAside(msg asideUpdate) tea.Cmd {
	a := &m.aside
	if msg.home != m.home.Ref || msg.id != a.id || msg.action != a.action {
		return nil
	}
	a.observing = false
	if msg.err != nil {
		if m.panel == "question" {
			m.notice = reviewError(msg.err)
		}
		return nil
	}
	t := msg.turn
	a.turn, a.controls, a.answer, a.interaction = t, msg.controls, msg.answer, msg.interaction
	a.setup = t.Launch.Setup
	ref := api.ReviewAsideTurnRef{AsideID: t.AsideID, ActionID: t.ActionID}
	if !slices.Contains(m.turns, ref) {
		m.turns = append(m.turns, ref)
	}
	if a.markID == "" {
		a.markID, a.revision = t.Mark.ID, t.Mark.Revision
		if m.panel == "question" {
			mark := api.ReviewMark{ID: t.Mark.ID, Revision: t.Mark.Revision, Snapshot: t.Launch.Snapshot}
			for _, kept := range m.marks {
				if kept.ID == mark.ID {
					mark.Number = kept.Number
					break
				}
			}
			m.mark = &mark
			m.book = retained(mark)
		}
		if len(t.Launch.Snapshot.Parts) > 0 {
			a.through = t.Launch.Snapshot.Parts[len(t.Launch.Snapshot.Parts)-1].Source.Turn
		}
	}
	if t.Receipt != nil || t.LaunchReceipt != nil && t.LaunchReceipt.State == "refused" {
		d := m.local
		if p := d.Aside; p != nil && p.Action == msg.action && p.ID == msg.id && (t.Receipt == nil || t.Receipt.State != "unknown" && t.Receipt.State != "claimed") {
			d.Aside = nil
			if m.save(d) && m.panel == "question" && m.field == p.Request.Question && t.Receipt != nil && t.Receipt.State != "refused" {
				m.field = ""
				m.fieldCaret = 0
			}
		}
	}
	if t.Result == nil && m.panel == "question" && t.Receipt != nil && slices.Contains([]string{"accepted", "steered", "queued", "claimed"}, t.Receipt.State) {
		return m.observeAside(2 * time.Second)
	}
	return nil
}
func (m *reader) answerPage(quote bool) tea.Cmd {
	a := m.aside
	child := childRef(a.turn)
	if child.IsZero() {
		return nil
	}
	s := api.ReviewSource{Kind: "aside", AsideID: a.id, ExchangeID: a.action}
	page := api.ReviewPage{ID: a.id, Session: child.SessionRef(), TabLabel: "aside", Blocks: []api.ReviewBlock{{ID: a.action, VisibleText: a.answer, Source: s}}}
	m.returns = append(m.returns, m.book)
	m.book = reading{page: page}
	m.panel, m.focus = "page", "page"
	m.mark = nil
	if quote && len(a.answer) <= 32<<10 {
		m.book.caret = bookPos{0, len(a.answer)}
		return m.beginPassage("quote")
	}
	return nil
}
func (m *reader) asideChoices() tea.Cmd {
	var c []reviewChoice
	open := func(id, action string) tea.Cmd {
		m.aside = asideEditor{id: id, action: action}
		m.field, m.fieldCaret = "", 0
		m.panel, m.focus = "question", "question"
		return m.observeAside(0)
	}
	if p := m.local.Aside; p != nil {
		c = append(c, reviewChoice{"pending question", func() tea.Cmd { return open(p.ID, p.Action) }})
	}
	for _, ref := range m.turns {
		c = append(c, reviewChoice{"aside " + ref.AsideID + " · " + ref.ActionID, func() tea.Cmd { return open(ref.AsideID, ref.ActionID) }})
	}
	m.choose("asides", c)
	return nil
}
