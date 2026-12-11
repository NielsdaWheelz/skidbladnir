package sessions

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

var ErrRecoveryTitleChanged = errors.New("the codex title no longer identifies this saved conversation")

// RecoveryTitle belongs to the observed physical pane, independently of
// its launch directory and permissions.
type RecoveryTitle struct{ Text, CWD string }

// Collapse animation phases without discarding the indicator itself. The
// provider compares literal names and possible activity-prefixed names.
func codexObservedTitle(title string) string {
	if !utf8.ValidString(title) || utf8.RuneCountInString(title) >= 240 {
		return ""
	}
	rest := strings.TrimPrefix(title, "● ")
	offset := len(title) - len(rest)
	if first, _, ok := strings.Cut(rest, " "); ok && utf8.RuneCountInString(first) == 1 && strings.Contains("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏", first) {
		return title[:offset] + "⠋" + rest[len(first):]
	}
	if strings.HasPrefix(rest, "[ . ] Action Required | ") {
		return title[:offset] + "[ ! ]" + rest[len("[ . ]"):]
	}
	return title
}

func (m *Manager) recoveryCodexTitle(ctx context.Context, profile agentruntime.Profile, account string, title RecoveryTitle) (native, reason string) {
	var result struct{ Native, Reason string }
	if profile.Provider != agentruntime.ProviderCodex || title.Text == "" || !validWorkspacePath(title.CWD) {
		return "", "title_missing"
	}
	if err := m.retainedCommand(ctx, profile, "", account, []string{"--recovery-title=" + title.Text, "--cwd", title.CWD}, &result); err != nil {
		return "", "title_catalog_unavailable"
	}
	if api.ValidUUID(result.Native) && result.Reason == "" {
		return result.Native, ""
	}
	switch result.Reason {
	case "title_missing", "title_unsupported", "title_not_found", "title_not_unique", "conversation_archived":
		return "", result.Reason
	case "":
		return "", "title_unverified" // an older catalog reports only a null native id
	default:
		return "", "title_catalog_unavailable"
	}
}
