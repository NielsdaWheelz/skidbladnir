package sessionui

import (
	"errors"
	"reflect"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// Keep the sealed hub request and its key until its disposition is known.
type parentMove struct {
	request               api.ReparentRequest
	key                   api.OperationKey
	phase, verb           string
	origin                api.ParentEndpoint
	opener, subject, dest string
}

type parentReadMsg struct {
	q       *question
	move    *parentMove
	request api.ReparentRequest
	active  *api.ReparentReceipt
	changed bool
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

func (m *model) readParent(q *question, move *parentMove) tea.Cmd {
	client, ctx := m.client, m.ctx
	child, key, sealed := move.origin, move.key, move.request
	return func() tea.Msg {
		msg := parentReadMsg{q: q, move: move}
		request := &msg.request
		request.Hub, request.Fleet, msg.err = client.ReparentAuthority(ctx)
		if msg.err != nil {
			return msg
		}
		if key.Valid() {
			if request.Hub != sealed.Hub || request.Fleet != sealed.Fleet {
				msg.changed = true
				return msg
			}
			receipt, err := client.ObserveReparent(ctx, sealed.Hub, key)
			if err == nil {
				if !reflect.DeepEqual(sealed, receipt.Request) {
					msg.changed = true
				} else {
					msg.active = &receipt
				}
			} else if failure, ok := errors.AsType[*fleetclient.Failure](err); !ok || failure.Code != "OperationUnobserved" {
				msg.err = err
			}
			return msg
		}
		active, err := client.ActiveReparent(ctx, request.Hub)
		if err == nil {
			if active.Historical || active.Phase != "done" && active.Phase != "aborted" {
				msg.active = &active
				return msg
			}
		} else if failure, ok := errors.AsType[*fleetclient.Failure](err); !ok || failure.Code != "OperationUnobserved" {
			msg.err = err
			return msg
		}
		request.Expected, msg.err = client.ReadLifecycleParent(ctx, child.Target)
		msg.changed = msg.err == nil && (request.Expected.Child != child || request.Expected.Ended)
		return msg
	}
}

func (m *model) onParentRead(msg parentReadMsg) tea.Cmd {
	if m.bar != msg.q {
		return nil
	}
	move, r := msg.move, msg.active
	if msg.err == nil && !msg.changed && r == nil && !move.key.Valid() {
		move.request = msg.request
		if s := &msg.q.slots[0]; !s.set {
			s.selected = m.boundParentOption(msg.request.Expected.Parent)
		}
		return nil
	}
	m.bar = nil
	switch {
	case msg.err != nil:
		m.fail("can't check " + move.opener + "'s parent · " + reviewError(msg.err))
	case msg.changed:
		delete(m.parkedParents, endpointRef(move.origin))
		m.fail(move.opener + " changed · press p again")
	case r != nil && r.Historical:
		delete(m.parkedParents, endpointRef(move.origin))
		m.fail("parent changes are paused · the hub needs restore reconciliation")
	case r != nil && (r.Phase == "done" || r.Phase == "aborted"):
		return m.finishParent(move, m.status.begin(), *r, false)
	default:
		if r != nil {
			move.key, move.request, move.phase = r.Operation, r.Request, r.Phase
		} else {
			move.phase = "" // hub hasn't observed the retained key
		}
		m.askParentRecovery(move)
	}
	return nil
}

func (m *model) sendParent(move *parentMove, verb string) tea.Cmd {
	m.busy = true
	move.verb = verb
	move.subject = m.boundParentOption(&move.request.Expected.Child).label
	move.dest = m.parentDestination(move.request.Next)
	var text string
	switch verb {
	case "stop":
		text = "stopping " + move.subject + "'s move…"
	case "finish":
		text = "finishing " + move.subject + "'s move…"
	case "move":
		text = "moving " + move.subject + " " + move.dest + "…"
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
	move, phase := msg.move, msg.receipt.Phase
	if msg.rejected || msg.err == nil && (msg.receipt.Historical || phase == "done" || phase == "aborted") {
		return m.finishParent(move, msg.operation, msg.receipt, msg.rejected || msg.receipt.Historical)
	}
	if m.parkedParents == nil {
		m.parkedParents = make(map[api.SessionRef]*parentMove)
	}
	m.parkedParents[endpointRef(move.origin)] = move
	var result statusResult
	if msg.err == nil {
		move.phase = phase
		result = statusFailure{"moving " + move.subject + " is " + phase + " · press p to finish"}
	} else if move.verb == "stop" {
		result = statusUnconfirmed{"stop unconfirmed · press p to check " + move.subject}
	} else {
		result = statusUnconfirmed{"moving " + move.subject + " unconfirmed · press p to finish"}
	}
	m.status.finish(msg.operation, result)
	return nil
}

func (m *model) finishParent(move *parentMove, operation statusOperation, receipt api.ReparentReceipt, refused bool) tea.Cmd {
	subject := move.subject
	var result statusResult
	switch {
	case refused:
		act := "moving "
		if move.verb == "stop" {
			act = "stopping "
		}
		result = statusFailure{"the hub refused " + act + subject + " · press p to check again"}
	case receipt.Phase == "aborted":
		if move.verb == "stop" || move.phase == "aborting" {
			result = statusReceipt{"stopped moving " + subject}
		} else {
			result = statusFailure{subject + " didn't move · " + receipt.Reason}
		}
	case move.verb == "stop":
		dest := move.dest
		if receipt.Request.Next == nil {
			dest = "top level"
		}
		result = statusFailure{"too late to stop · " + subject + " is " + dest}
	case move.request.Expected.Child != move.origin:
		result = statusReceipt{subject + "'s move settled · press p for " + move.opener}
	}
	for id, other := range m.parkedParents {
		if other.key == move.key {
			delete(m.parkedParents, id)
		}
	}
	m.status.finish(operation, result)
	return m.refresh(false)
}
