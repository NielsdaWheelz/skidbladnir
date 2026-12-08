package sessionui

import (
	"cmp"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// A saved recipient identifies the established reader and labels its local drafts.
// Only a current review page can provide a target for writing.
type passageRecipient struct {
	Ref          fleetclient.Reference  `json:"ref"`
	Conversation api.ReviewConversation `json:"conversation"`
	Profile      string                 `json:"profile"`
	Label        string                 `json:"label"`
	Epoch        string                 `json:"epoch,omitempty"`
	Foreground   api.PeerForeground     `json:"foreground,omitzero"`
	Environment  string                 `json:"environment,omitempty"`
	Directory    string                 `json:"directory,omitempty"`
	Name         string                 `json:"name"`
}

func (r passageRecipient) displayLabel() string {
	provider := strings.ToLower(r.Conversation.Provider)
	head, _, _ := strings.Cut(r.Label, " · ")
	if strings.EqualFold(head, provider) {
		return r.Label
	}
	return provider + " · " + r.Label
}

func (r passageRecipient) valid(ref fleetclient.Reference) bool {
	return r.Ref == ref && r.Profile != "" && r.Label != "" && r.Conversation.Provider != "" &&
		api.ValidSHA256(r.Conversation.Account) && api.ValidConversationID(r.Conversation.Thread)
}

func (p *passageView) peerProfiles() []api.Profile {
	if p.browser != nil {
		i := p.browser.peerIndex(p.ref.Machine)
		if i >= 0 && p.browser.peers[i].OK {
			return p.browser.peers[i].Profiles
		}
	}
	return nil
}

func (p *passageView) currentRecipient() (passageRecipient, bool) {
	if !p.workCurrent {
		return passageRecipient{}, false
	}
	return p.recipientFor(p.latest)
}

func (p *passageView) recipientFor(page api.ReviewPage) (passageRecipient, bool) {
	c, t := page.Conversation, page.Target
	if c == nil || t == nil || t.Session != p.ref.SessionRef() ||
		t.PaneID != p.ref.PaneID || t.Thread != c.Thread || !c.MatchesAccount(t.Foreground.Provider, t.Account) {
		return passageRecipient{}, false
	}
	profiles := p.peerProfiles()
	for _, profile := range profiles {
		if profile.Key != t.Profile || !c.MatchesAccount(profile.Provider, profile.RetainedAccountScope()) &&
			(!profile.Supports(api.LaunchManaged) || !c.MatchesAccount(profile.Provider, profile.AccountScope)) {
			continue
		}
		label := cmp.Or(displaytext.SingleLine(profile.Label), profile.Key)
		if slices.ContainsFunc(profiles, func(other api.Profile) bool {
			name := cmp.Or(displaytext.SingleLine(other.Label), other.Key)
			return other.Supports(api.LaunchManaged) && other.Key != profile.Key && strings.EqualFold(other.Provider, profile.Provider) && strings.EqualFold(name, label)
		}) {
			label += " (" + profile.Key + ")"
		}
		r := passageRecipient{Ref: p.ref, Conversation: *c, Profile: profile.Key, Label: label, Name: p.name, Epoch: page.Epoch, Foreground: t.Foreground, Environment: page.EnvironmentID, Directory: page.WorkspaceCWD}
		return r, r.valid(p.ref)
	}
	return passageRecipient{}, false
}

// A managed app address can outlive its writer. Only a complete, live page
// from that address and an enrolled profile establish its current recipient.
func (p *passageView) currentVisitRecipient(page api.ReviewPage) (passageRecipient, bool) {
	if p.ref.ConversationID == "" || page.Session != p.ref.SessionRef() || page.Target == nil || page.Target.Address() != p.ref.Target() ||
		page.Target.Thread != p.ref.ConversationID || !api.ValidPeerForeground(page.Target.Foreground) ||
		!api.ValidUUID(page.Epoch) || !slices.Contains(page.Capabilities, api.ManagedSessionProtocol) ||
		page.Unchanged || page.RetainBlocks != nil || page.BaseRevision != "" || page.WorkID != "" {
		return passageRecipient{}, false
	}
	return p.recipientFor(page)
}

func (p *passageView) observeCurrentVisit(page api.ReviewPage) (bool, error) {
	recipient, ok := p.currentVisitRecipient(page)
	if !ok {
		return false, &fleetclient.Failure{Code: "ReviewWorkScopeUnavailable", Message: "current provider visit unverified"}
	}
	// Reappearance of the exact actor can settle its own retained operations.
	exact := func(target api.ReviewTarget, epoch string) bool { return *page.Target == target && page.Epoch == epoch }
	original := p.local.Recipient
	if original != nil && original.Conversation == recipient.Conversation && original.Profile == recipient.Profile && original.Epoch == page.Epoch && original.Foreground == page.Target.Foreground ||
		p.latest.Target != nil && exact(*p.latest.Target, p.latest.Epoch) ||
		p.local.Edit != nil && exact(p.local.Edit.Request.Target, p.local.Edit.Request.Epoch) ||
		p.local.WorkReceipt != nil && exact(p.local.WorkReceipt.Target, p.local.WorkReceipt.Epoch) ||
		p.local.Delivery != nil && exact(p.local.Delivery.Target, p.local.Delivery.Epoch) {
		return false, nil
	}
	if p.unsettledAction() || p.editing || p.local.Edit != nil || p.local.Dirty || p.local.Conflict || p.local.WaitRevision != 0 {
		return true, nil
	}
	previous := p.local.Recipient
	p.local.Recipient = &recipient
	if !p.persist() {
		p.local.Recipient = previous
		return false, &fleetclient.Failure{Code: "ReviewWorkScopeUnavailable", Message: "could not save the receiving draft"}
	}
	p.profile, p.tabWriter = recipient.Profile, page.Target.Foreground
	p.reading = false
	p.windowGeneration++
	return false, nil
}

func (p *passageView) canKeepParkedDraft() bool {
	return p.parkedEpoch != "" && (p.local.Dirty || p.local.Conflict) && !p.unsettledAction() &&
		!p.editing && p.local.Edit == nil && p.local.WaitRevision == 0
}

func (p *passageView) rememberRecipient() {
	r, ok := p.currentRecipient()
	if !ok || p.localUnavailable || p.local.Recipient != nil && *p.local.Recipient == r {
		return
	}
	prior := p.local.Recipient
	p.local.Recipient = &r
	if !p.persist() {
		p.local.Recipient = prior
	}
}
