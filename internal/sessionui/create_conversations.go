package sessionui

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

type retainedScope struct {
	machine, profile, provider, account string
}

type retainedSelection struct {
	scope retainedScope
	row   api.AgentConversationRow
}

// The retained operation owns the exact row while checking or asking.
type conversationPicker struct {
	live       *api.LiveTarget
	host       savedHost
	scope      retainedScope
	cwd, query string
	cursor     int
	search     *conversationSearch
	problem    string

	anchor                  browserRowKey
	target                  *retainedSelection
	screen                  string
	lifecycle               *lifecycleMenu
	changes                 *savedChangeMenu
	changeOperation         statusOperation
	sendingChange, planning bool
	page                    api.AgentConversationPage
	selected                []retainedSelection
	bulk                    bool
}
type conversationSearch struct{ cancel context.CancelFunc }

func (p *conversationPicker) stop() {
	if p.search != nil {
		p.search.cancel()
		p.search = nil
	}
}

func (m *model) conversationScopeProblem() string {
	if m.blurred {
		return "search paused"
	}
	p := m.savedBrowser.detail
	if p == nil {
		return "selection changed"
	}
	return m.savedScopeProblem(p.scope)
}

func retainedLabel(row api.AgentConversationRow) string {
	key := sha256.Sum256([]byte(row.Conversation.Thread))
	parts := []string{fmt.Sprintf("%x", key[:4])}
	if row.Archived && (row.Lifecycle == nil || row.Lifecycle.State != "archived") {
		parts[0] = "archived " + parts[0]
	}
	name := displaytext.SingleLine(row.Name)
	if name == "" {
		name = "untitled"
	}
	parts = append(parts, name)
	if row.NativePrior != nil {
		parts = append(parts, "native")
	}
	if row.Lifecycle != nil && row.Lifecycle.State != "active" {
		parts = append(parts, lifecycleLabel(row.Lifecycle))
	}
	if row.Pinned != nil && *row.Pinned {
		parts = append(parts, "pinned")
	}
	if row.Read != nil && !*row.Read {
		parts = append(parts, "unread")
	}
	if project := displaytext.SingleLine(row.Project); project != "" {
		parts = append(parts, project)
	}
	if tag := displaytext.SingleLine(row.Tag); tag != "" {
		parts = append(parts, tag)
	}
	return strings.Join(parts, " · ")
}
