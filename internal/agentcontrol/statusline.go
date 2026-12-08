package agentcontrol

import (
	"regexp"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/sessionselection"
)

const settingsSeparator = " │ "

var settingsSegment = regexp.MustCompile(`^\[(?:model ([^\[\]│]+)(?: │ effort ([^\[\]│]+))?|effort ([^\[\]│]+))\]`)

// readSettingsSegment reads the enrolled status line's bounded segment at
// the caller's provider-specific anchor. The rest of the row belongs to the
// caller, which proves the right boundary before publishing either label.
func readSettingsSegment(text string) (sessionselection.Selection, string, bool) {
	match := settingsSegment.FindStringSubmatch(text)
	if match == nil {
		return sessionselection.Selection{}, "", false
	}
	return sessionselection.New(match[1], match[2]+match[3]), text[len(match[0]):], true
}

func looksLikeSettingsSegment(line string) bool {
	line = strings.TrimSpace(line)
	return strings.HasPrefix(line, "[model ") || strings.HasPrefix(line, "[effort ")
}
