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
		if !profile.Supports(api.LaunchManaged) || profile.Key != t.Profile || !c.MatchesAccount(profile.Provider, profile.AccountScope) {
			continue
		}
		label := cmp.Or(displaytext.SingleLine(profile.Label), profile.Key)
		if slices.ContainsFunc(profiles, func(other api.Profile) bool {
			name := cmp.Or(displaytext.SingleLine(other.Label), other.Key)
			return other.Supports(api.LaunchManaged) && other.Key != profile.Key && strings.EqualFold(other.Provider, profile.Provider) && strings.EqualFold(name, label)
		}) {
			label += " (" + profile.Key + ")"
		}
		r := passageRecipient{p.ref, *c, profile.Key, label, p.name}
		return r, r.valid(p.ref)
	}
	return passageRecipient{}, false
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
