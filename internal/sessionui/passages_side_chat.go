package sessionui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type passageSideChat struct {
	Operation api.OperationKey            `json:"operation,omitzero"`
	Source    api.ReviewSideChatFrom      `json:"source"`
	ID        string                      `json:"id"`
	InputID   string                      `json:"inputId"`
	Original  []api.ReviewSegment         `json:"original"`
	Question  string                      `json:"question"`
	Refs      []api.ReviewThreadReference `json:"refs,omitempty"`
	Note      bool                        `json:"note,omitempty"`
	Sent      bool                        `json:"sent,omitempty"`
}

type passageSideChatResult struct {
	operation api.OperationKey
	view      *passageView
	id        string
	child     api.ReviewAsideChild
	receipt   *api.ReviewReceipt
	err       error
}

func sideChatQuestion(draft []api.ReviewSegment) (string, bool) {
	if len(draft) == 0 || draft[0].Text == nil {
		return "", false
	}
	text := strings.TrimSpace(*draft[0].Text)
	end := strings.IndexFunc(text, unicode.IsSpace)
	if end < 0 {
		end = len(text)
	}
	if command := strings.ToLower(text[:end]); command != "/side" && command != "/btw" {
		return "", false
	}
	return strings.TrimSpace(text[end:]), true
}

func (p *passageView) submitSideChat(mode string, draft []api.ReviewSegment, text string) tea.Cmd {
	if mode != "direct" {
		p.fail("side chats open with enter")
		return nil
	}
	if p.sideChatBusy {
		p.inform("side chat pending · check its result")
		return nil
	}
	if p.local.SideChat != nil {
		p.fail("choose check side chat for the previous request")
		return nil
	}
	if !p.workCurrent || p.latest.Target == nil || !api.ValidUUID(p.latest.Epoch) ||
		!slices.Contains(p.latest.Capabilities, api.ReviewSideChatCapability) {
		p.fail("side chat unavailable in this conversation")
		return nil
	}
	if draft != nil && (len(draft) != 1 || len(*p.composerAttachments(p.note)) != 0) {
		p.fail("open the side chat, then add passages or files in its draft")
		return nil
	}
	p.local.SideChat = &passageSideChat{
		Source: api.ReviewSideChatFrom{Target: *p.latest.Target, Epoch: p.latest.Epoch, EnvironmentID: p.latest.EnvironmentID},
		ID:     newUUID(), InputID: newUUID(), Original: slices.Clone(draft), Question: text, Note: p.note,
	}
	p.local.SideChat.Refs = matchingThreadReferences(draft, *p.threadReferences(p.note))
	if !p.persist() {
		p.local.SideChat = nil
		return nil
	}
	return p.checkSideChat(true)
}

func (p *passageView) selectedForkTurn() string {
	i := p.book.caret.block
	if i != p.book.anchor.block || i < 0 || i >= len(p.book.page.Blocks) || !p.workCurrent || p.latest.Target == nil ||
		p.window.WorkID != "" || p.window.Conversation == nil || p.latest.Conversation == nil || *p.window.Conversation != *p.latest.Conversation ||
		p.window.Epoch != p.latest.Epoch || !slices.Contains(p.latest.Capabilities, api.ReviewSideChatCapability) {
		return ""
	}
	source := p.book.page.Blocks[i].Source
	if source.Kind != "item" || source.Thread != p.latest.Target.Thread || source.Account != p.latest.Target.Account || source.Turn == p.latest.CurrentRoot || !api.ValidReviewWorkID(source.Turn) {
		return ""
	}
	return source.Turn
}

func (p *passageView) forkSelectedTurn() tea.Cmd {
	turn := p.selectedForkTurn()
	if turn == "" || p.local.SideChat != nil || p.sideChatBusy {
		return nil
	}
	p.local.SideChat = &passageSideChat{Source: api.ReviewSideChatFrom{Target: *p.latest.Target, Epoch: p.latest.Epoch, EnvironmentID: p.latest.EnvironmentID, ThroughTurn: turn}, ID: newUUID(), InputID: newUUID()}
	if !p.persist() {
		p.local.SideChat = nil
		return nil
	}
	return p.checkSideChat(true)
}

func (p *passageView) checkSideChat(create bool) tea.Cmd {
	pending := p.local.SideChat
	if pending == nil || p.sideChatBusy {
		return nil
	}
	if pending.Source.Target.Session != p.ref.SessionRef() || pending.Source.Target.PaneID != p.ref.PaneID {
		p.fail("side chat source changed")
		return nil
	}
	p.sideChatBusy = true
	p.inform("checking side chat…")
	return func() tea.Msg {
		out := passageSideChatResult{view: p, id: pending.ID}
		ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
		defer cancel()
		if create && !pending.Operation.Valid() {
			var caps api.HostCapabilities
			caps, out.err = p.client.LifecycleCapabilities(ctx, pending.Source.Target.Session.Machine)
			if out.err == nil {
				out.operation = api.OperationKey{Incarnation: caps.StoreIncarnation, ID: pending.ID}
			}
			return out
		}
		id := pending.ID
		if pending.Operation.Valid() {
			id = pending.Operation.String()
		}
		for {
			out.child, out.err = p.client.SideChat(ctx, id, pending.Source, create)
			create = false
			if out.err != nil || out.child.Ready != nil ||
				out.child.State == "refused" || out.child.State == "ended" || out.child.Reason != "" && out.child.State == "created" {
				return out
			}
			select {
			case <-ctx.Done():
				return out
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
}

func (p *passageView) settleSideChat(out passageSideChatResult) tea.Cmd {
	pending := p.local.SideChat
	if pending == nil || pending.ID != out.id {
		return nil
	}
	p.sideChatBusy = false
	if out.operation.Valid() {
		pending.Operation = out.operation
		if !p.persist() {
			pending.Operation = api.OperationKey{}
			return nil
		}
		return p.checkSideChat(true)
	}
	keepQuestion := func() bool {
		if pending.Original != nil || pending.Question == "" {
			return true
		}
		text := "/side " + pending.Question
		return p.keepRejectedCommand(pending.ID, []api.ReviewSegment{{Text: &text}})
	}
	var refusal *fleetclient.Failure
	if out.child.Ready == nil && errors.As(out.err, &refusal) &&
		refusal.Dispatch == "not_sent" && refusal.Code != "ReviewNotFound" ||
		out.err == nil && (out.child.State == "refused" || out.child.State == "ended") {
		p.fail("side chat refused")
		if out.err == nil && out.child.Reason != "" {
			p.appendResult(" · " + out.child.Reason)
		}
		if !keepQuestion() {
			return nil
		}
		p.local.SideChat = nil
		if !p.persist() {
			p.local.SideChat = pending
		}
		return nil
	}
	child := out.child.Ready
	if child == nil {
		p.fail("side chat unconfirmed · choose check side chat")
		return nil
	}
	if out.err != nil {
		p.fail("side chat question unconfirmed · choose check side chat")
		return nil
	}
	ref := fleetclient.ReferenceFromTarget(child.Session.Machine, child.Address())
	if pending.Question != "" && out.receipt == nil {
		observe := pending.Sent
		pending.Sent = true
		if !p.persist() {
			pending.Sent = observe
			return nil
		}
		p.sideChatBusy = true
		p.inform("checking side chat question…")
		return func() tea.Msg {
			request := fleetclient.Request{Operation: "send", ID: pending.InputID,
				Mode: "direct", Ref: ref, ReviewTarget: child, Epoch: out.child.ReadyEpoch, Text: pending.Question,
				ThreadRecords: pending.Refs, Observe: observe}
			ctx, cancel := context.WithTimeout(p.ctx, 12*time.Second)
			defer cancel()
			for {
				result := p.client.Execute(ctx, request)
				receipt, ok := result.Value.(api.ReviewReceipt)
				if !ok {
					out.err = result.Error
					if out.err == nil {
						out.err = fleetclient.Failed("protocol_error", "unknown").Error
					}
					break
				}
				out.receipt = &receipt
				if receipt.State != "claimed" && receipt.State != "unknown" {
					break
				}
				request.Observe = true
				select {
				case <-ctx.Done():
					return out
				case <-time.After(250 * time.Millisecond):
				}
			}
			return out
		}
	}
	if out.receipt != nil {
		switch out.receipt.State {
		case "accepted", "steered", "queued":
		case "refused", "failed", "interrupted", "invalid", "conflict":
			p.fail("side chat opened · question " + out.receipt.State)
			if out.receipt.Reason != "" {
				p.appendResult(" · " + modeUnavailableLabel(out.receipt.Reason))
			}
			if !keepQuestion() {
				return nil
			}
			p.local.SideChat = nil
			if !p.persist() {
				p.local.SideChat = pending
			}
			return nil
		default:
			p.fail("side chat question unconfirmed · choose check side chat")
			return nil
		}
	}
	p.local.SideChat = nil
	var clear tea.Cmd
	current, _ := p.editorText()
	if pending.Original != nil && pending.Source.ThroughTurn == "" && p.note == pending.Note && p.child == nil && slices.EqualFunc(*current, pending.Original, passageSameSegment) {
		noteThreads := p.local.NoteThreads
		if p.note {
			p.local.NoteThreads = nil
		}
		clear = p.changeEditor(0, passageDraftSize(*current), nil)
		if len(*current) != 0 {
			p.local.SideChat, p.local.NoteThreads = pending, noteThreads
			return nil
		}
		p.note = false
	} else if !p.persist() {
		p.local.SideChat = pending
		return nil
	}
	name := "side chat"
	if pending.Source.ThroughTurn != "" {
		name = "fork"
	}
	p.inform(name + " ready")
	if !p.visible() {
		return clear
	}
	return tea.Batch(clear, func() tea.Msg {
		return passageOpened{from: p, ref: ref, name: name, cwd: p.cwd, profile: child.Profile}
	})
}
