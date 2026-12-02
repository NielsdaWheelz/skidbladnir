package agentcontrol

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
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

// codexReadStatusline returns the one complete model/effort item in F's first row.
func codexReadStatusline(line row, width int) *api.TerminalFooter {
	text := strings.TrimRight(cellText(line.cells), " ")
	items := strings.Split(strings.TrimLeft(text, " "), " · ")
	var footer *api.TerminalFooter
	for index, item := range items {
		if !codexTerminalFooterPhrase.MatchString(item) {
			continue
		}
		// Without a separator, room at the right edge establishes completeness.
		phrase := api.TerminalFooter(item)
		if footer != nil || index == len(items)-1 && len(text) >= width || !phrase.Valid() {
			return nil
		}
		footer = &phrase
	}
	return footer
}

// The managed model/effort phrase sits immediately above the ordinary mode
// row. An earlier candidate or an unparsed opaque row makes it ambiguous.
func claudeReadStatusline(screen *claudeScreen, bottom, mode int) *api.TerminalFooter {
	if mode == bottom+1 {
		return nil
	}
	for r := bottom + 1; r < mode-1; r++ {
		line := screen.lines[r]
		_, _, candidate := claudeTerminalFooterFields(strings.TrimRight(cellText(line.cells), " "))
		if line.presence != rowParsed || candidate {
			return nil
		}
	}
	line := screen.lines[mode-1]
	text := strings.TrimRight(cellText(line.cells), " ")
	phrase, suffix, matched := claudeTerminalFooterFields(text)
	candidate := api.TerminalFooter(phrase)
	// Count every prefix and phrase byte as a cell to bound arbitrary Unicode.
	// The suffix's separators are single-cell glyphs.
	if line.presence != rowParsed || !matched || suffix+utf8.RuneCountInString(text[suffix:]) >= screen.width || !candidate.Valid() {
		return nil
	}
	return &candidate
}

func claudeTerminalFooterFields(text string) (phrase string, suffix int, matched bool) {
	fields := strings.Split(text, " │ ")
	if len(fields) != 3 && len(fields) != 4 {
		return "", 0, false
	}
	suffix = len(fields[0]) + len(" │ ") + len(fields[1])
	return fields[1], suffix, claudeTerminalFooterSuffix.MatchString(text[suffix:])
}
