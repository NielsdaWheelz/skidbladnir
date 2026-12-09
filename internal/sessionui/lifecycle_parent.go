package sessionui

import (
	"errors"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type exactParentEditor struct {
	child        api.ParentEndpoint
	hub          api.HostCapabilities
	fleet        string
	expected     api.ParentBinding
	choice       *api.ParentEndpoint
	key          api.OperationKey
	request      *api.ReparentRequest
	phase        string
	cancelReview bool
	foreign      bool
	busy         bool
}
type parentReadMsg struct {
	fleet   string
	editor  *parentEditor
	binding api.ParentBinding
	hub     api.HostCapabilities
	active  *api.ReparentReceipt
	err     error
}
type parentWriteMsg struct {
	rejected bool
	cancel   bool
	editor   *parentEditor
	receipt  api.ReparentReceipt
	err      error
}

func (m *model) exactParentRow(row *fleetclient.Row) (api.ParentEndpoint, error) {
	if row == nil {
		return api.ParentEndpoint{}, errors.New("session is unavailable")
	}
	d := branchDialog{request: fleetclient.Request{Ref: row.Session.Ref.Reference}}
	if err := m.bindCloseSelection(&d); err != nil {
		return api.ParentEndpoint{}, err
	}
	if d.lifecycle == nil || row.Session.Slot == nil || !row.Session.Slot.Valid() || !slices.Contains(row.Session.LiveTargets, d.lifecycle.target) {
		return api.ParentEndpoint{}, errors.New("exact session unavailable")
	}
	return api.ParentEndpoint{Target: d.lifecycle.target, Incarnation: d.lifecycle.key.Incarnation, SessionID: row.Session.Slot.SessionID}, nil
}

func (m *model) readParentEditor(e *parentEditor) tea.Cmd {
	client, ctx := m.client, m.ctx
	work := e.exact
	work.busy = true
	child := work.child
	return func() tea.Msg {
		msg := parentReadMsg{editor: e}
		msg.hub, msg.fleet, msg.err = client.ReparentAuthority(ctx)
		if msg.err != nil {
			return msg
		}
		active, err := client.ActiveReparent(ctx, msg.hub)
		if err == nil {
			msg.active = &active
			return msg
		}
		var failure *fleetclient.Failure
		if !errors.As(err, &failure) || failure.Code != "OperationUnobserved" {
			msg.err = err
			return msg
		}
		msg.binding, msg.err = client.ReadLifecycleParent(ctx, child.Target)
		if msg.err == nil && (msg.binding.Child != child || msg.binding.Ended) {
			msg.err = errors.New("session changed · reopen")
		}
		return msg
	}
}
func endpointRef(p *api.ParentEndpoint) *api.SessionRef {
	if p == nil {
		return nil
	}
	t := p.Target
	var ref api.SessionRef
	if raw, ok := t.BindingTarget(); ok {
		ref = raw.SessionRef(t.Address.Host)
	} else if b, ok := t.Binding.(api.ManagedBinding); ok {
		ref = api.SessionRef{Machine: t.Address.Host, ConversationID: b.Conversation}
	}
	return &ref
}
func (m *model) onParentRead(msg parentReadMsg) tea.Cmd {
	e := msg.editor
	work := e.exact
	work.busy = false
	if e != m.parentEditor {
		return nil
	}
	if msg.err != nil {
		m.fail(msg.err.Error())
		return nil
	}
	work.hub, work.fleet = msg.hub, msg.fleet
	if a := msg.active; a != nil {
		if a.Historical {
			m.receipt("historical parent grant · restore reconciliation required")
			return nil
		}
		work.key, work.request, work.phase = a.Operation, &a.Request, a.Phase
		work.cancelReview = false
		work.foreign = a.Request.Expected.Child != work.child
		m.receipt("an existing hub parent change needs reconciliation")
		return nil
	}
	work.expected = msg.binding
	work.choice = msg.binding.Parent
	e.parent = endpointRef(work.choice)
	e.expected = api.Relationship{Parent: e.parent, Revision: msg.binding.Revision}
	m.parentCandidate()
	return nil
}

func (m *model) pinParentChoice(e *parentEditor) bool {
	if e.parent == nil {
		e.exact.choice = nil
		return true
	}
	row := m.parentRow(*e.parent)
	p, err := m.exactParentRow(row)
	if err != nil {
		m.fail(err.Error())
		return false
	}
	e.exact.choice = &p
	return true
}

func (m *model) sendParentEditor(e *parentEditor, abort bool) tea.Cmd {
	w := e.exact
	if w.request == nil {
		if !w.expected.Child.Valid() || !e.review && !m.pinParentChoice(e) {
			return nil
		}
		w.key = api.OperationKey{Incarnation: w.hub.StoreIncarnation, ID: api.NewUUID()}
		w.request = &api.ReparentRequest{Hub: w.hub, Fleet: w.fleet, Expected: w.expected, Next: w.choice}
	}
	k, request, hub := w.key, *w.request, w.hub
	client, ctx := m.client, m.ctx
	w.busy = true
	return func() tea.Msg {
		var r api.ReparentReceipt
		var err error
		if abort {
			r, err = client.AbortReparent(ctx, k, request)
		} else {
			r, err = client.LifecycleReparent(ctx, hub, k, request)
		}
		if err != nil {
			original := err
			var refused, missing *fleetclient.Failure
			definite := errors.As(original, &refused) && (refused.Code == "LifecyclePending" || refused.Code == "LifecycleConflict" || refused.Code == "InvalidRequest")
			r, err = client.ObserveReparent(ctx, hub, k)
			if definite && errors.As(err, &missing) && missing.Code == "OperationUnobserved" {
				return parentWriteMsg{editor: e, err: original, rejected: true}
			}
			if err != nil {
				err = errors.Join(original, err)
			}
		}
		return parentWriteMsg{editor: e, receipt: r, err: err, cancel: abort}
	}
}

func (m *model) onParentWrite(msg parentWriteMsg) tea.Cmd {
	w := msg.editor.exact
	w.busy = false
	if msg.rejected || msg.receipt.Historical {
		w.request = nil
		delete(m.parkedParents, msg.editor.ref.SessionRef())
		if m.parentEditor == msg.editor {
			m.fold = fold{}
			m.parentEditor = nil
			m.receipt("parent change unavailable · reopen to check the current hub")
		}
		return nil
	}
	if msg.err != nil {
		if m.parentEditor == msg.editor {
			m.receipt("parent change unconfirmed · retry the original operation")
		}
		return nil
	}
	w.phase = msg.receipt.Phase
	if w.phase != "done" && w.phase != "aborted" {
		if m.parentEditor == msg.editor {
			m.receipt("parent change " + w.phase + " · retry")
		}
		return nil
	}
	w.request = nil
	delete(m.parkedParents, msg.editor.ref.SessionRef())
	if m.parentEditor == msg.editor {
		m.fold = fold{}
		m.parentEditor = nil
		if w.foreign {
			m.receipt("previous parent change settled · reopen to edit this session")
		} else if w.phase == "done" && msg.cancel {
			m.receipt("parent changed · cancellation arrived after commit")
		} else if w.phase == "done" {
			m.receipt("parent changed")
		} else {
			m.receipt("parent change aborted · " + msg.receipt.Reason)
		}
	}
	return m.refresh(false)
}

func (m *model) parentReconcileKeys(e *parentEditor) []key {
	w := e.exact
	keys := []key{{keys: []string{"esc"}, show: "esc", label: "close", keep: true, act: func(m *model) tea.Cmd { m.parkParentEditor(); m.fold = fold{}; return nil }}}
	if w.busy {
		return keys
	}
	if w.request == nil {
		return append(keys, key{keys: []string{"enter"}, show: "enter", label: "retry", act: func(m *model) tea.Cmd { return m.readParentEditor(e) }})
	}
	if w.cancelReview {
		return append(keys, key{keys: []string{"enter"}, show: "enter", label: "confirm cancellation", act: func(m *model) tea.Cmd { w.cancelReview = false; return m.sendParentEditor(e, true) }})
	}
	keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "reconcile", act: func(m *model) tea.Cmd { return m.sendParentEditor(e, false) }})
	if w.phase == "preparing" || w.phase == "checking" {
		keys = append(keys, key{keys: []string{"ctrl+x"}, show: "ctrl-x", label: "cancel change…", act: func(*model) tea.Cmd { w.cancelReview = true; return nil }})
	}
	return keys
}
