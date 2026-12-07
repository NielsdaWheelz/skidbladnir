package agentcontrol

import (
	"regexp"
	"strings"
)

// The screen grammars admit literal model/effort phrases for both providers
// for the provider footers. They do not affect terminal classification.
const (
	claudePercent        = `(?:0|[1-9][0-9]?|100)%(?: \([1-9][0-9]{0,2}[hdy] old\))?`
	claudeGeneralWindows = `(?:5h ` + claudePercent + `(?: · 7d ` + claudePercent + `)?|7d ` + claudePercent + `)`
	claudeFableWindow    = `fable ` + claudePercent
)

var (
	codexTerminalFooterPhrase  = regexp.MustCompile(`^(?:[gG][pP][tT]-[A-Za-z0-9]+(?:[.-][A-Za-z0-9]+)*|codex-auto-review|Codex Auto Review) (?:default|minimal|low|medium|high|xhigh|max|ultra|persistent)(?: Fast)?$`)
	claudeTerminalFooterSuffix = regexp.MustCompile(`^ │ ctx (?:(?:0|[1-9][0-9]*)%|--)(?: │ (?:account conflict|` + claudeGeneralWindows + `(?: · ` + claudeFableWindow + `)?|` + claudeFableWindow + `))?$`)
)

func claudeTerminalFooterFields(text string) (phrase string, suffix int, matched bool) {
	fields := strings.Split(text, " │ ")
	if len(fields) != 3 && len(fields) != 4 {
		return "", 0, false
	}
	suffix = len(fields[0]) + len(" │ ") + len(fields[1])
	return fields[1], suffix, claudeTerminalFooterSuffix.MatchString(text[suffix:])
}
