package sessionui

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func TestDesktopPassageGestureAndJump(t *testing.T) {
	ctx := t.Context()
	conversation := api.ReviewConversation{Provider: "Codex", Account: "work", Thread: "thread"}
	source := api.ReviewSource{
		Kind: "item", Provider: conversation.Provider, Account: conversation.Account,
		Thread: conversation.Thread, Projection: 1, Turn: "same-root", ItemKind: "agentMessage", Cutoff: "finished",
	}
	earlier, later := source, source
	earlier.Item, later.Item = "earlier", "later"
	body := "same e\u0301界"
	page := api.ReviewPage{Conversation: &conversation, Blocks: []api.ReviewBlock{
		{Source: earlier, VisibleText: body, Sealed: true},
		{Source: later, VisibleText: body, Sealed: true},
	}}
	view := &passageView{ctx: ctx, width: 100, height: 24, name: "backups", latest: page}
	view.showPage(page, false)
	view.paint()

	gesture := func(mod tea.KeyMod) tea.Cmd {
		for y, row := range view.rows {
			if view.book.page.Blocks[row.block].Source == later {
				x, y := view.startX, y+view.startY
				view.pointer(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft, Mod: mod})
				view.pointer(tea.MouseMotionMsg{X: x + 20, Y: y, Button: tea.MouseLeft, Mod: mod})
				return view.pointer(tea.MouseReleaseMsg{X: x + 20, Y: y, Button: tea.MouseLeft, Mod: mod})
			}
		}
		t.Fatal("later reply is outside demo window")
		return nil
	}

	if cmd := gesture(0); cmd != nil || view.focus != passageEditor || view.copy != body || view.seekID != nil {
		t.Fatalf("ordinary drag opened the shelf or changed the copy: %q", view.copy)
	}
	view.showPage(page, false)
	view.paint()
	if cmd := gesture(tea.ModAlt); cmd == nil || view.seekID == nil || len(view.seekID.Parts) != 1 {
		t.Fatal("option drag did not request a seal")
	}
	seed := view.seekID.Parts[0]
	if seed.Source != later || seed.StartByte != 0 || seed.EndByte != len(body) || seed.Text != body {
		t.Fatalf("wrong exact occurrence: %+v", seed)
	}
	sum := sha256.Sum256([]byte(body))
	seed.PrefixDigest = hex.EncodeToString(sum[:])
	cited := api.ReviewCitation{ID: newUUID(), Parts: []api.ReviewAnchor{seed}, Text: body}
	view.accept(passageRead{view: view, kind: passageSeal, req: api.ReviewPageRequest{Seek: view.seekID},
		page: api.ReviewPage{SeekState: "found", Citation: &cited}})
	if view.focus != passageShelf || len(view.shelf) != 1 {
		t.Fatal("sealed result did not reach the shelf")
	}

	view.local.Caret = 2
	view.follow = true
	caller := view.book.top
	peer := &passageView{ctx: ctx, name: "backups", local: passageEditorState{Caret: 5}}
	peer.showPage(page, true)
	peerTop := peer.book.top
	view.jump(cited)
	view.accept(passageRead{view: view, kind: passageJump, req: api.ReviewPageRequest{Seek: view.seekID},
		page: api.ReviewPage{SeekState: "found", NewerCursor: "adjacent-newer", Blocks: page.Blocks}})
	if view.reveal == nil || view.book.anchor.block != 1 || view.book.caret.offset != len(body) {
		t.Fatal("jump highlighted the wrong twin")
	}
	if cmd := view.scroll(100); cmd == nil || !view.reading {
		t.Fatal("scrolling past the jump did not request its newer window")
	}
	newer := source
	newer.Item = "next-reply"
	view.accept(passageRead{view: view, kind: passageNewer, window: view.windowGeneration,
		page: api.ReviewPage{Blocks: []api.ReviewBlock{{Source: newer, VisibleText: "next reply"}}}})
	if view.book.page.Blocks[0].Source.Item != "next-reply" {
		t.Fatal("forward paging did not display the adjacent reply")
	}
	if peer.book.top != peerTop || peer.local.Caret != 5 || peer.reveal != nil {
		t.Fatal("one viewer changed another viewer's location")
	}
	view.key(tea.KeyPressMsg{Code: tea.KeyEscape})
	if view.reveal != nil || view.focus != passageShelf || view.local.Caret != 2 ||
		view.book.top != caller || !view.follow {
		t.Fatal("escape lost the caller")
	}

	view.showPage(api.ReviewPage{Blocks: []api.ReviewBlock{
		{Source: later, VisibleText: body, Sealed: false},
	}}, false)
	view.book.anchor, view.book.caret = bookPos{0, 0}, bookPos{0, len(body)}
	if view.saveSelection() != nil || !strings.Contains(view.notice, "finish") {
		t.Fatal("streaming output acquired an immutable address")
	}
}

func TestDesktopTypedCitationNumberStaysPlain(t *testing.T) {
	text := "[1] "
	pane := &passageView{
		width: 100, height: 24, name: "backups",
		local: passageEditorState{Draft: []api.ReviewSegment{
			{Text: &text}, {Citation: &api.ReviewCitation{ID: newUUID(), Text: "source"}},
		}},
	}
	pane.paint()
	if len(pane.chips) != 1 || pane.chips[0].x != pane.startX+4 {
		t.Fatalf("painted hit areas include a typed number: %+v", pane.chips)
	}
}

func TestDesktopReapplyPreservesOtherEditorTextAndChip(t *testing.T) {
	a, b := "alpha", "beta"
	pane := &passageView{
		local: passageEditorState{Conflict: true, Dirty: true, Draft: []api.ReviewSegment{{Text: &a}}},
		latest: api.ReviewPage{Editor: &api.ReviewEditor{ID: newUUID(), Revision: 2,
			Segments: []api.ReviewSegment{
				{Text: &b}, {Citation: &api.ReviewCitation{ID: newUUID(), Text: "other editor's source"}},
			},
		}},
	}
	pane.editKey(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	got := pane.local.Draft
	if len(got) != 3 || got[0].Text == nil || *got[0].Text != b ||
		got[1].Citation == nil || got[2].Text == nil || *got[2].Text != a {
		t.Fatalf("reapplication should preserve the other editor's words and chip: %+v", got)
	}
}

func TestDesktopDeferredEnterDoesNotFollowNewRoot(t *testing.T) {
	text := "steer only the observed turn"
	draft := []api.ReviewSegment{{Text: &text}}
	target := api.ReviewTarget{Thread: "thread"}
	editor := api.ReviewEditor{ID: newUUID(), Revision: 2, Segments: draft}
	edit := &passageLocalEdit{Draft: draft}
	view := &passageView{
		journal: filepath.Join(t.TempDir(), "draft.json"),
		editing: true,
		local:   passageEditorState{Draft: draft, Dirty: true, Edit: edit, ID: editor.ID, Revision: 1},
		latest: api.ReviewPage{Editor: &editor, Target: &target, Epoch: newUUID(), CurrentRoot: "before",
			Modes: []string{"direct"}},
	}
	if cmd := view.submit("direct"); cmd != nil || view.sendAfterEdit == nil {
		t.Fatal("enter did not wait for the outstanding edit")
	}
	view.latest.CurrentRoot = ""
	cmd := view.settleEdit(passageEditResponse{view: view, edit: edit,
		result: api.ReviewEditorResult{State: "applied", Editor: editor, AppliedRevision: 2}})
	if cmd != nil || view.local.Delivery != nil || !strings.Contains(view.notice, "send again") {
		t.Fatal("a deferred steer reached the new root")
	}
}

func TestDesktopFollowUpCannotSubmitObsoleteBase(t *testing.T) {
	old, next := "possibly delivered", "new words"
	draft := []api.ReviewSegment{{Text: &old}}
	editor := api.ReviewEditor{ID: newUUID(), Revision: 7, Segments: draft}
	target := api.ReviewTarget{Thread: "thread"}
	id := newUUID()
	view := &passageView{
		journal: filepath.Join(t.TempDir(), "draft.json"),
		local: passageEditorState{
			ID: editor.ID, Revision: editor.Revision, Draft: draft, Base: draft,
			DeliveryID: id, Delivery: &api.ReviewDeliveryRequest{Scope: "main", EditorRevision: editor.Revision},
		},
		latest: api.ReviewPage{Target: &target, Editor: &editor, Epoch: newUUID(), Modes: []string{"direct"}},
	}
	view.settleDelivery(passageSendResponse{view: view, action: id,
		delivery: api.ReviewDelivery{Receipt: &api.ReviewReceipt{State: "unknown"}}})
	view.local.FollowUp = []api.ReviewSegment{{Text: &next}}
	if cmd := view.submit("direct"); cmd != nil || view.local.Delivery != nil {
		t.Fatal("following words submitted an older shared draft")
	}
}

func TestDesktopCapacityRefusalPreservesQuestionForFreshChild(t *testing.T) {
	text := "shorten these words"
	old := newUUID()
	draft := &passageChildDraft{AsideID: old, ActionID: newUUID(), Confirmed: true,
		Segments: []api.ReviewSegment{{Text: &text}}}
	view := &passageView{journal: filepath.Join(t.TempDir(), "draft.json"),
		local: passageEditorState{Child: draft}, child: &passageChild{passageChildDraft: draft}}
	result := api.ReviewAsideTurn{Result: &api.ReviewAsideResult{State: "failed", Reason: "capacity_refused"}}
	if cmd := view.handleChild(passageChildResponse{view: view, child: view.child, turn: &result}); cmd != nil {
		t.Fatal("capacity refusal triggered an automatic retry")
	}
	if draft.Confirmed || draft.ActionID != "" || draft.AsideID == old || *draft.Segments[0].Text != text {
		t.Fatalf("fresh child lost or submitted the saved question: %+v", draft)
	}
}
