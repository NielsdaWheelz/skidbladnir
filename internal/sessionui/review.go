package sessionui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

type reviewSession struct {
	Ref                      fleetclient.Reference
	Name, Host, CWD, Profile string
}

func (s reviewSession) label() string { return s.Name + " on " + s.Host }

type reviewOpening struct {
	Session     reviewSession
	Sessions    []reviewSession
	Profiles    map[string][]string
	Page        api.ReviewPage
	Request     api.ReviewPageRequest
	StateDir    string
	ReadFailure string
}
type reviewClosed struct {
	ref, failedRef fleetclient.Reference
	err            error
}

func pageRequest(ref fleetclient.Reference, kind string, file *api.ReviewFile, cursor string) api.ReviewPageRequest {
	return api.ReviewPageRequest{Target: api.Target{TmuxID: ref.TmuxID, IdentityToken: ref.IdentityToken, PaneID: ref.PaneID}, Kind: kind, File: file, Cursor: cursor}
}
func (m *model) openReader(ref fleetclient.Reference, worktree string, file *api.ReviewFile) tea.Cmd {
	kind := "terminal"
	if file != nil {
		kind = "diff"
	}
	req := pageRequest(ref, kind, file, "")
	req.Worktree = worktree
	return m.openPassageReader(ref, req)
}

func (m *model) openCheckoutReader(ref fleetclient.Reference, folder, section, oid string) tea.Cmd {
	req := pageRequest(ref, "checkout", nil, "")
	req.Worktree, req.Checkout = folder, &api.ReviewCheckout{Section: section, OID: oid}
	return m.openPassageReader(ref, req)
}

func (m *model) openPassageReader(ref fleetclient.Reference, req api.ReviewPageRequest) tea.Cmd {
	if m.side.popup {
		return nil
	}
	opening := reviewOpening{Request: req, StateDir: m.rail.client.StateDirectory(), Profiles: make(map[string][]string)}
	for _, peer := range m.peers {
		if !peer.OK {
			continue
		}
		for _, p := range peer.Profiles {
			if p.Managed {
				opening.Profiles[peer.Machine] = append(opening.Profiles[peer.Machine], p.Key)
			}
		}
		for _, s := range peer.Sessions {
			row := reviewSession{Ref: s.Ref.Reference, Name: s.Name, Host: peer.Label, CWD: s.CWD, Profile: s.LaunchProfile}
			if s.Agent != nil && s.Agent.Profile != "" {
				row.Profile = s.Agent.Profile
			}
			opening.Sessions = append(opening.Sessions, row)
			if row.Ref == ref {
				opening.Session = row
			}
		}
	}
	if !ref.IsZero() && opening.Session.Ref.IsZero() {
		if req.Worktree != "" {
			m.answerSide("this pane is no longer listed.")
		} else {
			m.fail("this pane is no longer listed.")
		}
		return nil
	}
	m.side.popup = true
	ctx, client, comp := m.ctx, m.client, m.rail.client
	return func() tea.Msg {
		if !ref.IsZero() {
			// Freeze before display-popup takes keyboard focus.
			err := client.Review(ctx, ref.Machine, "POST", "/v1/review-pages", req, &opening.Page)
			if err != nil {
				if req.Worktree != "" {
					return reviewClosed{failedRef: ref, err: err}
				}
				opening.ReadFailure = reviewError(err)
			}
		}
		data, err := json.Marshal(opening)
		if err != nil {
			return reviewClosed{err: err}
		}
		result, err := comp.Review(ctx, data)
		var dest fleetclient.Reference
		if err == nil && len(result) > 0 {
			dest, err = fleetclient.DecodeReference(string(result))
		}
		return reviewClosed{ref: dest, err: err}
	}
}
func (m *model) readerClosed(done reviewClosed) tea.Cmd {
	m.side.popup = false
	if done.err != nil {
		switch {
		case done.failedRef.IsZero():
			m.fail("could not open or finish passage review.")
		case m.rail.visit != nil && m.rail.visit.ref.SessionEqual(done.failedRef):
			m.answerSide(reviewError(done.err))
		}
		return nil
	}
	if done.ref.IsZero() {
		return nil
	}
	if v := m.rail.visit; v != nil && v.ref == done.ref {
		return m.returnStageKeys(v.id)
	}
	return m.enter(done.ref)
}
func reviewError(err error) string {
	var f *fleetclient.Failure
	if errors.As(err, &f) && f.Message != "" {
		return f.Message
	}
	return err.Error()
}

type pendingSend struct {
	ID, Digest, PayloadKind, State string
	Revision                       int
	Request                        json.RawMessage
}
type desktopDraft struct {
	Home        reviewSession
	Draft       editorDraft
	Pending     []pendingSend
	Disposition string
	Asides      []*localAside
	Questions   map[string]questionDraft
}
type reviewPanel uint8

const (
	pagePanel reviewPanel = iota
	draftPanel
	notePanel
	questionPanel
	searchPanel
	foldPanel
	choosePanel
	resumePanel
)

// Each panel's body and its action bar are the only keyboard targets.
type reviewFocus struct {
	panel     reviewPanel
	onActions bool
}

func (p reviewPanel) body() reviewFocus { return reviewFocus{panel: p} }

type reader struct {
	ctx                     context.Context
	client                  *fleetclient.Client
	opening                 reviewOpening
	handoff, path           string
	lock                    *os.File
	home, source, dest      reviewSession
	machines                []fleetclient.Machine
	controls                api.ReviewControls
	inspectID               uint64
	local                   desktopDraft
	book                    reading
	readingID               uint64
	returns                 []reading
	marks, pendingMarks     []api.ReviewMark
	markOrder, pendingOrder string
	states                  map[api.ReviewMarkRef]string
	deliveries              []api.ReviewDeliverySummary
	receiptRevision         uint64
	refreshPassages         bool
	turns                   []api.ReviewAsideTurnRef
	width, height           int
	focus                   reviewFocus
	control, index, listTop int
	choices                 []reviewChoice
	chooser                 *reviewChooser
	recovering              map[string]bool
	notice, field, search   string
	fieldCaret              int
	mark                    *api.ReviewMark
	request                 api.ReviewPageRequest
	reconcile               []string
	loading, drag           bool
	dragStart               bookPos
	draftReturn             bool
	aside                   asideEditor
	sharedTurn              *api.ReviewAsideTurn
	hits                    []reviewHit
	paintedReadingID        uint64
	pressed                 *reviewHit
	fieldReturn             string
}

// A chooser borrows the action bar. Its caller still owns the editor contents,
// caret and reading position. Each opening gets its own identity.
type reviewChooser struct {
	panel        reviewPanel
	index, top   int
	deliveryID   string
	deliveryMenu bool
}

func (m *reader) returnFromChooser() {
	c := m.chooser
	m.focus, m.index, m.listTop = c.panel.body(), c.index, c.top
	m.chooser, m.choices, m.control = nil, nil, 0
}

type reviewChoice struct {
	key      string // stable across a delivery menu refresh within this opening
	label    string
	selectIt func() tea.Cmd
}
type reviewReply func(*reader) tea.Cmd

func RunReview(ctx context.Context, client *fleetclient.Client, input, output *os.File) error {
	path := os.Getenv("SKID_REVIEW_OPEN")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var opening reviewOpening
	if err = json.Unmarshal(data, &opening); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := &reader{ctx: ctx, client: client, opening: opening, handoff: path, home: opening.Session, source: opening.Session, dest: opening.Session, book: capturedPage(opening.Page), request: opening.Request, machines: client.Machines(), width: 80, height: 24, notice: opening.ReadFailure}
	if !m.home.Ref.IsZero() {
		if err := m.openDraft(); err != nil {
			return err
		}
	}
	defer func() {
		if m.lock != nil {
			m.lock.Close()
		}
	}()
	_, err = tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(input), tea.WithOutput(output)).Run()
	return err
}
func (m *reader) openDraft() error {
	path := filepath.Join(m.opening.StateDir, "desktop-drafts", m.home.Ref.Handle()+".json")
	ctx, cancel := context.WithTimeout(m.ctx, 150*time.Millisecond)
	defer cancel()
	lock, err := privatefile.Lock(ctx, path+".lock")
	if err != nil {
		return fmt.Errorf("draft is already open or unavailable: %w", err)
	}
	var d desktopDraft
	file, err := privatefile.Open(path)
	if err == nil {
		err = errors.Join(json.NewDecoder(file).Decode(&d), file.Close())
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		lock.Close()
		return err
	}
	if m.lock != nil {
		m.lock.Close()
	}
	m.lock, m.path, m.local = lock, path, d
	return nil
}
func (m *reader) save(d desktopDraft) bool {
	d.Home = m.home
	data, err := json.Marshal(d)
	if err == nil {
		err = privatefile.WriteFile(m.path, data)
	}
	if err != nil {
		m.notice = "could not save the local draft"
		return false
	}
	m.local = d
	return true
}
func (m *reader) Init() tea.Cmd {
	if m.home.Ref.IsZero() {
		return m.retainedList()
	}
	return m.loadCollection()
}
func (m *reader) base() string { return "/v1/reviews/" + m.home.Ref.Handle() }
func markRef(m api.ReviewMark) api.ReviewMarkRef {
	return api.ReviewMarkRef{ID: m.ID, Revision: m.Revision}
}
func (m *reader) updateDraft(lo, hi int, segs ...draftSegment) bool {
	d := m.local
	d.Draft = editSegments(d.Draft, lo, hi, segs...)
	return m.save(d)
}
func (m *reader) insertMarks(marks ...api.ReviewMark) bool {
	var segs []draftSegment
	for _, mark := range marks {
		segs = append(segs, draftSegment{Reference: &mark})
	}
	return m.updateDraft(m.local.Draft.Caret, m.local.Draft.Caret, segs...)
}
func (m *reader) task(work func() (reviewReply, error)) tea.Cmd {
	if m.loading {
		return nil
	}
	m.loading = true
	return func() tea.Msg {
		apply, err := work()
		return reviewReply(func(m *reader) tea.Cmd {
			m.loading = false
			if err != nil {
				m.notice = reviewError(err)
			} else if apply != nil {
				if next := apply(m); next != nil {
					return next
				}
			}
			for len(m.reconcile) > 0 {
				id := m.reconcile[0]
				m.reconcile = m.reconcile[1:]
				if next := m.deliver(id, "observe", nil); next != nil {
					return next
				}
			}
			return nil
		})
	}
}
func (m *reader) loadCollection() tea.Cmd { return m.readCollection(true) }

func (m *reader) readCollection(observePending bool) tea.Cmd {
	if m.loading {
		return nil
	}
	m.refreshPassages = false
	machine, base := m.home.Ref.Machine, m.base()
	receiptRevision := m.receiptRevision
	return m.task(func() (reviewReply, error) {
		var marks []api.ReviewMark
		states := map[api.ReviewMarkRef]string{}
		var deliveries []api.ReviewDeliverySummary
		var turns []api.ReviewAsideTurnRef
		failed := func(err error) reviewReply {
			return func(m *reader) tea.Cmd {
				m.notice = "could not refresh passages: " + reviewError(err)
				if m.local.Disposition != "" {
					m.notice += " · last delivery: " + m.local.Disposition
				}
				return nil
			}
		}
		for path := base; path != ""; {
			var detail api.ReviewDetail
			if err := m.client.Review(m.ctx, machine, "GET", path, nil, &detail); err != nil {
				if path == base && missingReview(err) {
					break
				}
				return failed(err), nil
			}
			for _, entry := range detail.Marks {
				if entry.Mark == nil || entry.Retained != nil {
					return failed(errors.New("home returned an invalid mark entry")), nil
				}
				marks = append(marks, *entry.Mark)
				states[markRef(*entry.Mark)] = entry.State
			}
			turns = append(turns, detail.Asides...)
			deliveries = append(deliveries, detail.Deliveries...)
			path = ""
			if detail.Next != "" {
				path = base + "?cursor=" + url.QueryEscape(detail.Next)
			}
		}
		return func(m *reader) tea.Cmd {
			// A recovery may have settled a delivery and its marks during this read.
			if receiptRevision != m.receiptRevision {
				return m.readCollection(observePending)
			}
			// The chooser's visible row and its caller's saved fold row are distinct.
			var foldIndex *int
			if m.focus.panel == foldPanel {
				foldIndex = &m.index
			} else if m.focus.panel == choosePanel && m.chooser != nil && m.chooser.panel == foldPanel {
				foldIndex = &m.chooser.index
			}
			if foldIndex != nil {
				old := *foldIndex
				*foldIndex = max(0, min(old, len(marks)-1))
				if old >= 0 && old < len(m.marks) {
					id := m.marks[old].ID
					if i := slices.IndexFunc(marks, func(mark api.ReviewMark) bool { return mark.ID == id }); i >= 0 {
						*foldIndex = i
					}
				}
			}
			m.setMarks(marks, states)
			m.deliveries, m.turns = deliveries, turns
			if m.focus.panel == choosePanel && m.chooser != nil && m.chooser.deliveryMenu {
				m.deliveryChoices(false)
			}
			if observePending {
				m.reconcile = nil
				for _, p := range m.local.Pending {
					m.reconcile = append(m.reconcile, p.ID)
				}
			}
			return nil
		}, nil
	})
}
func missingReview(err error) bool {
	var f *fleetclient.Failure
	return errors.As(err, &f) && f.Code == "ReviewNotFound"
}
func (m *reader) retainedList() tea.Cmd {
	return m.task(func() (reviewReply, error) {
		var choices []reviewChoice
		var missing []string
		seen := map[string]bool{}
		add := func(row reviewSession, label string) {
			handle := row.Ref.Handle()
			if seen[handle] {
				return
			}
			seen[handle] = true
			row.Ref.PaneID = ""
			for _, live := range m.opening.Sessions {
				if row.Ref.SessionEqual(live.Ref) {
					row = live
					break
				}
			}
			choices = append(choices, reviewChoice{label: row.label() + " · " + label, selectIt: func() tea.Cmd {
				prev := m.home
				m.home = row
				if err := m.openDraft(); err != nil {
					m.home = prev
					m.notice = reviewError(err)
					return nil
				}
				m.source, m.dest, m.returns = row, row, nil
				m.replaceReading(reading{})
				m.mark = nil
				m.focus = foldPanel.body()
				return m.loadCollection()
			}})
		}
		for _, machine := range m.machines {
			for path := "/v1/reviews"; path != ""; {
				var page api.ReviewList
				if err := m.client.Review(m.ctx, machine.Handle, "GET", path, nil, &page); err != nil {
					missing = append(missing, machine.Label)
					break
				}
				for _, s := range page.Reviews {
					ref := fleetclient.Reference{Machine: s.Session.Machine, TmuxID: s.Session.TmuxID, IdentityToken: s.Session.IdentityToken}
					add(reviewSession{Ref: ref, Name: s.Handle, Host: machine.Label}, passageCount(s.MarkCount))
				}
				path = ""
				if page.Next != "" {
					path = "/v1/reviews?cursor=" + url.QueryEscape(page.Next)
				}
			}
		}
		// A draft may have been saved before its first home reservation.
		paths, err := filepath.Glob(filepath.Join(m.opening.StateDir, "desktop-drafts", "*.json"))
		if err != nil {
			return nil, err
		}
		for _, path := range paths {
			name := strings.TrimSuffix(filepath.Base(path), ".json")
			if seen[name] {
				continue
			}
			file, err := privatefile.Open(path)
			if err != nil {
				return nil, err
			}
			var d desktopDraft
			err = errors.Join(json.NewDecoder(file).Decode(&d), file.Close())
			if err != nil {
				return nil, err
			}
			if !d.Home.Ref.IsZero() && (len(d.Draft.Segments) > 0 || len(d.Pending) > 0 || len(d.Asides) > 0 || len(d.Questions) > 0) {
				add(d.Home, "local draft")
			}
		}
		return func(m *reader) tea.Cmd {
			m.choose("retained reviews", choices)
			if len(missing) > 0 {
				m.notice = "unavailable: " + strings.Join(missing, ", ")
			}
			return nil
		}, nil
	})
}
func (m *reader) continuation() api.ReviewPageRequest {
	req := m.request
	req.Cursor = m.book.page.NextCursor
	req.AppendTo = ""
	return req
}

func (m *reader) capture(row reviewSession, req api.ReviewPageRequest) tea.Cmd {
	adjoining := m.source.Ref == row.Ref && m.book.mark == nil && len(m.book.page.Blocks) > 0 && (req.Cursor != "" || m.request.Kind != req.Kind || req.Worktree != "")
	if adjoining && req.Cursor == "" {
		if m.book.page.MoreInCapture {
			m.focus = pagePanel.body()
			m.notice = "next page to finish this capture"
			return nil
		}
		parts := m.book.addresses(len(m.book.page.Blocks) - 1)
		req.AppendTo = parts[len(parts)-1].PageID
	}
	return m.task(func() (reviewReply, error) {
		var page api.ReviewPage
		err := m.client.Review(m.ctx, row.Ref.Machine, "POST", "/v1/review-pages", req, &page)
		return func(m *reader) tea.Cmd {
			if adjoining && !page.OmittedBefore {
				start := len(m.book.page.Blocks)
				m.book.appendPage(page)
				if req.Cursor == "" && m.book.anchor == m.book.caret && start < len(m.book.page.Blocks) {
					m.book.anchor = bookPos{block: start}
					m.book.caret = m.book.anchor
				}
			} else {
				m.replaceReading(capturedPage(page))
			}
			m.source, m.request = row, req
			m.returns = nil
			m.mark = nil
			m.notice = ""
			m.focus = pagePanel.body()
			if req.Cursor == "" {
				m.revealCaret()
			}
			return nil
		}, err
	})
}
func (m *reader) choose(title string, c []reviewChoice) {
	m.focus, m.control, m.index, m.listTop = choosePanel.body(), 0, 0, 0
	m.chooser, m.choices = nil, c
	m.fieldReturn = title
}

// A fold row survives refresh by exact revision. Each chooser opening owns
// immutable choices; rebuilding it retires its old actions, even under one label.
type reviewListItem struct {
	mark   api.ReviewMarkRef
	choice *reviewChoice
}

func (m *reader) listItem(i int) reviewListItem {
	switch {
	case m.focus.panel == foldPanel && i >= 0 && i < len(m.marks):
		return reviewListItem{mark: markRef(m.marks[i])}
	case m.focus.panel == choosePanel && i >= 0 && i < len(m.choices):
		return reviewListItem{choice: &m.choices[i]}
	}
	return reviewListItem{}
}

func (m *reader) openSelected() tea.Cmd {
	item := m.listItem(m.index)
	if item.choice != nil {
		m.focus.onActions = false
		return item.choice.selectIt()
	}
	if item.mark.ID != "" {
		m.openMark(m.marks[m.index], false)
	}
	return nil
}
func (m *reader) chooseFromCaller(title string, choices []reviewChoice) {
	caller := &reviewChooser{panel: m.focus.panel, index: m.index, top: m.listTop}
	m.choose(title, choices)
	m.chooser = caller
}
func (m *reader) terminals(dest bool) tea.Cmd {
	var choices []reviewChoice
	for _, row := range m.opening.Sessions {
		choices = append(choices, reviewChoice{label: row.label(), selectIt: func() tea.Cmd {
			if dest {
				m.dest = row
				m.returnFromChooser()
				return m.inspect()
			}
			return m.capture(row, pageRequest(row.Ref, "terminal", nil, ""))
		}})
	}
	if dest {
		m.chooseFromCaller("send to", choices)
	} else {
		m.choose("read from", choices)
	}
	return nil
}
func (m *reader) pushReading() {
	m.book.wrapped = nil
	m.returns = append(m.returns, m.book)
}

// A replacement retires the painted offsets and any drag that began in them.
// Appending and rewrapping keep the active reading's byte addresses.
func (m *reader) replaceReading(book reading) {
	m.book, m.drag = book, false
	m.readingID++
}

func (m *reader) openMark(mark api.ReviewMark, fromDraft bool) {
	if m.book.mark == nil {
		m.pushReading()
	}
	m.replaceReading(retained(mark))
	m.mark = &mark
	m.focus = pagePanel.body()
	m.draftReturn = fromDraft
}

// Mark ids and revisions identify immutable captures. Keep their exact order
// once per publication so a painted control need not retain old capture bodies.
func orderedMarkIDs(marks []api.ReviewMark) string {
	var order []byte
	for _, mark := range marks {
		order = strconv.AppendQuote(order, mark.ID)
		order = strconv.AppendInt(order, int64(mark.Revision), 10)
	}
	return string(order)
}

func (m *reader) setMarks(marks []api.ReviewMark, states map[api.ReviewMarkRef]string) {
	m.marks, m.states, m.markOrder = marks, states, orderedMarkIDs(marks)
	m.pendingMarks, m.pendingOrder = marks, m.markOrder
	settled := func(mark api.ReviewMark) bool {
		state := states[markRef(mark)]
		return state != "" && state != "pending"
	}
	if slices.ContainsFunc(marks, settled) {
		m.pendingMarks = slices.DeleteFunc(slices.Clone(marks), settled)
		m.pendingOrder = orderedMarkIDs(m.pendingMarks)
	}
}

func (m *reader) remember(mark api.ReviewMark) {
	marks := m.marks
	i := slices.IndexFunc(marks, func(v api.ReviewMark) bool { return v.ID == mark.ID })
	if i < 0 {
		marks = append(marks, mark)
	} else {
		marks[i] = mark
	}
	m.setMarks(marks, m.states)
	m.mark = &mark
}

func (m *reader) diffChoices() tea.Cmd {
	source := m.source
	return m.task(func() (reviewReply, error) {
		result := m.client.Checkout(m.ctx, source.Ref)
		if !result.OK {
			return nil, result.Error
		}
		report := result.Value.(checkout.Report)
		var opts []reviewChoice
		if report.Repository != nil {
			for _, file := range report.Repository.Files {
				f := file.File
				opts = append(opts, reviewChoice{label: f.Code + " " + f.Path, selectIt: func() tea.Cmd {
					req := pageRequest(source.Ref, "diff", &f, "")
					req.Worktree = report.Folder
					return m.capture(source, req)
				}})
			}
		}
		return func(m *reader) tea.Cmd { m.choose("changed files · "+report.Folder, opts); return nil }, nil
	})
}
