package sessionui

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

func (m *reader) inspect() tea.Cmd {
	ref := m.dest.Ref
	m.inspectID++
	id := m.inspectID
	m.controls = api.ReviewControls{}
	if ref.PaneID == "" {
		return nil
	}
	return func() tea.Msg {
		controls, _, err := m.inspectRef(ref)
		return reviewReply(func(m *reader) tea.Cmd {
			if id != m.inspectID || ref != m.dest.Ref {
				return nil
			}
			if err != nil {
				m.notice = reviewError(err)
			} else {
				m.controls = controls
			}
			return nil
		})
	}
}
func (m *reader) inspectRef(ref fleetclient.Reference) (api.ReviewControls, api.Interaction, error) {
	var out api.Inspect
	in := map[string]any{"identityToken": ref.IdentityToken, "paneId": ref.PaneID, "review": true}
	err := m.client.Review(m.ctx, ref.Machine, "POST", "/v1/sessions/"+url.PathEscape(ref.TmuxID)+"/terminal/inspect", in, &out)
	if out.Review == nil {
		return api.ReviewControls{}, out.TerminalStatus.Interaction, err
	}
	return *out.Review, out.TerminalStatus.Interaction, err
}
func (m *reader) beginPassage(action string) tea.Cmd {
	if m.mark != nil {
		return m.useMark(action, *m.mark)
	}
	parts := m.book.parts()
	if len(parts) == 0 {
		m.notice = "select words with drag or shift + arrows"
		return nil
	}
	if m.book.page.Blocks[0].Source.Kind == "aside" && m.book.mark == nil {
		b := m.book.page.Blocks[0]
		p := parts[0]
		if p.EndByte-p.StartByte > api.ReviewTextLimit {
			m.notice = "selection exceeds the send limit"
			return nil
		}
		snap := api.ReviewSnapshot{Session: m.book.page.Session, TabLabel: m.book.page.TabLabel, Parts: []api.ReviewSnapshotPart{{PageID: p.PageID, BlockID: b.ID, Source: b.Source, StartByte: p.StartByte, EndByte: p.EndByte, WindowStart: p.StartByte, WindowText: b.VisibleText[p.StartByte:p.EndByte], ClippedBefore: p.StartByte > 0, ClippedAfter: p.EndByte < len(b.VisibleText)}}}
		return m.useMark(action, api.ReviewMark{ID: newUUID(), Snapshot: snap})
	}
	machine, page := m.book.page.Session.Machine, parts[0].PageID
	return m.task(func() (reviewReply, error) {
		var snap api.ReviewSnapshot
		err := m.client.Review(m.ctx, machine, "POST", "/v1/review-pages/"+url.PathEscape(page)+"/excerpt", api.ReviewExcerptRequest{Parts: parts}, &snap)
		return func(m *reader) tea.Cmd { return m.useMark(action, api.ReviewMark{ID: newUUID(), Snapshot: snap}) }, err
	})
}
func (m *reader) useMark(action string, mark api.ReviewMark) tea.Cmd {
	m.mark = &mark
	if action == "note" {
		m.focus, m.field, m.fieldCaret = notePanel.body(), mark.Note, len(mark.Note)
		return m.inspect()
	}
	if mark.Revision == 0 {
		return m.keepMark(action, mark, mark.Note)
	}
	return m.afterKeep(action, mark)
}
func (m *reader) keepMark(action string, mark api.ReviewMark, note string) tea.Cmd {
	home := m.home.Ref.SessionRef()
	req := api.ReviewMarkEdit{Session: &home, ExpectedRevision: mark.Revision}
	if mark.Revision != 0 || note != "" {
		req.Note = &note
	}
	if mark.Revision == 0 {
		req.Snapshot = &mark.Snapshot
		req = req.FitContext()
		if data, err := api.EncodeJSON(req); err != nil || len(data) > fleetclient.MaximumInputBytes {
			m.notice = "selection and note exceed the keep limit"
			return nil
		}
	}
	path := m.base() + "/marks/" + url.PathEscape(mark.ID)
	return m.task(func() (reviewReply, error) {
		var kept api.ReviewMark
		err := m.client.Review(m.ctx, home.Machine, "PUT", path, req, &kept)
		return func(m *reader) tea.Cmd {
			m.remember(kept)
			if m.book.mark != nil {
				m.book.mark = &kept
			}
			return m.afterKeep(action, kept)
		}, err
	})
}
func (m *reader) afterKeep(action string, mark api.ReviewMark) tea.Cmd {
	switch action {
	case "quote":
		if !m.insertMarks(mark) {
			return nil
		}
		m.focus = draftPanel.body()
		return m.inspect()
	case "ask":
		return m.openQuestion(mark)
	case "direct", "queue", "insert":
		return m.startSend(action, "note", []api.ReviewMark{mark})
	default:
		m.focus = pagePanel.body()
		m.notice = fmt.Sprintf("kept passage %d", mark.Number)
	}
	return nil
}
func (m *reader) pendingMarks(yield func(api.ReviewMark) bool) {
	for _, mark := range m.marks {
		if state := m.states[markRef(mark)]; state != "" && state != "pending" {
			continue
		}
		if !yield(mark) {
			return
		}
	}
}

// The button and the wire request address the same displayed offer.
type deliveryOffer struct {
	target         api.ReviewTarget
	root           string
	editorRevision int64
}

func (m *reader) deliveryOffer(mode string) deliveryOffer {
	if mode == "insert" {
		return deliveryOffer{target: m.controls.Target, editorRevision: m.controls.EditorRevision}
	}
	return deliveryOffer{target: m.controls.Target, root: m.controls.CurrentRoot}
}

func (m *reader) startSend(mode, kind string, marks []api.ReviewMark) tea.Cmd {
	c := m.controls
	if !slices.Contains(c.AvailableModes, mode) || c.Target.Session != m.dest.Ref.SessionRef() || c.Target.PaneID != m.dest.Ref.PaneID {
		m.notice = "destination does not offer " + mode
		return nil
	}
	home := m.home.Ref.SessionRef()
	offer := m.deliveryOffer(mode)
	req := api.ReviewDeliveryRequest{Session: &home, Target: offer.target, Mode: mode, ObservedRoot: offer.root, EditorRevision: offer.editorRevision}
	var text string
	var err error
	d := m.local
	if kind == "draft" {
		text, err = d.Draft.literal()
		req.Literal = &api.ReviewDraftLiteral{Revision: d.Draft.Revision, Payload: text}
	} else {
		text, err = review.RenderMarks(marks)
		for _, mark := range marks {
			req.Marks = append(req.Marks, markRef(mark))
		}
	}
	if err != nil {
		m.notice = reviewError(err)
		return nil
	}
	if text == "" {
		m.notice = "nothing selected to send"
		return nil
	}
	encoded, _ := api.EncodeJSON(req)
	if len(encoded) > api.RequestBodyLimit {
		m.notice = "selection or draft exceeds the send limit"
		return nil
	}
	for _, prior := range d.Pending {
		if kind == "draft" && prior.PayloadKind == "draft" && prior.Revision == d.Draft.Revision {
			m.notice = "this draft revision already has a submission"
			return nil
		}
		if len(req.Marks) == 0 {
			continue
		}
		var saved api.ReviewDeliveryRequest
		if err := json.Unmarshal(prior.Request, &saved); err != nil {
			m.notice = "could not read the saved submission"
			return nil
		}
		for _, mr := range req.Marks {
			if slices.Contains(saved.Marks, mr) {
				m.notice = "this note revision already has a submission"
				return nil
			}
		}
	}
	p := pendingSend{ID: newUUID(), PayloadKind: kind, Revision: d.Draft.Revision, Request: encoded, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(text)))}
	d.Pending = append(slices.Clone(d.Pending), p)
	if !m.save(d) {
		return nil
	}
	return m.deliver(p.ID, "first", nil)
}

// Reopen only observes an existing reservation and destination claim. Resume is
// explicit and uses the exact saved request or the home's frozen input.
func (d desktopDraft) pending(id string) (pendingSend, bool) {
	for _, p := range d.Pending {
		if p.ID == id {
			return p, true
		}
	}
	return pendingSend{}, false
}
func (d *desktopDraft) forget(id string) {
	d.Pending = slices.DeleteFunc(slices.Clone(d.Pending), func(p pendingSend) bool { return p.ID == id })
}
func (m *reader) deliver(id, action string, caller *reviewChooser) tea.Cmd {
	if m.recovering[id] {
		return nil
	}
	p, ok := m.local.pending(id)
	if !ok {
		if caller == nil {
			return nil
		}
		p = pendingSend{ID: id, PayloadKind: "shared"}
	}
	homeRef := m.home.Ref.SessionRef()
	base, home := m.base(), homeRef.Machine
	path := base + "/deliveries/" + id
	finish := func(r api.ReviewReceipt) reviewReply {
		return func(m *reader) tea.Cmd {
			discard := action == "discard" && r.State == "refused" && r.Reason == "discarded before dispatch"
			if discard {
				if !m.archiveSend(p) {
					return nil
				}
			} else if !m.settled(p, r) {
				return nil
			}
			// A receipt settles the private draft. Only a home collection read can
			// publish the corresponding states of all shared mark revisions.
			if !slices.ContainsFunc(m.deliveries, func(d api.ReviewDeliverySummary) bool {
				return d.ID == r.ActionID && d.Receipt != nil && *d.Receipt == r
			}) {
				m.receiptRevision++
				m.refreshPassages = true
			}
			m.finishRecovery(caller, action != "observe")
			return nil
		}
	}
	work := func() (reviewReply, error) {
		var v api.ReviewDelivery
		var err error
		// Preserve the exact saved request until this action needs a new home reservation.
		var saved struct {
			api.ReviewDeliveryRequest
			Draft *editorDraft `json:"draft"`
		}
		if p.PayloadKind != "shared" {
			if err := json.Unmarshal(p.Request, &saved); err != nil {
				return nil, err
			}
		}
		reserve := action == "first"
		if !reserve {
			err = m.client.Review(m.ctx, home, "GET", path, nil, &v)
			reserve = (action == "resume" || action == "discard") && missingReview(err) && saved.Target.PaneID != ""
		}
		if reserve {
			if draft := saved.Draft; draft != nil {
				text, err := draft.literal()
				if err != nil {
					return nil, err
				}
				saved.Literal = &api.ReviewDraftLiteral{Revision: draft.Revision, Payload: text}
			}
			if literal := saved.Literal; literal != nil && (literal.Revision != p.Revision || fmt.Sprintf("%x", sha256.Sum256([]byte(literal.Payload))) != p.Digest) {
				return nil, errors.New("reserved words differ from the saved submission")
			}
			err = m.client.Review(m.ctx, home, "PUT", path, saved.ReviewDeliveryRequest, &v)
			if definiteRefusal(err) {
				// A conflicting PUT can have won after our missing read.
				if observed := m.client.Review(m.ctx, home, "GET", path, nil, &v); !missingReview(observed) {
					return nil, err
				}
				return func(m *reader) tea.Cmd {
					d := m.local
					d.forget(id)
					if m.save(d) {
						m.notice = reviewError(err)
						m.finishRecovery(caller, true)
					}
					return nil
				}, nil
			}
		}
		if err != nil {
			return nil, err
		}
		if p.PayloadKind != "shared" && (v.ID != id || v.Input.Target != saved.Target || v.Input.Mode != saved.Mode ||
			v.Input.ObservedRoot != saved.ObservedRoot || v.Input.EditorRevision != saved.EditorRevision ||
			p.PayloadKind == "draft" && v.DraftRevision != p.Revision || !slices.Equal(v.Marks, saved.Marks)) {
			return nil, errors.New("reservation differs from the saved submission")
		}
		if p.Digest != "" && fmt.Sprintf("%x", sha256.Sum256([]byte(v.Input.Payload))) != p.Digest {
			return nil, errors.New("reserved words differ from the saved submission")
		}
		if v.Receipt != nil && v.Receipt.State != "claimed" && v.Receipt.State != "queued" {
			return finish(*v.Receipt), nil
		}
		target := v.Input.Target.Session.Machine
		var receipt api.ReviewReceipt
		inputPath := "/v1/review-input/" + id
		dispatch := action == "first"
		if action == "discard" && v.Receipt == nil {
			err = m.client.Review(m.ctx, target, "PUT", inputPath+"/discard", v.Input, &receipt)
		} else if !dispatch {
			err = m.client.Review(m.ctx, target, "GET", inputPath, nil, &receipt)
			dispatch = action == "resume" && v.Receipt == nil && missingReview(err)
		}
		if dispatch {
			err = m.client.Review(m.ctx, target, "PUT", inputPath, v.Input, &receipt)
		}
		if err != nil {
			return nil, err
		}
		if v.Receipt != nil && *v.Receipt == receipt {
			return finish(receipt), nil
		}
		var recorded api.ReviewReceipt
		err = m.client.Review(m.ctx, home, "PUT", base+"/receipts/"+id, receipt, &recorded)
		return finish(recorded), err
	}
	if caller == nil {
		return m.task(work)
	}
	// Recovery belongs to this action id, even if the user leaves its menu.
	if m.recovering == nil {
		m.recovering = make(map[string]bool)
	}
	m.recovering[id] = true
	return func() tea.Msg {
		apply, err := work()
		return reviewReply(func(m *reader) tea.Cmd {
			delete(m.recovering, id)
			if m.home.Ref.SessionRef() != homeRef {
				return nil
			}
			if err != nil {
				m.notice = reviewError(err)
				return nil
			}
			return apply(m)
		})
	}
}

func definiteRefusal(err error) bool {
	var f *fleetclient.Failure
	return errors.As(err, &f) && slices.Contains([]string{"ReviewStale", "ReviewNotFound", "InvalidRequest", "RequestTooLarge", "input_limit"}, f.Code)
}
func (m *reader) settled(p pendingSend, r api.ReviewReceipt) bool {
	d := m.local
	d.Pending = slices.Clone(d.Pending)
	for i := range d.Pending {
		if d.Pending[i].ID == p.ID {
			d.Pending[i].State = r.State
		}
	}
	who := r.Target.Session.Machine
	for _, s := range m.opening.Sessions {
		if s.Ref.SessionRef() == r.Target.Session {
			who = s.Name
			break
		}
	}
	switch r.State {
	case "unknown":
		d.Disposition = "delivery unknown · inspect " + who
	case "claimed":
		d.Disposition = "delivery in flight · " + who
	case "queued":
		d.Disposition = "queued for next turn · " + who
	case "accepted", "steered", "inserted", "refused":
		d.forget(p.ID)
		switch r.State {
		case "accepted":
			d.Disposition = "accepted by " + who + " · " + r.ActualRoot
		case "steered":
			d.Disposition = "steered turn " + r.ActualRoot + " · " + who
		case "inserted":
			d.Disposition = "inserted into " + who
		case "refused":
			d.Disposition = "refused · " + r.Reason
		}
		if p.PayloadKind == "draft" && r.State != "refused" && r.State != "inserted" {
			if d.Draft.Revision == p.Revision {
				d.Draft = editorDraft{Revision: d.Draft.Revision + 1}
			} else {
				d.Disposition += fmt.Sprintf(" · earlier draft revision %d", p.Revision)
			}
		}
	default:
		m.notice = "unrecognized destination receipt"
		return false
	}
	if !m.save(d) {
		return false
	}
	m.notice = d.Disposition
	return true
}
func (m *reader) archiveSend(p pendingSend) bool {
	d := m.local
	data, err := json.Marshal(p)
	if err == nil {
		err = privatefile.WriteFile(m.path+"."+p.ID+".discarded", data)
	}
	if err != nil {
		m.notice = "could not archive submission"
		return false
	}
	if p.PayloadKind == "draft" && d.Draft.Revision == p.Revision {
		d.Draft = editorDraft{Revision: d.Draft.Revision + 1}
	}
	d.forget(p.ID)
	d.Disposition = "submission archived"
	if !m.save(d) {
		return false
	}
	m.notice = d.Disposition
	return true
}

func (m *reader) priorDeliveries() tea.Cmd {
	m.chooseFromCaller("deliveries", nil)
	m.chooser.deliveryMenu = true
	m.deliveryChoices(true)
	return nil
}

func (m *reader) finishRecovery(caller *reviewChooser, explicit bool) {
	if m.focus.panel != choosePanel || m.chooser == nil || !m.chooser.deliveryMenu {
		return
	}
	if explicit && m.chooser == caller && !m.focus.onActions {
		m.returnFromChooser()
	} else {
		m.deliveryChoices(false)
	}
}

func (m *reader) deliveryChoices(selectFirst bool) {
	caller := m.chooser
	state := map[string]string{}
	var ids []string
	for _, p := range m.local.Pending {
		ids = append(ids, p.ID)
		state[p.ID] = p.State
		if p.State == "" {
			state[p.ID] = "reserved"
		}
	}
	for _, d := range m.deliveries {
		if _, ok := state[d.ID]; !ok {
			ids = append(ids, d.ID)
			state[d.ID] = "reserved"
		}
		if d.Receipt != nil {
			state[d.ID] = d.Receipt.State
		}
	}

	id := caller.deliveryID
	previous := m.listItem(m.index).choice
	m.choices = nil
	if id == "" {
		for _, id := range ids {
			m.choices = append(m.choices, reviewChoice{id, id + " · " + state[id], func() tea.Cmd {
				child := *caller
				child.deliveryID = id
				m.choose("delivery "+id, nil)
				m.chooser = &child
				m.deliveryChoices(true)
				return nil
			}})
		}
	} else if _, exists := state[id]; exists {
		m.choices = []reviewChoice{{"observe", "inspect destination", func() tea.Cmd { return m.deliver(id, "observe", caller) }}}
		switch state[id] {
		case "reserved":
			m.choices = append(m.choices,
				reviewChoice{"resume", "resume identical submission", func() tea.Cmd { return m.deliver(id, "resume", caller) }},
				reviewChoice{"discard", "discard before dispatch", func() tea.Cmd { return m.deliver(id, "discard", caller) }},
			)
		case "unknown":
			p, pending := m.local.pending(id)
			_, err := os.Stat(m.path + "." + id + ".discarded")
			if pending || errors.Is(err, os.ErrNotExist) {
				if !pending {
					p = pendingSend{ID: id, PayloadKind: "shared", State: "unknown"}
				}
				m.choices = append(m.choices, reviewChoice{"archive", "discard and archive this revision", func() tea.Cmd {
					if m.archiveSend(p) {
						m.finishRecovery(caller, true)
					}
					return nil
				}})
			}
		}
	}
	if previous == nil && !selectFirst {
		m.index = -1
	} else if previous != nil {
		m.index = slices.IndexFunc(m.choices, func(c reviewChoice) bool { return c.key == previous.key })
		if m.index < 0 {
			m.notice = "listing changed. choose again."
			if m.focus.onActions {
				if m.control == 0 {
					m.focus.onActions = false
				} else {
					m.control-- // The selected row's open control disappeared.
				}
			}
		}
	}
}
