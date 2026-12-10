package sessionui

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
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

// A browser detail keeps its exact row even when the fold hides that row.
type conversationPicker struct {
	recovery   *recoveryChoice
	opening    string
	scope      retainedScope
	cwd, query string
	cursor     int
	search     *conversationSearch
	problem    string

	anchor                        browserRowKey
	target                        *retainedSelection
	screen                        string
	choice                        string
	history                       *savedHistoryView
	lifecycle                     *lifecycleMenu
	changes                       *savedChangeMenu
	changeResult                  *savedChangeResult
	changeOperation               statusOperation
	sendingChange, planning       bool
	confirmDelete                 *api.AgentConversationRow
	page                          api.AgentConversationPage
	selected                      []retainedSelection
	bulk, bulkConfirm, bulkCustom bool
	bulkWake                      string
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
	p := m.fold.conversations
	if p == nil {
		return "selection changed"
	}
	return m.savedScopeProblem(p.scope)
}

func (m *model) finishSavedVisibility() tea.Cmd {
	if p := m.fold.conversations; p != nil && p.screen == "visibility" && p.lifecycle == nil {
		return m.closeSavedDetail(p)
	}
	return nil
}

func (m *model) conversationKeys() []key {
	p := m.fold.conversations
	switch {
	case p.history != nil:
		return m.savedHistoryKeys(p)
	case p.changes != nil:
		return m.savedChangeKeys(p)
	default:
		return m.savedDetailKeys(p)
	}
}

func (m *model) conversationLines(capacity, width int) []line {
	p := m.fold.conversations
	switch {
	case p.history != nil:
		if reason := m.savedScopeProblem(p.scope); reason != "" {
			return []line{{{text: "saved history", bold: true}}}
		}
		return p.history.lines(*p.target, m.profileIdentity(p.target.scope.machine, p.target.scope.provider, p.target.scope.profile), capacity, width)
	case p.changes != nil:
		return m.savedChangeLines(p, capacity)
	case p.lifecycle != nil:
		var result []line
		for _, s := range p.lifecycle.lines() {
			result = append(result, line{{text: s}})
		}
		return result
	default:
		return m.savedDetailLines(p, capacity)
	}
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
