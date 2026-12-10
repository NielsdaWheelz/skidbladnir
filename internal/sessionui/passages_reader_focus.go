package sessionui

import "slices"

type pendingKind uint8

const (
	pendingRequest pendingKind = iota + 1
	pendingMessageQuestion
	pendingWorkflow
	pendingUnknownDelivery
	pendingDraftWaiting
	pendingSwitch
	pendingSideChat
	pendingControl
	pendingKeptInput
	pendingRecalledDraft
	pendingCompaction
	pendingFresh
	pendingUnshown
	pendingQueued
	pendingTask
	pendingMoreTasks
	pendingMoreQueue
)

type pendingID struct {
	kind  pendingKind
	id    string
	scope string // Writer epoch for work, editor revision for lost delivery.
}

type readerFocus struct {
	focus  passageFocus
	item   pendingID
	choice int
}

type paintedRow struct {
	id      pendingID
	choices int
	card    bool // The focused card was drawn in this frame.
	actions []pendingAction
}

// painted starts at the draft and contains only identities still present.
func nextFocus(f readerFocus, key string, painted []paintedRow) readerFocus {
	if key == "esc" && (f.focus == passagePending || f.focus == passageConversation) {
		return readerFocus{focus: passageEditor}
	}
	at := -1
	edge := passageEditor
	switch f.focus {
	case passageEditor:
		if key != "shift+tab" {
			return f
		}
		at, edge = 0, passageConversation
	case passagePending:
		at = slices.IndexFunc(painted, func(r paintedRow) bool { return r.id == f.item })
		switch key {
		case "up":
			if at >= 0 && f.choice > 0 && painted[at].choices > 0 {
				f.choice = min(f.choice, painted[at].choices) - 1
				return f
			}
			at, edge = at+1, passageConversation
		case "down":
			if at >= 0 && f.choice+1 < painted[at].choices {
				f.choice++
				return f
			}
			at--
		default:
			return f
		}
	case passageConversation:
		if key != "down" {
			return f
		}
		at = len(painted) - 1
	default:
		return f
	}
	if at >= 0 && at < len(painted) {
		return readerFocus{focus: passagePending, item: painted[at].id}
	}
	return readerFocus{focus: edge}
}
