package agentcontrol

import (
	"regexp"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessionselection"
)

// claudeComposer reads the composer surface (2.3): the input row
// between a top and a bottom rule, the footer below them and the slot row
// above them. Only the first full rule at or above the lowest row is tried, so
// a dead process's frame above a newer surface never anchors it.
func claudeComposer(screen *claudeScreen, last int) (reading, bool) {
	bottom := last
	for ; bottom > last-30; bottom-- {
		line, ok := screen.line(bottom)
		if !ok {
			return reading{}, false
		}
		if screen.ruleRow(line) {
			break
		}
	}
	if bottom == last-30 {
		return reading{}, false
	}
	chevron := bottom - 1
	for {
		line, ok := screen.line(chevron)
		if !ok {
			return reading{}, false
		}
		if !line.blank() && line.col < 2 {
			break
		}
		if chevron == bottom-41 {
			return reading{}, false // more than 40 continuation rows
		}
		chevron--
	}
	// A chevron is `❯` or bash mode's `!` followed by NBSP. A `❯` with a
	// background or an ordinary space is a user prompt in the transcript.
	prompt := screen.lines[chevron]
	if prompt.presence != rowParsed {
		return reading{}, false
	}
	head := prompt.cells[0]
	nbsp := len(prompt.cells) > 1 && prompt.cells[1].text == "\u00a0"
	bash := head.text == "!" && nbsp
	if !bash && !(head.text == "❯" && head.style.bg.kind == colorDefault && (nbsp || len(prompt.cells) == 1)) {
		return reading{}, false
	}
	top := chevron - 1
	topRule, ok := screen.line(top)
	if !ok {
		return reading{}, false
	}
	ordinary := screen.ruleRow(topRule) || screen.banner(topRule)
	if !ordinary && !screen.leftLabel(topRule) {
		return reading{}, false
	}

	layout := "claude.layout.composer"
	footer := claudeReadFooter(screen, bottom, last, bash)
	if footer.kind == claudeFooterVoid {
		// Anything the grammar cannot account for may be drawn over this
		// surface: a dead process's frame, autocomplete, a focused panel.
		read := unknownReading(causeUnrecognized)
		read.rules = []string{layout}
		return read, true
	}
	// Claude draws the usage-limit wait only in its pinned column, between the
	// bottom rule and the statusline, which the footer reads as opaque rows. Its
	// items wrap, so the rows below the bottom rule read as one text.
	waiting := claudeLimitCopy.MatchString(screen.joined(bottom+1, last))

	read := reading{activity: api.ActivityUnknown}
	if ordinary && footer.kind == claudeFooterOrdinary && !footer.viewed {
		read.selection = claudeSelection(screen, bottom, footer.mode)
	}
	var family string
	switch {
	case waiting:
		read.interaction, family = api.InteractionUnknown, "claude.limit.wait"
	case !ordinary:
		read.interaction = api.InteractionUnknown
	case footer.viewed:
		read.interaction, family = "menu", "claude.menu.subagent"
	case footer.kind == claudeFooterHelp:
		read.interaction, family = "menu", "claude.menu.help"
	default:
		read.interaction = api.InteractionNone
	}

	var composerRule string

	switch {
	case read.interaction == "menu":
		read.composer = composerBlocked
	case read.interaction == api.InteractionUnknown:
	case claudeHasInputBand(screen, top):
		composerRule = "claude.composer.band" // a band sets no composer
	case bash:
		read.composer = composerDraft
	default:
		read.composer = claudeInput(screen, chevron, bottom)
	}
	if read.composer != composerUnknown {
		composerRule = "claude.composer." + string(read.composer)
	}

	// Notice (2.8): the latest turn's interruption or error marker.
	var notice string
	if read.notice = claudeNotice(screen, top); read.notice != "" {
		notice = "claude.notice." + string(read.notice)
	}

	read.rules = append(read.rules, layout)
	for _, rule := range [...]string{family, composerRule, notice} {
		if rule != "" {
			read.rules = append(read.rules, rule)
		}
	}
	return read, true
}

// Claude paints the enrolled command directly below the bottom rule and
// before the mode row. Its right-hand path, quotas and indicator may clip.
func claudeSelection(screen *claudeScreen, bottom, mode int) sessionselection.Selection {
	if bottom+1 == mode {
		return sessionselection.Selection{}
	}
	line := screen.lines[bottom+1]
	if line.col != 2 {
		return sessionselection.Selection{}
	}
	selection, suffix, ok := readSettingsSegment(cellText(line.cells[2:]))
	if !ok || !strings.HasPrefix(suffix, settingsSeparator) {
		return sessionselection.Selection{}
	}
	for _, other := range screen.lines[bottom+2 : mode] {
		if other.presence != rowParsed || looksLikeSettingsSegment(other.plain) {
			return sessionselection.Selection{}
		}
	}
	return selection
}

// claudeMargin is the first row above the composer's top margin: past at most
// six notification rows above the top rule at top, then blank rows.
func claudeMargin(screen *claudeScreen, top int) int {
	row := top - 1
	for skipped := 0; skipped < 6; skipped++ {
		line, ok := screen.line(row)
		if !ok || !claudeNotification(line) {
			break
		}
		row--
	}
	for screen.blankAt(row) {
		row--
	}
	return row
}

// Claude uses the same coloured bullet for failures and housekeeping. Only
// known failure copy in the latest styled block can supply an error notice.
var claudeFailureText = regexp.MustCompile(`^(?:API Error(?:$|:| \()|There's an issue with the selected model \(|` +
	`Usage limit reached\b|You've hit your (?:session|5-hour|weekly|Opus|Sonnet|Fable|usage credit|monthly spend) limit\b|` +
	`You're out of usage credits\b|Credit balance is too low\b|Prompt is too long\b|` +
	`Not logged in · |Please run /login · |Invalid API key · |` +
	`Invalid auth token · |OAuth token revoked · |Login expired · |Failed to authenticate[:.])`)

// claudeNotice reads the last transcript block above the composer or turn
// duration row. A later prompt or turn displaces an older marker.
func claudeNotice(screen *claudeScreen, top int) api.Notice {
	row := claudeMargin(screen, top)
	line, ok := screen.line(row)
	if !ok {
		return ""
	}
	if line.col == 2 && strings.HasPrefix(line.plain, "  ⎿  Interrupted") {
		return api.NoticeInterrupted
	}
	if line.col == 0 && strings.HasPrefix(line.plain, "✻ ") && claudeCompletion(line.plain[len("✻ "):]) {
		row--
		for screen.blankAt(row) {
			row--
		}
	}
	end := row
	// Compaction failures hang from the user's prompt. Tool output has the
	// same elbow and may contain the same words.
	for continued := 0; continued < 12; continued++ {
		if line, ok = screen.line(row); !ok || line.col != 5 {
			break
		}
		row--
	}
	if line, ok = screen.line(row); ok && strings.HasPrefix(line.plain, "  ⎿  ") {
		result := screen.joined(row, end)
		manual := strings.HasPrefix(result, "⎿  Error during compaction:")
		auto := strings.HasPrefix(result, "⎿  Prompt is too long · automatic compaction failed:")
		if (!manual && !auto) || line.cells[5].style.fg.kind == colorDefault {
			return ""
		}
		for r := row - 1; ; r-- {
			prompt, found := screen.line(r)
			if !found || len(prompt.cells) == 0 || prompt.cells[0].style.bg.kind == colorDefault {
				return ""
			}
			if prompt.col >= 2 {
				continue // wrapped user input retains its background
			}
			if strings.HasPrefix(prompt.plain, "❯ ") && (auto || prompt.plain == "❯ /compact" || strings.HasPrefix(prompt.plain, "❯ /compact ")) {
				return api.NoticeError
			}
			return ""
		}
	}
	row = end
	// The block's head is the column-0 row above its wrapped continuation rows.
	for continued := 0; continued < 12; continued++ {
		if line, ok = screen.line(row); !ok || line.col != 2 || strings.HasPrefix(line.plain, "  ⎿") {
			break
		}
		row--
	}
	if !ok || line.col != 0 || !strings.HasPrefix(line.plain, "⏺ ") ||
		!claudeFailureText.MatchString(strings.TrimPrefix(screen.joined(row, end), "⏺ ")) {
		return ""
	}
	glyph := line.cells[0].style.fg
	if glyph.kind == colorDefault || slices.ContainsFunc(line.cells[2:], func(cell cell) bool {
		return cell.text != " " && cell.text != "" && cell.style.fg != glyph
	}) {
		return ""
	}
	return api.NoticeError
}

// claudeInput reads the ordinary composer's input row and its continuation
// rows: empty when only a drawn cursor or a dim placeholder follows the
// prompt. Placeholders are known by their dim style, never by their words;
// default-style spaces do not change their visible styling.
func claudeInput(screen *claudeScreen, chevron, bottom int) composer {
	for r := chevron + 1; r < bottom; r++ {
		if !screen.lines[r].blank() {
			return composerDraft
		}
	}
	cells := screen.lines[chevron].cells
	cells = cells[min(2, len(cells)):]
	for len(cells) > 0 && cells[len(cells)-1].text == " " && !cells[len(cells)-1].style.reverse && cells[len(cells)-1].style.bg.kind == colorDefault {
		cells = cells[:len(cells)-1]
	}
	if len(cells) == 0 || len(cells) == 1 && cells[0].text == " " && cells[0].style.reverse {
		return composerEmpty
	}
	if cells[0].style.reverse && cells[0].text != " " {
		cells = cells[1:] // the cursor on the placeholder's first letter
	}
	if len(cells) == 0 {
		return composerDraft // the cursor on a typed character
	}
	for _, cell := range cells {
		if !cell.style.dim && (cell.text != " " || cell.style != (style{})) {
			return composerDraft
		}
	}
	return composerEmpty
}

// claudeCompletion is a turn's duration row: one of claude's fixed past-tense
// verbs, then ` for `.
func claudeCompletion(text string) bool {
	verb, _, found := strings.Cut(text, " for ")
	switch verb {
	case "Baked", "Brewed", "Churned", "Cogitated", "Cooked", "Crunched", "Sautéed", "Worked":
		return found
	}
	return false
}

// claudeLimitCopy is the usage-limit wait's fixed status copy, every default
// wrap-up lead and the default next-line copy (2.3).
var claudeLimitCopy = regexp.MustCompile(`Usage limit reached|Your usage limit has reset|Continuing automatically |Continuing shortly · esc to cancel|Press enter to continue`)

// claudeBandLegend is the legend of an optional prompt drawn above the
// composer that takes a single key typed into it (2.3, digit band):
// the column-2 legends, then the column-0 ones.
var claudeBandLegend = regexp.MustCompile(`^(?:` +
	`  (?:1: Bad|y: Yes|1: Yes, run /web-setup|Enter to (?:send|skip) · Esc to (?:clear|skip))\b|` +
	`\(Optional\) Press \[1\] to tell us (?:what went well|what went wrong|more) · /feedback$|` +
	`1 to review · 2 to send · 0 to dismiss|` +
	`Send without reviewing \(full draft \+ env, no transcript\)\? 2 to send · Esc to back$|` +
	`\S.* 1 to review & retry · Esc to dismiss$|` +
	`Turn off Claude-drafted feedback\? 0 to turn off · Esc to keep$)`)

// A band intercepts composer input. Its legend can sit directly above the
// margin or above a wrapped child block (the elbow at column two).
func claudeHasInputBand(screen *claudeScreen, top int) bool {
	slot := claudeMargin(screen, top)
	for r := slot; r > slot-12; r-- {
		line, ok := screen.line(r)
		if !ok {
			break
		}
		if line.col == 2 && strings.HasPrefix(line.plain, "  ⎿") {
			slot = r - 1
			break
		}
		if line.col < 5 {
			break
		}
	}
	line, ok := screen.line(slot)
	return ok && claudeBandLegend.MatchString(line.plain)
}

type claudeFooterKind uint8

const (
	claudeFooterVoid claudeFooterKind = iota
	claudeFooterOrdinary
	claudeFooterBash
	claudeFooterHelp
)

// claudeFooter is what the rows below the composer's bottom rule account for.
type claudeFooter struct {
	kind   claudeFooterKind
	mode   int  // the mode row of an ordinary footer
	viewed bool // a panel row other than main is viewed
}

var (
	claudePanelMain    = regexp.MustCompile(`^(?:  |❯ )[◯⏺●] main(?: +↑ \d+ more)?$`)
	claudePanelSummary = regexp.MustCompile(`^(?:  |❯ )◯ \d+ idle agents?$`)
	claudePanelMore    = regexp.MustCompile(`^  ↓ \d+ more$`)
	claudePanelAgent   = regexp.MustCompile(`^(?:  |❯ )(?:(?:  )*[├└] )?([◯⏺●]) \S`)
	claudePanelPaused  = regexp.MustCompile(`^(?:  |❯ )⏸ \S`)
)

// claudeReadFooter accounts for the rows below the bottom rule: an ordinary
// footer (opaque statusline rows, the mode row, notification rows, then
// optionally one blank row and the agent panel), bash mode's footer, or the
// help grid. Anything else leaves the surface void.
func claudeReadFooter(screen *claudeScreen, bottom, last int, bash bool) claudeFooter {
	void := claudeFooter{mode: -1}
	if bottom == last {
		return void
	}
	footer := void
	tail := bottom + 1
	first := screen.lines[bottom+1].plain
	switch {
	case bash:
		// Bash can keep the custom statusline above its mode row.
		for tail <= last && screen.lines[tail].plain != "  ! for shell mode" {
			tail++
		}
		if tail > last {
			return void
		}
		footer.kind, tail = claudeFooterBash, tail+1
	case strings.HasPrefix(first, "  ! for shell mode "):
		// The help grid replaces the whole footer.
		for r := bottom + 1; r <= last; r++ {
			if strings.Contains(screen.lines[r].plain, "/ for commands") {
				footer.kind = claudeFooterHelp
				return footer
			}
		}
		return void
	default:
		for r := last; r > bottom && footer.mode < 0; r-- {
			if claudeModeRow.MatchString(screen.lines[r].plain) {
				footer.kind, footer.mode, tail = claudeFooterOrdinary, r, r+1
			}
		}
		if footer.mode < 0 {
			return void
		}
	}
	r := tail
	for r <= last && claudeNotification(screen.lines[r]) {
		r++
	}
	if r > last {
		return footer
	}
	if !screen.lines[r].blank() {
		return void
	}
	gaps := 0
	for p := r + 1; p <= last; p++ {
		plain := screen.lines[p].plain
		if screen.lines[p].blank() {
			// One blank row may stand for the `more` row of a long panel.
			if gaps++; gaps > 1 || p == r+1 {
				return void
			}
			continue
		}
		if claudePanelMain.MatchString(plain) {
			continue
		}
		agent := claudePanelAgent.FindStringSubmatch(plain)
		switch {
		case claudePanelSummary.MatchString(plain), claudePanelMore.MatchString(plain):
		case agent != nil:
			// An agent row, or a workflow row, which shares the agent's `◯`.
			footer.viewed = footer.viewed || agent[1] != "◯"
		case claudePanelPaused.MatchString(plain):
			// A workflow paused on a rate limit: no work claim.
		default:
			return void
		}
	}
	return footer
}

// The mode row anchors the footer. Hints and task labels after the mode may
// change or be clipped to the terminal width.
var claudeModeRow = regexp.MustCompile(`^  (?:-- (?:INSERT|VISUAL|VISUAL LINE) -- )?(?:⏸|⏵⏵) (?:manual mode|plan mode|accept edits|auto mode|bypass permissions|don't ask) on(?:$| \(| ·|  )`)
