package sessionui

import "github.com/NielsdaWheelz/skidbladnir/internal/api"

func (p *passageView) receiptInReader(t api.ReviewTarget) bool {
	if t.Session != p.ref.SessionRef() || t.PaneID != p.ref.PaneID || t.Thread == "" {
		return false
	}
	if current := p.latest.Target; current != nil {
		return sameAnswerConversation(t, *current)
	}
	if c := p.latest.Conversation; c != nil {
		return c.Thread == t.Thread && c.MatchesAccount(t.Foreground.Provider, t.Account)
	}
	return true // This reader still owns the original session/pane journal.
}
