package sessionui

import (
	"errors"
	"fmt"
	"reflect"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// Keep the sealed hub request and its key until its disposition is known.
type parentMove struct {
	request  api.ReparentRequest
	key      api.OperationKey
	phase    string
	stopping bool
	origin   api.ParentEndpoint
	opener   string
	// A delayed reply still names the move as it was presented.
	subject string
}

type parentReadMsg struct {
	q       *question
	move    *parentMove
	request api.ReparentRequest
	active  *api.ReparentReceipt
	err     error
}

type parentWriteMsg struct {
	move      *parentMove
	operation statusOperation
	receipt   api.ReparentReceipt
	rejected  bool
	err       error
}

func (m *model) exactParentRow(row *fleetclient.Row) (api.ParentEndpoint, error) {
	if row == nil || row.Session.Slot == nil || !row.Session.Slot.Valid() {
		return api.ParentEndpoint{}, errors.New("exact session unavailable")
	}
	d := branchDialog{request: fleetclient.Request{Ref: row.Session.Ref.Reference}}
	target, incarnation, err := m.exactTarget(&d, row)
	if err != nil {
		return api.ParentEndpoint{}, err
	}
	return api.ParentEndpoint{Target: target, Incarnation: incarnation, SessionID: row.Session.Slot.SessionID}, nil
}

func endpointRef(p api.ParentEndpoint) api.SessionRef {
	t := p.Target
	if raw, ok := t.BindingTarget(); ok {
		return raw.SessionRef(t.Address.Host)
	}
	return api.SessionRef{Machine: t.Address.Host, ConversationID: t.Binding.(api.ManagedBinding).Conversation}
}

func (m *model) readParent(q *question, move *parentMove, unresolved bool) tea.Cmd {
	client, ctx := m.client, m.ctx
	child := move.origin
	return func() tea.Msg {
		msg := parentReadMsg{q: q, move: move}
		failed := func(err error) parentReadMsg {
			msg.err = fmt.Errorf("can't check %s's parent · %s", move.opener, reviewError(err))
			return msg
		}
		var err error
		msg.request.Hub, msg.request.Fleet, err = client.ReparentAuthority(ctx)
		if err != nil {
			return failed(err)
		}
		active, err := client.ActiveReparent(ctx, msg.request.Hub)
		if err == nil {
			if active.Historical || active.Phase != "done" && active.Phase != "aborted" {
				msg.active = &active
				return msg
			}
		} else if failure, ok := errors.AsType[*fleetclient.Failure](err); !ok || failure.Code != "OperationUnobserved" {
			return failed(err)
		}
		if unresolved {
			msg.err = errors.New(move.opener + "'s parent is unresolved · parent changes are off")
			return msg
		}
		msg.request.Expected, err = client.ReadLifecycleParent(ctx, child.Target)
		if err != nil {
			return failed(err)
		}
		if msg.request.Expected.Child != child || msg.request.Expected.Ended {
			msg.err = errors.New(move.opener + " changed · press p again")
		}
		return msg
	}
}

func (m *model) onParentRead(msg parentReadMsg) {
	if m.bar != msg.q {
		return
	}
	move, r := msg.move, msg.active
	if msg.err == nil && r == nil {
		move.request = msg.request
		if s := msg.q.slot; s.query == "" {
			s.selected = m.boundParentOption(msg.request.Expected.Parent)
		}
		return
	}
	m.bar = nil
	switch {
	case msg.err != nil:
		m.fail(msg.err.Error())
	case r.Historical:
		m.fail("parent changes are paused · the hub needs restore reconciliation")
	default:
		move.key, move.request, move.phase = r.Operation, r.Request, r.Phase
		m.askParentRecovery(move)
	}
}

func (m *model) sendParent(move *parentMove, verb string) tea.Cmd {
	m.busy = true
	move.stopping = verb == "stop"
	subject := m.boundParentOption(&move.request.Expected.Child).label
	move.subject = subject
	var text string
	switch verb {
	case "stop":
		text = "stopping " + subject + "'s move…"
	case "finish":
		text = "finishing " + subject + "'s move…"
	case "move":
		text = "moving " + subject + " " + m.parentDestination(move.request.Next) + "…"
	}
	operation := m.status.beginWork(text)
	client, ctx := m.client, m.ctx
	request, key := move.request, move.key
	return func() tea.Msg {
		msg := parentWriteMsg{move: move, operation: operation}
		if verb == "stop" {
			msg.receipt, msg.err = client.AbortReparent(ctx, key, request)
		} else {
			msg.receipt, msg.err = client.LifecycleReparent(ctx, request.Hub, key, request)
		}
		if msg.err != nil {
			failure, _ := errors.AsType[*fleetclient.Failure](msg.err)
			msg.receipt, msg.err = client.ObserveReparent(ctx, request.Hub, key)
			if msg.err == nil && !reflect.DeepEqual(request, msg.receipt.Request) {
				msg.err = errors.New("parent edit receipt changed")
			}
			missing, _ := errors.AsType[*fleetclient.Failure](msg.err)
			msg.rejected = failure != nil && (failure.Code == "LifecyclePending" || failure.Code == "LifecycleConflict" || failure.Code == "InvalidRequest") && missing != nil && missing.Code == "OperationUnobserved"
		}
		return msg
	}
}

func (m *model) onParentWrite(msg parentWriteMsg) tea.Cmd {
	m.busy = false
	move, r := msg.move, msg.receipt
	subject := move.subject
	var result statusResult
	switch {
	case msg.rejected || msg.err == nil && r.Historical:
		act := "moving "
		if move.stopping {
			act = "stopping "
		}
		result = statusFailure{"the hub refused " + act + subject + " · press p to check again"}
	case msg.err != nil:
		if move.stopping {
			result = statusUnconfirmed{"stop unconfirmed · press p to check " + subject}
		} else {
			result = statusUnconfirmed{"moving " + subject + " unconfirmed · press p to finish"}
		}
	case r.Phase == "aborted":
		if move.stopping || move.phase == "aborting" {
			result = statusReceipt{"stopped moving " + subject}
		} else {
			result = statusFailure{subject + " didn't move · " + r.Reason}
		}
	case r.Phase != "done":
		result = statusFailure{"moving " + subject + " is " + r.Phase + " · press p to finish"}
	case move.stopping:
		dest := "top level"
		if r.Request.Next != nil {
			dest = m.parentDestination(r.Request.Next)
		}
		result = statusFailure{"too late to stop · " + subject + " is " + dest}
	case move.request.Expected.Child != move.origin:
		result = statusReceipt{subject + "'s move settled · press p for " + move.opener}
	}
	m.status.finish(msg.operation, result)
	if msg.rejected || msg.err == nil && (r.Historical || r.Phase == "done" || r.Phase == "aborted") {
		return m.refresh(false)
	}
	return nil
}
