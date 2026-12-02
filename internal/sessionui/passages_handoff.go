package sessionui

import (
	"context"
	"errors"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type passageSwitch struct {
	ID      string           `json:"id"`
	Profile string           `json:"profile"`
	Account string           `json:"account"`
	Source  api.ReviewTarget `json:"source"`
	Epoch   string           `json:"epoch"`
}

type passageSwitchResult struct {
	source *passageView
	id     string
	result fleetclient.Result
}

func (p *passageView) switchOptions() []api.Profile {
	if p.browser == nil || !p.workCurrent || p.latest.Target == nil || !api.ValidUUID(p.latest.Epoch) {
		return nil
	}
	peer := p.browser.peerIndex(p.ref.Machine)
	if peer < 0 || !p.browser.peers[peer].OK {
		return nil
	}
	var result []api.Profile
	for _, profile := range p.browser.peers[peer].Profiles {
		if profile.Managed && profile.Key != p.latest.Target.Profile && api.ValidSHA256(profile.AccountScope) {
			result = append(result, profile)
		}
	}
	return result
}

func (p *passageView) openSwitch() tea.Cmd {
	if p.local.Switch != nil {
		return p.checkSwitch()
	}
	if p.local.Dirty || p.local.Conflict || p.local.Edit != nil || p.editing || p.sending || p.local.Delivery != nil || p.local.SideChat != nil {
		p.notice = "finish the pending draft or delivery before switching"
		return nil
	}
	p.switchChoices = p.switchOptions()
	p.switchRow = 0
	if len(p.switchChoices) == 0 {
		p.notice = "no other provider profile is available"
	}
	return nil
}

func (p *passageView) switchKey(key string) tea.Cmd {
	switch key {
	case "esc":
		p.switchChoices = nil
	case "up":
		p.switchRow = max(0, p.switchRow-1)
	case "down":
		p.switchRow = min(len(p.switchChoices)-1, p.switchRow+1)
	case "enter":
		profile := p.switchChoices[p.switchRow]
		p.switchChoices = nil
		if !slices.Contains(p.switchOptions(), profile) {
			p.notice = "provider profile changed · select it again"
			return nil
		}
		p.local.Switch = &passageSwitch{newUUID(), profile.Key, profile.AccountScope, *p.latest.Target, p.latest.Epoch}
		if !p.persist() {
			p.local.Switch = nil
			return nil
		}
		return p.checkSwitch()
	}
	return nil
}

func (p *passageView) checkSwitch() tea.Cmd {
	pending := p.local.Switch
	if pending == nil || p.switchBusy {
		return nil
	}
	p.switchBusy, p.notice = true, "switching provider…"
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(p.ctx, 45*time.Second)
		defer cancel()
		request := fleetclient.Request{Operation: "switch", Ref: p.ref, ID: pending.ID, Profile: pending.Profile, ExpectedAccount: pending.Account, Epoch: pending.Epoch, ReviewTarget: &pending.Source}
		for {
			result := p.client.Execute(ctx, request)
			receipt, ok := result.Value.(api.AgentSwitchReceipt)
			if !result.OK || !ok || receipt.State != "unknown" || ctx.Err() != nil {
				return passageSwitchResult{p, pending.ID, result}
			}
			select {
			case <-ctx.Done():
				return passageSwitchResult{p, pending.ID, result}
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
}

func (m *model) finishSwitch(event passageSwitchResult) tea.Cmd {
	p := event.source
	attempt := p.local.Switch
	if attempt == nil || event.id != attempt.ID {
		return nil
	}
	p.switchBusy = false
	receipt, ok := event.result.Value.(api.AgentSwitchReceipt)
	if !ok || receipt.State == "unknown" {
		if failure := event.result.Error; failure != nil && failure.Code == "AgentLaunchConflict" {
			p.notice = "switch id belongs to another request"
			p.local.Switch = nil
			p.persist()
		} else if failure != nil && failure.Code == "AgentSwitchRefused" {
			p.notice = "could not switch · " + reviewError(failure)
			p.local.Switch = nil
			p.persist()
		} else if failure != nil {
			p.notice = "switch unconfirmed · " + reviewError(failure) + " · option+v checks again"
		} else {
			p.notice = "switch unconfirmed · option+v checks the same request"
		}
		return nil
	}
	if receipt.State != "created" || receipt.Target == nil {
		p.notice = "could not switch · " + displaytext.SingleLine(receipt.Reason)
		p.local.Switch = nil
		p.persist()
		return nil
	}
	target := receipt.Target
	ref := fleetclient.Reference{Machine: p.ref.Machine, TmuxID: target.TmuxID, IdentityToken: target.IdentityToken, PaneID: target.PaneID}
	next := m.reader(ref, p.name, p.cwd, attempt.Profile)
	// The worker restored the shared segments and caret. These local companions
	// carry the owner's selected files and thread links without sending them.
	if next.local.ReceivedSwitch != attempt.ID {
		if next.local.Dirty || next.local.Edit != nil || len(next.local.Note) != 0 ||
			len(next.local.MainAttachments) != 0 || len(next.local.NoteAttachments) != 0 {
			p.notice = "provider ready · existing local drafts kept in both panes"
			return nil
		}
		for _, group := range [][]passageAttachment{p.local.MainAttachments, p.local.NoteAttachments} {
			for _, file := range group {
				if file.CacheID == "" {
					continue
				}
				original, err := fleetclient.OpenReviewAttachment(p.attachmentPath(file), file.Descriptor.Kind)
				if err == nil {
					original.Descriptor.Name = file.Descriptor.Name
					if original.Descriptor == file.Descriptor {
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
					p.notice = "provider ready · original attachment unavailable"
					return nil
				}
			}
		}
		next.local.MainThreads = slices.Clone(p.local.MainThreads)
		next.local.MainAttachments = slices.Clone(p.local.MainAttachments)
		next.local.Note, next.local.NoteCaret = slices.Clone(p.local.Note), p.local.NoteCaret
		next.local.NoteThreads = slices.Clone(p.local.NoteThreads)
		next.local.NoteAttachments = slices.Clone(p.local.NoteAttachments)
		next.local.ReceivedSwitch = attempt.ID
		next.note = p.note
		if !next.persist() {
			p.notice = "provider ready · could not save its local draft"
			return nil
		}
	}
	p.local.Switch = nil
	p.persist()
	if !p.visible() {
		p.notice = "provider ready · open the new session"
		return nil
	}
	next.previous = p.previous
	return m.resumeReader(next)
}
