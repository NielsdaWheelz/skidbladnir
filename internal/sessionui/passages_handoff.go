package sessionui

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

type passageSwitch struct {
	ID      string           `json:"id"`
	Profile string           `json:"profile"`
	Account string           `json:"account"`
	Source  api.ReviewTarget `json:"source"`
	Epoch   string           `json:"epoch"`
}

type passageSwitchResult struct {
	source   *passageView
	id       string
	result   fleetclient.Result
	receiver *api.ReviewPage
}

func (p *passageView) switchOptions() []api.Profile {
	if !p.workCurrent || p.latest.Target == nil || !api.ValidUUID(p.latest.Epoch) {
		return nil
	}
	var result []api.Profile
	for _, profile := range p.peerProfiles() {
		if profile.Supports(api.LaunchManaged) && profile.Key != p.latest.Target.Profile && api.ValidSHA256(profile.AccountScope) {
			result = append(result, profile)
		}
	}
	return result
}

func (p *passageView) openSwitch() tea.Cmd {
	if p.local.Switch != nil {
		return p.checkSwitch()
	}
	if p.switchHasPendingWork() {
		p.fail("finish the pending draft or delivery before switching")
		return nil
	}
	profiles := p.switchOptions()
	if len(profiles) == 0 {
		p.fail("no other provider profile is available")
		return nil
	}
	options := make([]barOption, len(profiles))
	for i, profile := range profiles {
		label := cmp.Or(profile.Label, profile.Key)
		if label != profile.Key {
			label += " · " + profile.Key
		}
		options[i] = barOption{key: profile.Key, label: label}
	}
	s := &slot{label: "to", selected: options[0]}
	p.askInBar(&question{verb: "switch", slot: s, check: func(*model) barFacts {
		f := barFacts{options: options}
		at := s.index(options)
		if p.switchHasPendingWork() || p.local.Switch != nil {
			f.why = "finish the pending draft or delivery before switching"
		} else if at < 0 {
			f.why = "choose a provider profile"
		} else {
			profile := profiles[at]
			if !slices.ContainsFunc(p.switchOptions(), func(current api.Profile) bool {
				return current.Key == profile.Key && current.AccountScope == profile.AccountScope && current.Provider == profile.Provider
			}) {
				f.why = "provider profile changed · reopen switch"
			}
		}
		return f
	}, perform: func(*model) tea.Cmd {
		profile := profiles[s.index(options)]
		p.local.Switch = &passageSwitch{newUUID(), profile.Key, profile.AccountScope, *p.latest.Target, p.latest.Epoch}
		if !p.persist() {
			p.local.Switch = nil
			return nil
		}
		p.painted = nil
		return p.checkSwitch()
	}})
	return nil
}

func (p *passageView) switchHasPendingWork() bool {
	return p.local.Dirty || p.local.Conflict || p.local.Edit != nil || p.editing || p.sending || p.local.Delivery != nil || p.local.SideChat != nil
}

func (p *passageView) checkSwitch() tea.Cmd {
	pending := p.local.Switch
	if pending == nil || p.switchBusy {
		return nil
	}
	expected := api.ReviewConversation{Account: pending.Account, Thread: pending.Source.Thread}
	for _, profile := range p.peerProfiles() {
		if profile.Key == pending.Profile && profile.Supports(api.LaunchManaged) && profile.AccountScope == pending.Account {
			expected.Provider = profile.Provider
			break
		}
	}
	p.switchBusy = true
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(p.ctx, 45*time.Second)
		defer cancel()
		request := fleetclient.Request{Operation: "switch", Ref: p.ref, ID: pending.ID, Profile: pending.Profile, ExpectedAccount: pending.Account, Epoch: pending.Epoch, ReviewTarget: &pending.Source}
		for {
			result := p.client.Execute(ctx, request)
			receipt, ok := result.Value.(api.AgentSwitchReceipt)
			event := passageSwitchResult{source: p, id: pending.ID, result: result}
			if expected.Provider != "" && result.OK && ok && receipt.State == "created" && receipt.Target != nil && *receipt.Target == p.ref.Target() {
				request := pageRequest(p.ref, "conversation", nil, "")
				request.Latest, request.Conversation = true, &expected
				var page api.ReviewPage
				if p.client.Review(ctx, p.ref.Machine, http.MethodPost, "/v1/review-pages", request, &page) == nil {
					event.receiver = &page
				}
			}
			if !result.OK || !ok || receipt.State != "unknown" || ctx.Err() != nil {
				return event
			}
			select {
			case <-ctx.Done():
				return event
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
}

func (m *model) finishSwitch(event passageSwitchResult) tea.Cmd {
	p := m.managedViews[event.source.ref]
	if p == nil || p.journal != event.source.journal {
		return nil
	}
	attempt := p.local.Switch
	if attempt == nil || event.id != attempt.ID {
		return nil
	}
	p.switchBusy = false
	receipt, ok := event.result.Value.(api.AgentSwitchReceipt)
	if !ok || receipt.State == "unknown" {
		if failure := event.result.Error; failure != nil && failure.Code == "AgentLaunchConflict" {
			p.fail("switch id belongs to another request")
			p.local.Switch = nil
			p.persist()
		} else if failure != nil && failure.Code == "AgentSwitchRefused" {
			p.fail("could not switch · " + strings.TrimPrefix(reviewError(failure), "provider switch refused: "))
			p.local.Switch = nil
			p.persist()
		} else if failure != nil {
			p.fail("switch unconfirmed · " + reviewError(failure) + " · /switch checks again")
		} else {
			p.fail("switch unconfirmed · /switch checks the same request")
		}
		return nil
	}
	if receipt.State != "created" || receipt.Target == nil {
		p.fail("could not switch · " + displaytext.SingleLine(receipt.Reason))
		p.local.Switch = nil
		p.persist()
		return nil
	}
	if receipt.ID != attempt.ID || p.ref.ConversationID == "" || *receipt.Target != p.ref.Target() || receipt.Thread != p.ref.ConversationID {
		p.fail("provider switch receipt does not match this conversation")
		return nil
	}
	page := event.receiver
	if p.parkedEpoch != "" && (page == nil || page.Epoch != p.parkedEpoch) {
		// Another client may already have moved on from the committed receiver.
		prior := p.local
		p.local.Switch, p.local.ReceivedSwitch = nil, attempt.ID
		if !p.persist() {
			p.local = prior
			return nil
		}
		return p.read(passageLatest, "", nil)
	}
	if page == nil || page.Target == nil || page.Target.Profile != attempt.Profile || page.Target.Account != attempt.Account || page.Epoch == attempt.Epoch {
		p.fail("provider ready · receiving visit unverified · /switch checks again")
		return nil
	}
	recipient, ok := p.currentVisitRecipient(*page)
	if !ok {
		p.fail("provider ready · receiving profile unverified · /switch checks again")
		return nil
	}
	// This reader still owns the same journal and attachment cache. Commit its
	// new recipient together with the receipt before any subsequent read.
	prior := p.local
	p.local.Switch, p.local.ReceivedSwitch = nil, attempt.ID
	parked := p.unsettledAction() || p.editing || p.local.Edit != nil || p.local.Dirty || p.local.Conflict || p.local.WaitRevision != 0
	if !parked {
		p.local.Recipient = &recipient
	}
	if !p.persist() {
		p.local = prior
		return nil
	}
	if parked {
		return p.accept(passageRead{view: p, kind: passageLatest, page: *page, originEpoch: p.readEpoch(), parked: true})
	}
	p.parkedEpoch, p.parkedRoot = "", nil
	p.profile, p.tabWriter = attempt.Profile, page.Target.Foreground
	p.cancelScroll()
	p.work, p.reveal, p.reading = nil, nil, nil
	p.windowGeneration++
	if p.visible() && m.rail.client != nil {
		m.setTab(m.currentTab(), p.tabTarget())
	}
	return tea.Batch(p.cancelSeek(), p.accept(passageRead{view: p, kind: passageLatest, page: *page, originEpoch: p.latest.Epoch}))
}

// The host restores the shared editor. Files and the note belong to this
// client. Retain the source journal so a failed or interrupted copy can retry.
func (next *passageView) receiveSwitch(id string, p *passageView) error {
	if next.local.ReceivedSwitch == id {
		return nil
	}
	if next.localUnavailable || p.localUnavailable {
		return errors.New("local draft unavailable")
	}
	if next.local.Dirty || next.local.Edit != nil || len(next.local.Note) != 0 ||
		len(next.local.MainAttachments) != 0 || len(next.local.NoteAttachments) != 0 || next.local.hasFollowUp() {
		return errors.New("existing local drafts kept in both panes")
	}
	if p.local.Edit != nil || p.local.Delivery != nil || p.local.Conflict ||
		p.local.WaitRevision != 0 && p.local.hasFollowUp() ||
		p.local.Dirty && (next.latest.Editor == nil || !slices.EqualFunc(p.local.Base, next.latest.Editor.Segments, textedit.SameSegment)) {
		return errors.New("an unresolved draft remains in the original pane")
	}
	for _, group := range [][]passageAttachment{p.local.MainAttachments, p.local.NoteAttachments, p.local.FollowAttachments} {
		for _, file := range group {
			if file.CacheID == "" {
				continue
			}
			original, err := fleetclient.OpenReviewAttachment(p.attachmentPath(file), file.Descriptor.Kind)
			if err == nil {
				if original.MatchDraft(file.Descriptor, true) {
					var copy *fleetclient.ReviewAttachmentFile
					copy, err = original.Snapshot(next.attachmentPath(file))
					if copy != nil {
						_ = copy.Close()
					}
				} else {
					err = errors.New("attachment changed")
				}
				_ = original.Close()
			}
			if err != nil {
				return errors.New("original attachment unavailable")
			}
		}
	}

	previous := next.local
	if p.local.Dirty {
		next.local.Draft, next.local.Dirty = slices.Clone(p.local.Draft), true
	}
	if slices.EqualFunc(p.local.Draft, next.local.Draft, textedit.SameSegment) {
		next.local.Caret = p.local.Caret
	}
	next.local.MainThreads = slices.Clone(p.local.MainThreads)
	next.local.MainAttachments = slices.Clone(p.local.MainAttachments)
	next.local.Note, next.local.NoteCaret = slices.Clone(p.local.Note), p.local.NoteCaret
	next.local.NoteThreads = slices.Clone(p.local.NoteThreads)
	next.local.NoteAttachments = slices.Clone(p.local.NoteAttachments)
	next.local.FollowUp, next.local.FollowCaret = slices.Clone(p.local.FollowUp), p.local.FollowCaret
	next.local.FollowAttachments = slices.Clone(p.local.FollowAttachments)
	next.local.ReceivedSwitch = id
	if !next.persist() {
		next.local = previous
		return errors.New("could not save the receiving draft")
	}
	next.note = p.note
	return nil
}

func (p *passageView) receiveWorktreeDraft(page *api.ReviewPage) {
	move, target := page.WorktreeHandoff, page.Target
	if move == nil || !p.workCurrent || target == nil || p.local.ReceivedSwitch == move.ID ||
		!api.ValidUUID(move.ID) || !api.ValidUUID(move.EditorID) || !api.ValidUUID(move.Epoch) ||
		move.From.Thread != target.Thread || move.From.Account != target.Account || move.From.Profile != target.Profile ||
		move.From.Foreground.Provider != target.Foreground.Provider || move.From.Session.Machine != p.ref.Machine {
		return
	}
	ref := fleetclient.Reference{Machine: p.ref.Machine, ConversationID: move.From.Session.ConversationID, TmuxID: move.From.Session.TmuxID, IdentityToken: move.From.Session.IdentityToken, PaneID: move.From.PaneID}
	if ref == p.ref {
		return
	}
	var source *passageView
	if p.browser != nil {
		source = p.browser.managedViews[ref]
	}
	if source == nil || source.local.ID != move.EditorID {
		// A cold client can have several independently parked readers under
		// one session handle. Only the proven old editor can own these files.
		source = nil
		dir := filepath.Join(p.stateDir, "passage-viewer", ref.Handle())
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			p.fail("could not open the original draft")
			return
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			raw, err := privatefile.ReadAll(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			var local passageEditorState
			if err != nil || json.Unmarshal(raw, &local) != nil {
				p.fail("could not open the original draft")
				return
			}
			hasSelection := len(local.MainAttachments)+len(local.NoteAttachments)+len(local.NoteThreads)+len(local.MainThreads) > 0
			hasText := local.Dirty || local.Edit != nil || local.Caret != 0 || len(local.Note) > 0 || local.hasFollowUp()
			if local.ID != move.EditorID || (!hasSelection && !hasText) {
				continue
			}
			if source != nil {
				p.fail("several original viewers have drafts · open the worktree in the original viewer")
				return
			}
			source = &passageView{local: local, journal: path}
		}
	}
	if source == nil {
		previous := p.local.ReceivedSwitch
		p.local.ReceivedSwitch = move.ID
		if !p.persist() {
			p.local.ReceivedSwitch = previous
		}
		return
	}
	if err := p.receiveSwitch(move.ID, source); err != nil {
		p.fail(err.Error())
	}
}
