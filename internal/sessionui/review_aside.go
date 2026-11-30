package sessionui

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

// Save the exact question and launch choice before a possibly ambiguous first contact.
type localAside struct {
	ID, Action      string
	PreviousAction  string
	Digest          string
	Caret, Revision int
	Request         api.ReviewAsideTurnRequest
}
type questionDraft struct {
	Text            string
	Caret, Revision int
	AsideID         string
	Mark            api.ReviewMarkRef
}

func (d desktopDraft) pendingQuestion(id, action string) *localAside {
	for _, p := range d.Asides {
		if p.ID == id && p.Action == action {
			return p
		}
	}
	return nil
}

func (d *desktopDraft) releaseQuestion(p *localAside) {
	d.Asides = slices.DeleteFunc(slices.Clone(d.Asides), func(prior *localAside) bool { return prior.ID == p.ID && prior.Action == p.Action })
}

func (a asideEditor) questionKey() string {
	if a.action != "" {
		return a.action
	}
	return a.markID
}

// Copy the edited map before changing it so a failed private write leaves the
// in-memory draft at the same revision as its file.
func (d *desktopDraft) editQuestions() {
	d.Questions = maps.Clone(d.Questions)
	if d.Questions == nil {
		d.Questions = make(map[string]questionDraft)
	}
}

func (m *reader) editField(text string, caret int) {
	changed := text != m.field
	if !changed && m.fieldCaret == caret {
		return
	}
	if changed {
		caret = fieldBoundary(text, caret)
	}
	if m.focus.panel == questionPanel {
		d := m.local
		key := m.aside.questionKey()
		q := d.Questions[key]
		if changed {
			q.Revision++
		}
		q.Text, q.Caret, q.AsideID = text, caret, m.aside.id
		if m.aside.markID != "" {
			q.Mark = api.ReviewMarkRef{ID: m.aside.markID, Revision: m.aside.revision}
		}
		d.editQuestions()
		d.Questions[key] = q
		if !m.save(d) {
			return
		}
	}
	m.field, m.fieldCaret = text, caret
}

type asideEditor struct {
	interaction                 api.Interaction
	revision                    int
	id, action, markID, through string
	setup                       api.ReviewAsideSetup
	turn                        api.ReviewAsideTurn
	controls                    api.ReviewControls
	answer                      reading
	observing                   bool
}

func (a asideEditor) has(mark string) bool { return a.markID == mark && a.id != "" }
func (a asideEditor) heading() string {
	if a.setup.Scope == "through" {
		return "through turn " + a.through + " · includes turn end"
	}
	return "excerpt only"
}
func (m *reader) asideContext() []string {
	a := m.aside
	host := a.setup.Machine
	for _, machine := range m.machines {
		if machine.Handle == host {
			host = machine.Label
			break
		}
	}
	name := a.setup.Profile + " on " + host
	if a.setup.Scope == "through" && m.mark != nil && m.mark.Snapshot.History != nil {
		name += " · " + m.mark.Snapshot.History.Account
	}
	state := ""
	if a.turn.Receipt != nil {
		state = " · " + a.turn.Receipt.State
	}
	if a.turn.Result != nil {
		state = " · " + string(a.turn.Result.State)
	}
	return []string{name, "can act in " + a.setup.CWD + state}
}
func (a asideEditor) modes() ([]string, bool) {
	if a.turn.Child == nil && a.action == "" && a.setup.Profile != "" && a.setup.CWD != "" {
		return []string{"direct"}, false
	}
	return a.controls.AvailableModes, a.controls.CurrentRoot != "" || a.controls.Activity == "working"
}
func (m *reader) showQuestion() tea.Cmd {
	m.focus = questionPanel.body()
	q := m.local.Questions[m.aside.questionKey()]
	m.field, m.fieldCaret = q.Text, fieldBoundary(q.Text, q.Caret)
	return m.observeAside(0)
}

// Reopen the active editor for this exact revision, or the latest saved
// exchange that edited it. A new question has no exchange to resume.
func (m *reader) questionFor(mark api.ReviewMarkRef) asidePassage {
	visit := asidePassage{mark: mark}
	if m.aside.has(mark.ID) && m.aside.revision == mark.Revision {
		visit.asideExchange = asideExchange{m.aside.id, m.aside.action}
		return visit
	}
	var revision int
	for key, q := range m.local.Questions {
		if key != mark.ID && q.Mark == mark && (q.Revision > revision || q.Revision == revision && key > visit.ActionID) {
			visit.asideExchange = asideExchange{q.AsideID, key}
			revision = q.Revision
		}
	}
	return visit
}

func (m *reader) openQuestion(mark api.ReviewMark, visit asidePassage) tea.Cmd {
	if m.aside.has(mark.ID) && m.aside.revision == mark.Revision {
		return m.showQuestion()
	}
	m.aside = asideEditor{id: newUUID(), markID: mark.ID, revision: mark.Revision, setup: api.ReviewAsideSetup{Scope: "excerpt", Machine: m.home.Ref.Machine, Supervisor: m.home.Ref.SessionRef(), Profile: m.home.Profile, CWD: m.home.CWD}}
	if !slices.Contains(m.opening.Profiles[m.home.Ref.Machine], m.aside.setup.Profile) {
		m.aside.setup.Profile = ""
	}
	parts := mark.Snapshot.Parts
	if mark.Snapshot.History != nil && len(parts) > 0 {
		m.aside.through = parts[len(parts)-1].Source.Turn
		m.useHistory(mark.Snapshot)
	}
	if visit.ActionID != "" {
		m.aside.id, m.aside.action = visit.AsideID, visit.ActionID
		if p := m.local.pendingQuestion(visit.AsideID, visit.ActionID); p != nil && p.Request.Setup != nil {
			m.aside.setup = *p.Request.Setup
		}
	}
	return m.showQuestion()
}

func (m *reader) useHistory(s api.ReviewSnapshot) {
	a := &m.aside.setup
	a.Scope, a.Machine = "through", s.Session.Machine
	a.Profile, a.CWD = s.History.Profile, s.History.CWD
	// The execution host verifies the saved selection and its original actor.
	a.Origin = nil
}

type questionEditor struct {
	aside, key string
	mark       api.ReviewMarkRef
	text       string
}

// The home binds each exchange to its launched child and sealed answer.
type asideExchange api.ReviewAsideTurnRef

func (asideExchange) changedNotice() string { return "aside changed, choose again" }

type asidePassage struct {
	asideExchange
	mark api.ReviewMarkRef
}

type questionSend struct {
	asidePassage
	revision             int
	mode, question, root string
	target               api.ReviewTarget
	setup                api.ReviewAsideSetup
	origin               api.ReviewTarget
	hasOrigin            bool
}

func (m *reader) asideActions() []readerAction {
	a := &m.aside
	exchange := asideExchange{a.id, a.action}
	editor := questionEditor{a.id, a.questionKey(), api.ReviewMarkRef{ID: a.markID, Revision: a.revision}, m.field}
	actions := []readerAction{
		{label: "back to passage", run: m.back},
		{label: "edit question", run: func() tea.Cmd { m.focus.onActions = false; return nil }, operand: exchange},
		newline(m, editor, m.fieldCaret),
	}
	add := func(label string, run func() tea.Cmd) *readerAction {
		actions = append(actions, readerAction{label: label, run: run, operand: exchange})
		return &actions[len(actions)-1]
	}
	if a.action == "" {
		if a.through != "" {
			label := "excerpt only"
			if a.setup.Scope == "excerpt" {
				label = "through turn " + a.through
			}
			add(label, func() tea.Cmd {
				if a.setup.Scope == "through" {
					a.setup.Scope = "excerpt"
					a.setup.Origin = nil
				} else {
					m.useHistory(m.mark.Snapshot)
				}
				return nil
			})
		}
		if a.setup.Scope == "excerpt" {
			add("execution profile and directory", func() tea.Cmd {
				var c []reviewChoice
				for _, r := range m.opening.Sessions {
					for _, p := range m.opening.Profiles[r.Ref.Machine] {
						c = append(c, reviewChoice{label: p + " · " + r.Host + " · can act in " + r.CWD, selectIt: func() tea.Cmd {
							a.setup.Machine, a.setup.Profile, a.setup.CWD = r.Ref.Machine, p, r.CWD
							m.focus = questionPanel.body()
							return nil
						}})
					}
				}
				m.choose("execution profile and directory", c)
				return nil
			})
		}
		supervisor := "choose live supervisor"
		for _, r := range m.opening.Sessions {
			if r.Ref.SessionRef() == a.setup.Supervisor {
				supervisor = "supervisor · " + r.label()
				break
			}
		}
		add(supervisor, func() tea.Cmd {
			var c []reviewChoice
			for _, r := range m.opening.Sessions {
				c = append(c, reviewChoice{label: r.label(), selectIt: func() tea.Cmd {
					a.setup.Supervisor = r.Ref.SessionRef()
					m.focus = questionPanel.body()
					return nil
				}})
			}
			m.choose("choose live supervisor", c)
			return nil
		})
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
		req := m.questionRequest(mode)
		offer := questionSend{asidePassage: asidePassage{asideExchange: exchange}, revision: m.local.Questions[editor.key].Revision,
			mode: req.Mode, question: req.Question, root: req.ObservedRoot, target: a.controls.Target}
		if m.mark != nil {
			offer.mark = markRef(*m.mark)
		}
		if req.Setup != nil {
			offer.setup = *req.Setup
			if req.Setup.Origin != nil {
				offer.origin, offer.hasOrigin, offer.setup.Origin = *req.Setup.Origin, true, nil
			}
		}
		add(label, func() tea.Cmd { return m.ask(req) }).operand = offer
	}
	if a.action != "" {
		add("refresh answer", func() tea.Cmd { return m.observeAside(0) })
	}
	t := a.turn
	if p := m.local.pendingQuestion(a.id, a.action); p != nil {
		add("resume same question", func() tea.Cmd { return m.submitQuestion(p, true) })
	} else if t.AsideID == a.id && t.ActionID == a.action && t.ActionID != "" && t.Receipt == nil && t.Result == nil &&
		(t.LaunchReceipt == nil || t.LaunchReceipt.State != "unknown" && t.LaunchReceipt.State != "refused") {
		add("review saved question", func() tea.Cmd {
			m.sharedTurn = &t
			m.focus, m.index, m.control = resumePanel.body(), 0, 0
			return nil
		})
	}
	if t := a.turn.Child; t != nil {
		label := "open aside terminal"
		if len(a.controls.AvailableModes) == 0 && a.turn.Result == nil {
			label = "inspect aside terminal"
		}
		if a.approval() {
			label = "needs approval · open aside"
		}
		add(label, func() tea.Cmd {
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
		})
	}
	if r := a.turn.Receipt; r != nil && r.ActualRoot != "" && a.turn.Result == nil {
		add("stop turn "+r.ActualRoot, func() tea.Cmd {
			id, action, root, home := a.id, a.action, r.ActualRoot, m.home.Ref
			return m.task(func() (reviewReply, error) {
				out, err := m.client.StopAside(m.ctx, home.Machine, home.Handle(), id, action, root)
				return func(m *reader) tea.Cmd { m.notice = out.State + " " + out.Reason; return m.observeAside(0) }, err
			})
		})
	}
	if len(a.answer.page.Blocks) != 0 {
		add("read answer", func() tea.Cmd { return m.answerPage(false) })
		add("quote answer", func() tea.Cmd { return m.answerPage(true) })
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
func (m *reader) questionRequest(mode string) api.ReviewAsideTurnRequest {
	a := &m.aside
	req := api.ReviewAsideTurnRequest{Mode: mode, Question: m.field, ObservedRoot: a.controls.CurrentRoot}
	if a.turn.Child == nil && m.mark != nil {
		setup, mark := a.setup, markRef(*m.mark)
		req.Setup, req.Mark = &setup, &mark
	}
	return req
}

func (m *reader) ask(req api.ReviewAsideTurnRequest) tea.Cmd {
	if strings.TrimSpace(req.Question) == "" || m.mark == nil {
		return nil
	}
	a := &m.aside
	modes, _ := a.modes()
	if !slices.Contains(modes, req.Mode) {
		m.notice = "this aside does not offer " + req.Mode
		return nil
	}
	q := m.local.Questions[a.questionKey()]
	pending := m.local.pendingQuestion(a.id, a.action)
	if pending != nil && pending.Revision == q.Revision {
		m.notice = "this question revision already has a submission"
		return nil
	}
	var firstMark *api.ReviewMark
	if req.Setup != nil {
		if req.Setup.Profile == "" || req.Setup.CWD == "" {
			m.notice = "choose an execution profile and directory"
			return nil
		}
		if !slices.ContainsFunc(m.opening.Sessions, func(r reviewSession) bool { return r.Ref.SessionRef() == req.Setup.Supervisor }) {
			m.notice = "choose a live supervisor"
			return nil
		}
		firstMark = m.mark
	}
	d := m.local
	literal := review.RenderAsideQuestion(firstMark, req.Question)
	q.Text, q.Caret, q.AsideID = req.Question, m.fieldCaret, a.id
	q.Mark = markRef(*m.mark)
	p := &localAside{Revision: q.Revision, ID: a.id, Action: newUUID(), PreviousAction: a.action, Request: req, Caret: m.fieldCaret, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(literal)))}
	d.Asides = append(slices.Clone(d.Asides), p)
	d.editQuestions()
	delete(d.Questions, a.questionKey())
	if pending != nil {
		prior := q
		prior.Text, prior.Caret, prior.Revision = pending.Request.Question, pending.Caret, pending.Revision
		d.Questions[pending.Action] = prior
	}
	d.Questions[p.Action] = q
	if !m.save(d) {
		return nil
	}
	a.action, a.turn, a.answer, a.observing = p.Action, api.ReviewAsideTurn{}, reading{}, false
	return m.submitQuestion(p, false)
}

func (m *reader) savedMark(ref *api.ReviewMarkRef) *api.ReviewMark {
	if ref != nil {
		for _, kept := range m.marks {
			if markRef(kept) == *ref {
				return &kept
			}
		}
	}
	return nil
}

func (m *reader) resumeShared() tea.Cmd {
	t := m.sharedTurn
	if t == nil || t.AsideID != m.aside.id || t.ActionID != m.aside.action {
		return nil
	}
	if p := m.local.pendingQuestion(t.AsideID, t.ActionID); p != nil {
		return m.submitQuestion(p, true)
	}
	if t.PayloadDigest == "" {
		m.notice = "home did not return the frozen question digest"
		return nil
	}
	home := m.home.Ref
	return m.task(func() (reviewReply, error) {
		turn, err := m.client.ResumeAside(m.ctx, home.Machine, home.Handle(), t.AsideID, t.ActionID, t.PayloadDigest)
		return func(m *reader) tea.Cmd {
			m.back()
			m.aside.turn = turn
			return m.observeAside(0)
		}, err
	})
}

func (m *reader) submitQuestion(p *localAside, resume bool) tea.Cmd {
	if p.Digest == "" {
		m.notice = "saved question is missing its original payload digest"
		return nil
	}
	home := m.home.Ref
	path := m.base() + "/asides/" + url.PathEscape(p.ID) + "/turns/" + url.PathEscape(p.Action)
	return m.task(func() (reviewReply, error) {
		var turn api.ReviewAsideTurn
		var err error
		if resume {
			err = m.client.Review(m.ctx, home.Machine, "GET", path, nil, &turn)
			if err != nil && !missingReview(err) {
				return nil, err
			}
		}
		if !resume || missingReview(err) {
			err = m.client.Review(m.ctx, home.Machine, "PUT", path, p.Request, &turn)
			if definiteRefusal(err) {
				return func(m *reader) tea.Cmd {
					d := m.local
					if d.pendingQuestion(p.ID, p.Action) == nil {
						return nil
					}
					d.releaseQuestion(p)
					q := d.Questions[p.Action]
					key := p.PreviousAction
					if key == "" && p.Request.Mark != nil {
						key = p.Request.Mark.ID
					}
					d.editQuestions()
					delete(d.Questions, p.Action)
					d.Questions[key] = q
					if m.save(d) {
						m.notice = reviewError(err)
						if m.aside.id == p.ID && m.aside.action == p.Action {
							m.aside.action = p.PreviousAction
							m.aside.observing = false
							if p.PreviousAction != "" {
								return m.observeAside(0)
							}
							if p.Request.Mark != nil {
								m.aside.markID, m.aside.revision = p.Request.Mark.ID, p.Request.Mark.Revision
							}
						}
					}
					return nil
				}, nil
			}
			if err != nil {
				return nil, err
			}
		}
		// Home already owns this exact action. Later failures retain it even
		// when a downstream refusal has the same code as a reservation refusal.
		t, err := m.client.ResumeAside(m.ctx, home.Machine, home.Handle(), p.ID, p.Action, p.Digest)
		return func(m *reader) tea.Cmd {
			if m.aside.id != p.ID || m.aside.action != p.Action || m.local.pendingQuestion(p.ID, p.Action) == nil {
				return nil
			}
			m.aside.action, m.aside.turn, m.aside.answer, m.aside.observing = p.Action, turn, reading{}, false
			if err != nil {
				m.notice = reviewError(err)
				return nil
			}
			m.aside.turn = t
			return m.observeAside(0)
		}, nil
	})
}

type asideUpdate struct {
	interaction api.Interaction
	home        fleetclient.Reference
	id, action  string
	turn        api.ReviewAsideTurn
	controls    api.ReviewControls
	answer      reading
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
			if len(data) == 0 {
				return msg
			}
			source := api.ReviewSource{Kind: "aside", AsideID: id, ExchangeID: action}
			block := api.ReviewBlock{ID: action, VisibleText: string(data), Source: source}
			msg.answer = capturedPage(api.ReviewPage{ID: id, Session: childRef(msg.turn).SessionRef(), TabLabel: "aside", Blocks: []api.ReviewBlock{block}})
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
		if m.focus.panel == questionPanel {
			m.notice = reviewError(msg.err)
		}
		return nil
	}
	t := msg.turn
	if len(msg.answer.page.Blocks) == 0 || len(a.answer.page.Blocks) == 0 || a.turn.Result.SHA256 != t.Result.SHA256 {
		a.answer = msg.answer
	}
	a.turn, a.controls, a.interaction = t, msg.controls, msg.interaction
	a.setup = t.Launch.Setup
	ref := api.ReviewAsideTurnRef{AsideID: t.AsideID, ActionID: t.ActionID}
	if !slices.Contains(m.turns, ref) {
		m.turns = append(m.turns, ref)
	}
	if a.markID == "" {
		a.markID, a.revision = t.Mark.ID, t.Mark.Revision
		source := t.Launch.Snapshot
		if t.SourceSnapshot != nil {
			source = *t.SourceSnapshot
		}
		if m.focus.panel == questionPanel {
			mark := api.ReviewMark{ID: t.Mark.ID, Revision: t.Mark.Revision, Snapshot: source}
			for _, kept := range m.marks {
				if kept.ID == mark.ID {
					mark.Number = kept.Number
					break
				}
			}
			m.mark = &mark
			m.replaceReading(retained(mark))
			m.revealCaret()
		}
		if len(source.Parts) > 0 {
			a.through = source.Parts[len(source.Parts)-1].Source.Turn
		}
	}
	if m.focus.panel == questionPanel && t.Receipt != nil && t.Receipt.State == "refused" {
		m.notice = t.Receipt.Reason
	}
	if p := m.local.pendingQuestion(msg.id, msg.action); p != nil {
		accepted := t.Receipt != nil && (t.Receipt.State == "accepted" || t.Receipt.State == "steered")
		refused := t.Receipt != nil && t.Receipt.State == "refused" || t.LaunchReceipt != nil && t.LaunchReceipt.State == "refused"
		if accepted || refused {
			d := m.local
			d.releaseQuestion(p)
			q, ok := d.Questions[p.Action]
			clear := accepted && ok && q.Revision == p.Revision && q.Caret == p.Caret && q.Text == p.Request.Question
			if clear {
				d.editQuestions()
				delete(d.Questions, p.Action)
			}
			if m.save(d) && clear && m.focus.panel == questionPanel {
				m.field, m.fieldCaret = "", 0
			}
		}
	}
	if t.Result == nil && m.focus.panel == questionPanel && t.Receipt != nil && slices.Contains([]string{"accepted", "steered", "queued", "claimed"}, t.Receipt.State) {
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
	m.pushReading()
	m.replaceReading(a.answer)
	m.aside.answer.wrapped = nil
	m.book.page.Session = child.SessionRef()
	m.book.top = bookPos{}
	m.focus = pagePanel.body()
	m.mark = nil
	if size := len(m.book.page.Blocks[0].VisibleText); quote && size <= api.ReviewTextLimit {
		m.book.caret = bookPos{0, size}
		return m.beginPassage("quote")
	}
	return nil
}
func (m *reader) asideChoices() tea.Cmd {
	var c []reviewChoice
	open := func(id, action string) tea.Cmd {
		m.aside = asideEditor{id: id, action: action}
		if p := m.local.pendingQuestion(id, action); p != nil && p.Request.Setup != nil {
			m.aside.setup = *p.Request.Setup
			m.mark = m.savedMark(p.Request.Mark)
			if m.mark == nil {
				m.replaceReading(reading{})
			} else {
				m.replaceReading(retained(*m.mark))
				m.revealCaret()
			}
		}
		return m.showQuestion()
	}
	for _, p := range m.local.Asides {
		c = append(c, reviewChoice{label: "pending question · " + p.Action, selectIt: func() tea.Cmd { return open(p.ID, p.Action) }})
	}
	for _, ref := range m.turns {
		c = append(c, reviewChoice{label: "aside " + ref.AsideID + " · " + ref.ActionID, selectIt: func() tea.Cmd { return open(ref.AsideID, ref.ActionID) }})
	}
	m.choose("asides", c)
	return nil
}
