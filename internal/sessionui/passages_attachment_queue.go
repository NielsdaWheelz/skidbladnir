package sessionui

import (
	"net/http"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type passageQueuedAttachments struct {
	FreshContext     bool                        `json:"freshContext,omitempty"`
	ThreadReferences []api.ReviewThreadReference `json:"threadReferences,omitempty"`
	Note             *[]api.ReviewSegment        `json:"note,omitempty"`
	Action           string                      `json:"action"`
	Digest           string                      `json:"digest"`
	Target           api.ReviewTarget            `json:"target"`
	Epoch            string                      `json:"epoch"`
	Scope            string                      `json:"scope"`
	Files            []passageAttachment         `json:"files"`
	Refused          bool                        `json:"refused,omitempty"`
	Recalled         bool                        `json:"recalled,omitempty"`
}

func (entry passageQueuedAttachments) recoverable() bool {
	return (entry.Refused || entry.Recalled) && (entry.Scope != "note" || entry.Note != nil)
}

type passageQueueReceipts struct {
	view       *passageView
	deliveries []api.ReviewDelivery
	target     api.ReviewTarget
	epoch      string
}

func (p *passageView) observeQueuedAttachments() tea.Cmd {
	if p.queueReadInFlight {
		return nil
	}
	var actions []string
	for _, queued := range p.local.QueuedAttachments {
		if !queued.recoverable() {
			actions = append(actions, queued.Action)
		}
	}
	epoch := p.latest.Epoch
	var target api.ReviewTarget
	if p.latest.Target != nil && p.workCurrent {
		target = *p.latest.Target
		for _, id := range p.latest.RecalledNotes {
			if api.ValidUUID(id) && !slices.Contains(p.local.HandledRecalledNotes, id) &&
				!slices.ContainsFunc(p.local.QueuedAttachments, func(entry passageQueuedAttachments) bool { return entry.Action == id }) {
				actions = append(actions, id)
			}
		}
	}
	if len(actions) == 0 {
		return nil
	}
	p.queueReadInFlight = true
	return func() tea.Msg {
		out := passageQueueReceipts{view: p, target: target, epoch: epoch}
		for _, action := range actions {
			path := "/v1/reviews/" + p.ref.Handle() + "/deliveries/" + action
			var delivery api.ReviewDelivery
			if err := p.client.Review(p.ctx, p.ref.Machine, http.MethodGet, path, nil, &delivery); err == nil {
				out.deliveries = append(out.deliveries, delivery)
			}
		}
		return out
	}
}

func (p *passageView) settleQueuedAttachments(msg passageQueueReceipts) {
	p.queueReadInFlight = false
	before := p.local.QueuedAttachments
	next := slices.Clone(before)
	var released []passageAttachment
	recovery, changed := "", false
	for _, delivery := range msg.deliveries {
		index := slices.IndexFunc(next, func(entry passageQueuedAttachments) bool { return entry.Action == delivery.ID })
		if index < 0 {
			if p.latest.Target != nil && *p.latest.Target == msg.target && p.latest.Epoch == msg.epoch &&
				slices.Contains(p.latest.RecalledNotes, delivery.ID) && !slices.Contains(p.local.HandledRecalledNotes, delivery.ID) {
				if entry := foreignRecalledNote(delivery, msg.target, msg.epoch); entry != nil {
					next = append(next, *entry)
					recovery, changed = "message recalled · open quick message", true
				}
			}
			continue
		}
		if delivery.Receipt == nil {
			continue
		}
		entry := next[index]
		receipt, input := delivery.Receipt, delivery.Input
		if entry.recoverable() || delivery.Digest != entry.Digest || receipt.Digest != entry.Digest ||
			receipt.ActionID != entry.Action || receipt.Target != entry.Target || receipt.Epoch != entry.Epoch ||
			input.Target != entry.Target || input.Epoch != entry.Epoch || input.Scope != entry.Scope ||
			input.FreshContext != entry.FreshContext || input.Mode != "queue" && !(entry.FreshContext && input.Mode == "direct") ||
			!slices.Equal(entry.ThreadReferences, input.ThreadReferences) ||
			!slices.EqualFunc(entry.Files, input.Attachments, func(file passageAttachment, part api.ReviewAttachment) bool {
				return file.Descriptor == part
			}) {
			continue
		}
		// The immutable input above identifies the original local cache. An edited
		// terminal delivery recovers the worker-owned bytes at their final positions.
		if edited := delivery.EditedQueue; edited != nil {
			if receipt.State == "interrupted" && receipt.Reason == "queue_recalled" && entry.Scope == "main" {
				released = append(released, entry.Files...)
				next = slices.Delete(next, index, index+1)
				changed = true
				continue // Shared editor.restoredFiles supplies the main input.
			}
			if (receipt.State == "interrupted" && receipt.Reason == "queue_recalled" || receipt.State == "refused" || receipt.State == "conflict") &&
				(entry.Scope != "note" || delivery.RecalledNote != nil || delivery.RefusedNote != nil) {
				released = append(released, entry.Files...)
				entry.Files = queueRecoveryFiles(delivery.ID, edited.Attachments)
				entry.ThreadReferences = edited.ThreadReferences
				next[index] = entry
			}
		}
		switch receipt.State {
		case "refused", "conflict":
			if entry.Scope == "note" && (receipt.State == "refused" || delivery.RefusedNote != nil) {
				if delivery.RefusedNote == nil {
					continue
				}
				next[index].Note, next[index].Refused, changed = delivery.RefusedNote, true, true
				recovery = "message refused · open quick message, then attach file"
				if p.note && p.focus == passageEditor {
					recovery = "message refused · attach file to recover it"
				}
			} else if receipt.State == "refused" && (len(entry.Files) != 0 || len(entry.ThreadReferences) != 0) {
				next[index].Refused, recovery, changed = true, "queue refused · option+f restore input", true
			} else {
				released = append(released, entry.Files...)
				next = slices.Delete(next, index, index+1)
				changed = true
			}
		case "interrupted":
			if receipt.Reason == "queue_recalled" {
				if entry.Scope == "note" {
					if delivery.RecalledNote == nil {
						continue
					}
					next[index].Note, recovery = delivery.RecalledNote, "message recalled · open quick message"
				} else if len(entry.Files) == 0 && len(entry.ThreadReferences) == 0 {
					next = slices.Delete(next, index, index+1)
					changed = true
					break
				} else {
					recovery = "queue recalled · option+f restore input"
				}
				next[index].Recalled, changed = true, true
				break
			}
			fallthrough
		case "accepted", "steered", "failed", "invalid":
			released = append(released, entry.Files...)
			next = slices.Delete(next, index, index+1)
			changed = true
		}
	}
	if !changed {
		return
	}
	p.local.QueuedAttachments = next
	if !p.persist() {
		p.local.QueuedAttachments = before
		return
	}
	for _, file := range released {
		p.releaseAttachment(file)
	}
	if recovery != "" {
		p.notice = recovery
	}
}

func foreignRecalledNote(delivery api.ReviewDelivery, target api.ReviewTarget, epoch string) *passageQueuedAttachments {
	r, in := delivery.Receipt, delivery.Input
	if r == nil || delivery.RecalledNote == nil || !api.ValidUUID(delivery.ID) || !api.ValidSHA256(delivery.Digest) ||
		r.ActionID != delivery.ID || r.Digest != delivery.Digest || r.Target != target || r.Epoch != epoch ||
		r.State != "interrupted" || r.Reason != "queue_recalled" || r.AcceptedItem != "" || r.ActualRoot != "" ||
		in.Scope != "note" || in.Mode != "queue" || in.SessionProtocol != api.ManagedSessionProtocol ||
		in.Target != target || in.Epoch != epoch || in.Home != target.Session.Handle() ||
		!api.ValidReviewThreadReferences(in.Payload, in.ThreadReferences) {
		return nil
	}
	parts, refs := in.Attachments, in.ThreadReferences
	if edited := delivery.EditedQueue; edited != nil {
		parts, refs = edited.Attachments, edited.ThreadReferences
		if !api.ValidReviewThreadReferences(edited.Text, refs) {
			return nil
		}
	}
	entry := passageQueuedAttachments{Action: delivery.ID, Digest: delivery.Digest, Target: target, Epoch: epoch,
		Scope: "note", Recalled: true, Note: delivery.RecalledNote, ThreadReferences: refs}
	for _, part := range parts {
		if !part.Valid(target.Foreground.Provider) {
			return nil
		}
	}
	entry.Files = queueRecoveryFiles(delivery.ID, parts)
	return &entry
}

func queueRecoveryFiles(action string, parts []api.ReviewAttachment) []passageAttachment {
	files := make([]passageAttachment, 0, len(parts))
	for i, part := range parts {
		files = append(files, passageAttachment{Descriptor: part, Source: api.ReviewAttachmentSource{Action: action, Index: i}})
	}
	return files
}

func (p *passageView) attachmentRecoveries(note bool) []passageQueuedAttachments {
	current := p.latest.Target
	if current == nil {
		return nil
	}
	var entries []passageQueuedAttachments
	for _, entry := range p.local.QueuedAttachments {
		target := entry.Target
		if entry.recoverable() && (entry.Scope == "note") == note &&
			target.Session == current.Session && target.PaneID == current.PaneID &&
			target.Profile == current.Profile && target.Account == current.Account &&
			target.Thread == current.Thread && target.Foreground.Provider == current.Foreground.Provider {
			if source := p.recalledMainInput(note); source != nil && source.ActionID == entry.Action {
				if len(entry.Files) == 0 {
					continue
				}
				entry.ThreadReferences = nil
			}
			entries = append(entries, entry)
		}
	}
	return entries
}

func (p *passageView) removeQueuedAttachments(entry passageQueuedAttachments, restore bool) {
	note := entry.Scope == "note"
	files := p.composerAttachments(note)
	if restore && entry.Note != nil && len(p.local.Note) != 0 {
		p.notice = "clear the current note first"
		return
	}
	if restore && len(*files) != 0 {
		p.notice = "remove current attachments first"
		return
	}
	before := p.local
	if restore {
		*files = entry.Files
		if entry.Note != nil {
			p.local.Note = *entry.Note
			p.local.NoteThreads = matchingThreadReferences(p.local.Note, entry.ThreadReferences)
			p.local.NoteCaret = passageDraftSize(p.local.Note)
		}
	}
	if entry.Recalled && entry.Note != nil {
		p.local.HandledRecalledNotes = append(slices.Clone(before.HandledRecalledNotes), entry.Action)
	}
	p.local.QueuedAttachments = slices.DeleteFunc(slices.Clone(before.QueuedAttachments), func(queued passageQueuedAttachments) bool {
		return queued.Action == entry.Action
	})
	if !p.persist() {
		p.local = before
		return
	}
	if restore {
		p.notice = "queued input restored"
		if entry.Note != nil {
			p.notice = "note restored"
		}
	} else {
		for _, file := range entry.Files {
			p.releaseAttachment(file)
		}
		p.notice = "recovery discarded"
	}
}
