package agentcontrol

import (
	"regexp"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// codexElapsed is the status row's elapsed time (fmt_elapsed_compact).
const codexElapsed = `\d+s|\d+m \d\ds|\d+h \d\dm \d\ds`

// A completion clock may include a calendar date.
const codexClockPattern = `((Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec) \d{1,2}(, \d{4})? at )?\d{1,2}:\d\d`

var (
	codexRed     = color{kind: colorPalette, value: 1}
	codexMagenta = color{kind: colorPalette, value: 5}
	codexCyan    = color{kind: colorPalette, value: 6}

	codexDuration = regexp.MustCompile(`^(` + codexElapsed + `)`)
	// codexCutGroup is what the status row's truncation, which cuts after any
	// cell, can leave of its paren group before the `…`: a proper prefix of
	// `D • K to interrupt)` or of `D)`, that is part of D, or D followed by
	// nothing, a space, `)` or ` •` and the rest.
	codexCutGroup = regexp.MustCompile(`^(\d*|\d+m( \d{0,2})?|\d+h( \d{0,2}| \d\dm( \d{0,2})?)?|(` + codexElapsed + `)( |\)| •.*)?)$`)
	// codexClock starts a completion separator without its `Worked for` part:
	// an optional date, then the 12- or 24-hour clock time.
	codexClock = regexp.MustCompile(`^` + codexClockPattern)
	// A fullscreen turn disclosure starts with a complete duration or clock.
	codexCompletion = regexp.MustCompile(`^(Worked for (<1s|(\d+h )?(\d+m )?\d+s)|` + codexClockPattern + `( [AP]M)?)$`)
	// codexImageLabels is a row of attached-image labels.
	codexImageLabels = regexp.MustCompile(`^\[Image #\d+\]( \[Image #\d+\])*$`)
	// codexQuestionCount is the collapsed async questions' bold count.
	codexQuestionCount = regexp.MustCompile(`^\d+ questions?$`)
	// codexOptionCount is the question footers' keyless option count.
	codexOptionCount = regexp.MustCompile(`^option \d+/\d+\b`)
	// codexOption is a numbered form option read from column 4; its label ends
	// at the double space before a description.
	codexOption = regexp.MustCompile(`^\d+\. (\S+(?: \S+)*)`)
	// codexResumeRule is the resume picker's rule with its progress label.
	codexResumeRule = regexp.MustCompile(`^─+ (\d+ ?/ ?\d+…? · )?\d+% ─$`)
)

// detectCodex follows sections 2–4 of the archived codex 0.159.2 screen grammar
// (git show d1733a890:docs/terminal-observation-codex.md). E (end) is the last
// non-blank row; every surface is anchored on it and tried in the grammar's
// order, and the first that matches decides. Rows are pane rows, so a read
// above the bottom region continues into the top region by index. A row that
// was not parsed stops a read. A dropped row is missing evidence: a rule that
// needs it falls through or, where the grammar says so, reads clipped. An
// unparseable row is present but unrecognized: it matches no rule and leaves
// what it would decide unknown, never clipped.
func detectCodex(parsed screen) reading {
	end := len(parsed.rows) - 1
	for end >= 0 && parsed.rows[end].blank() {
		end--
	}
	switch {
	case end < 0:
		return unknownReading(causeUnrecognized)
	case parsed.rows[end].presence == rowAbsent:
		// The screen continues into a dropped row (2.0 step 1).
		return unknownReading(causeClipped)
	case parsed.rows[end].presence == rowUnparseable:
		// Every surface anchors on E, which no rule recognizes.
		return unknownReading(causeUnrecognized)
	}
	// 2.0 step 4: the surfaces in the grammar's order; the first match wins.
	for _, surface := range [...]func(screen, int) (reading, bool){codexPress, codexForm, codexAsyncEditor,
		codexResume, codexPager, codexWarnings, codexPicker, codexComposer} {
		if read, ok := surface(parsed, end); ok {
			return read
		}
	}
	return unknownReading(causeUnrecognized)
}

// codexOverlay is the reading of a surface that hides the composer: activity
// starts unknown and nothing is carried forward (2.0 step 5).
func codexOverlay(interaction api.Interaction, rules ...string) reading {
	return reading{activity: api.ActivityUnknown, interaction: interaction, composer: composerBlocked, rules: rules}
}

// codexPress reads approval, legacy confirmation and login footers (2.3, 2.8).
// The first two can wrap. Login occupies one row below a cyan selection.
func codexPress(screen screen, end int) (reading, bool) {
	if !codexIndented(screen.rows[end]) {
		return reading{}, false
	}
	first := end
	for !strings.HasPrefix(cellText(codexCells(screen.rows[first], 2)), "Press ") {
		first--
		if first < 0 || !codexIndented(screen.rows[first]) || screen.rows[first].blank() {
			return reading{}, false
		}
	}
	// Join the wrapped rows with the space the wrap removed. It is bold only
	// inside a key, a chord broken at its own space.
	var cells []cell
	for index := first; index <= end; index++ {
		next := codexCells(screen.rows[index], 2)
		if len(cells) > 0 {
			cells = append(cells, cell{text: " ", style: style{bold: cells[len(cells)-1].style.bold && next[0].style.bold}})
		}
		cells = append(cells, next...)
	}
	// Press K <label>[ or K <label>]*: keys are bold (user verification dims
	// them too); the text is all dim, or all plain in the legacy confirm.
	runs := codexRuns(cells)
	if len(runs) < 3 || len(runs)%2 == 0 || runs[0].text != "Press " {
		return reading{}, false
	}
	dim, plain := runs[0].dim, runs[0].plain
	var labels []string
	for index := 2; index < len(runs); index += 2 {
		label, joined := runs[index].text, true
		if index+1 < len(runs) {
			label, joined = strings.CutSuffix(label, " or ")
		}
		label, spaced := strings.CutPrefix(label, " ")
		if !joined || !spaced {
			return reading{}, false
		}
		labels = append(labels, label)
		dim, plain = dim && runs[index].dim, plain && runs[index].plain
	}
	switch last := labels[len(labels)-1]; {
	case dim && (last == "to cancel" || last == "to open thread"):
		if _, found := codexOptionScan(screen, first-1); !found {
			return reading{}, false
		}
		return codexOverlay(api.InteractionPermission, "codex.permission.overlay"), true
	case plain && slices.Equal(labels, []string{"to confirm", "to go back"}):
		return codexOverlay(api.InteractionQuestion, "codex.question.legacy_confirm"), true
	case first == end && dim && len(labels) == 1 && last == "to continue" && runs[1].bold && runs[1].plain:
		selected := end - 1
		for selected >= 0 && (screen.rows[selected].blank() || codexIndented(screen.rows[selected])) {
			selected--
		}
		marker := codexRow(screen, selected)
		if marker.presence == rowParsed && marker.cell(0).text == ">" && marker.cell(0).style.dim &&
			marker.cell(0).style.fg == codexCyan && marker.cell(1).text == " " {
			return codexOverlay("setup", "codex.setup.login"), true
		}
	}
	return reading{}, false
}

// codexForm is rules 2 and 3, the ` | ` footers of the legacy
// request_user_input view and the mcp form (2.4). Both lead their first row
// with the option count when the options do not fit, and each can lose hints
// to the footer height or the right edge. The legacy view is told first, by a
// hint only it renders or by a footer of the count alone; the mcp form then by
// a submit hint, or by the count and a hint only it renders when the count,
// prefixed without rewrapping, clipped the submit hint.
func codexForm(screen screen, end int) (reading, bool) {
	first, counted, labels := codexHints(screen, end, " | ")
	if first < 0 {
		return reading{}, false
	}
	has := func(members ...string) bool {
		return slices.ContainsFunc(labels, func(label string) bool { return slices.Contains(members, label) })
	}
	// The `…` members are notes hints wider than the footer, cut at a word
	// boundary after their distinguishing words; the mcp form never adds `…`.
	// A lone count is a one-row footer that could not also hold the next hint;
	// the mcp form draws its count on its submit row.
	legacy := has(" to add notes", " or esc to clear notes", " to navigate questions", " change question", " to interrupt",
		" to add…", " or esc…", " or esc to…", " or esc to clear…") || counted && len(labels) == 0
	mcp := has(" to submit", " to submit all", " to submit answer") ||
		counted && has(" to cancel", " to navigate fields", " change field")
	fields := has(" to submit all", " to submit answer", " to navigate fields", " change field")
	switch {
	case legacy:
		return codexOverlay(api.InteractionQuestion, "codex.question.legacy"), true
	case mcp && !fields && codexApprovalActions(screen, first-1):
		return codexOverlay(api.InteractionPermission, "codex.permission.mcp_approval"), true
	case mcp:
		return codexOverlay("input", "codex.input.mcp_form"), true
	default:
		return reading{}, false
	}
}

// codexApprovalActions reports an mcp form in approval-action mode: the
// option block above the footer holds numbered options, all approval actions.
// A row that was not parsed could hold another option, so it fails the test.
func codexApprovalActions(screen screen, start int) bool {
	index := start
	for index >= 0 && screen.rows[index].blank() {
		index--
	}
	options := 0
	for ; index >= 0 && !screen.rows[index].blank(); index-- {
		row := screen.rows[index]
		if row.presence != rowParsed {
			return false
		}
		marker := row.cell(2).text + row.cell(3).text
		match := codexOption.FindStringSubmatch(cellText(codexCells(row, 4)))
		if !codexIndented(row) || marker != "› " && marker != "  " || match == nil {
			continue
		}
		switch match[1] {
		case "Allow", "Allow for this session", "Always allow", "Deny", "Cancel":
			options++
		default:
			return false
		}
	}
	return options > 0
}

// codexAsyncEditor is rule 4, the expanded async questions editor (2.5). It
// replaces the composer and status line; the status row stays above it.
func codexAsyncEditor(screen screen, end int) (reading, bool) {
	first, _, labels := codexHints(screen, end, "   ")
	if first < 0 || !slices.Contains(labels, " submit") || !slices.Contains(labels, " skip") {
		return reading{}, false
	}
	read := codexOverlay(api.InteractionQuestion, "codex.question.async_editor")
	switch scan := codexScan(screen, first-1); {
	case scan.status:
		read.activity = api.ActivityWorking
		read.rules = append(read.rules, "codex.activity.status_row")
	case scan.ending == codexUnproven:
		read.activityCause = causeClipped
	}
	return read, true
}

// codexHints reads a question footer (2.4, 2.5): the run of hint rows ending
// at E, each indented and starting at column 2 with a key or with the option
// count, which can lead a wrapped row. The selected option and the notes row
// start there with a bold `›`, which no key label is, and can sit right above
// the footer. It returns the first row, whether that row leads with the count,
// and the labels of the keyed members joined by separator; first is -1 when
// there is no hint row or a member is neither keyed nor the count.
func codexHints(screen screen, end int, separator string) (first int, counted bool, labels []string) {
	hintRow := func(row row) bool {
		cells := codexCells(row, 2)
		return codexIndented(row) && len(cells) > 0 && cells[0].text != " " && cells[0].text != "›" &&
			(codexKey(cells) > 0 || codexOptionTip(cells) > 0)
	}
	first = end + 1
	for first > 0 && hintRow(screen.rows[first-1]) {
		first--
	}
	if first > end {
		return -1, false, nil
	}
	for index := first; index <= end; index++ {
		for _, member := range codexSplit(codexCells(screen.rows[index], 2), separator) {
			switch key := codexKey(member); {
			case key > 0:
				labels = append(labels, cellText(member[key:]))
			case len(member) > 0 && codexOptionTip(member) == len(member):
				// The count, shown when the options do not fit.
			default:
				return -1, false, nil
			}
		}
	}
	return first, codexOptionTip(codexCells(screen.rows[first], 2)) > 0, labels
}

// codexOptionTip is the width of the dim `option N/M` count leading cells, or
// 0.
func codexOptionTip(cells []cell) int {
	tip := len(codexOptionCount.FindString(cellText(cells))) // ASCII: one cell per byte
	if tip == 0 || !codexDim(cells[:tip]) {
		return 0
	}
	return tip
}

// codexResume is rule 5, the resume picker (2.7): a dim rule with its progress
// label over one or two footer rows whose first hint resumes.
func codexResume(screen screen, end int) (reading, bool) {
	ruleRow := end - 1
	if !codexResumeRuleRow(codexRow(screen, ruleRow)) {
		ruleRow = end - 2
		if !codexResumeRuleRow(codexRow(screen, ruleRow)) {
			return reading{}, false
		}
	}
	footer := screen.rows[ruleRow+1]
	if footer.presence != rowParsed || footer.cell(0).text != " " {
		return reading{}, false
	}
	first := codexSplit(codexCells(footer, 1), "   ")[0]
	key := codexKey(first)
	switch label := cellText(first[key:]); {
	case key > 0 && (label == " resume" || label == " fork" || label == " restore"):
		return codexOverlay("menu", "codex.menu.resume"), true
	default:
		return reading{}, false
	}
}

func codexResumeRuleRow(row row) bool {
	return row.presence == rowParsed && row.cell(0).text == "─" && row.cell(0).style.dim &&
		codexResumeRule.MatchString(cellText(codexCells(row, 0)))
}

// codexPager is rule 6, the fullscreen pager (2.7). Its header is pane row 0,
// which a clipped bottom region drops while the top region always keeps it.
func codexPager(screen screen, end int) (reading, bool) {
	if !codexPagerHint(screen.rows[end], " close") || !codexPagerHint(codexRow(screen, end-1), " to scroll") {
		return reading{}, false
	}
	header := screen.rows[0]
	if header.presence == rowAbsent {
		read := codexOverlay(api.InteractionUnknown)
		read.interactionCause = causeClipped
		return read, true
	}
	// The dim `/ <title>` header over a `/ / /` fill; an unparseable header
	// has no cells, so it is no title.
	title, isPager := strings.CutPrefix(cellText(codexCells(header, 0)), "/ ")
	if !isPager || !header.cell(0).style.dim {
		return codexOverlay(api.InteractionUnknown), true
	}
	switch strings.TrimRight(title, "/ ") {
	case "E X E C", "P A T C H", "P E R M I S S I O N S", "E L I C I T A T I O N", "U S E R  V E R I F I C A T I O N":
		return codexOverlay(api.InteractionPermission, "codex.permission.details_pager"), true
	case "What we detected":
		return codexOverlay("confirmation", "codex.confirmation.details_pager"), true
	default:
		return codexOverlay("menu", "codex.menu.pager"), true
	}
}

// codexPagerHint is a pager footer row: a space, a key at column 1, then a dim
// label.
func codexPagerHint(row row, label string) bool {
	if row.presence != rowParsed || row.cell(0).text != " " {
		return false
	}
	runs := codexRuns(codexCells(row, 1))
	return len(runs) >= 2 && runs[0].bold && runs[0].plain && runs[1].dim &&
		(runs[1].text == label || strings.HasPrefix(runs[1].text, label+" · "))
}

// codexWarnings is rule 7, the warnings view (2.7).
func codexWarnings(screen screen, end int) (reading, bool) {
	if !codexIndented(screen.rows[end]) {
		return reading{}, false
	}
	var labels []string
	for _, member := range codexSplit(codexCells(screen.rows[end], 2), " · ") {
		key := codexKey(member)
		if key == 0 {
			break
		}
		labels = append(labels, cellText(member[key:]))
	}
	if len(labels) < 2 || labels[0] != " keep & next" || labels[1] != " dismiss & close" {
		return reading{}, false
	}
	return codexOverlay("menu", "codex.menu.warnings"), true
}

// codexPicker is rule 9 (2.6): an option scan from E finds the selected row,
// and the nearest bold title above it decides the value.
func codexPicker(screen screen, end int) (reading, bool) {
	selected, found := codexOptionScan(screen, end)
	if !found {
		return reading{}, false
	}
	footered := codexKeyHintFooter(screen.rows[end])
	// Title lookup: a column-0 row or pane row 0 ends it without a title.
	title := ""
	for index := selected - 1; index >= 0; index-- {
		row := screen.rows[index]
		if row.presence != rowParsed {
			// The row could have decided setup or confirmation, so this partial
			// match is final, as rule 6's is (2.0 step 4). Only a dropped row is
			// clipped.
			read := unknownReading(causeUnrecognized)
			if row.presence == rowAbsent {
				read.interactionCause = causeClipped
			}
			if footered {
				read.composer = composerBlocked
			}
			return read, true
		}
		if row.blank() || codexScrollIndicator(row) {
			continue
		}
		if row.cell(0).text != " " {
			break
		}
		if head := row.cell(2); codexIndented(row) && head.text != " " && head.style.bold && !head.style.dim {
			title = cellText(codexCells(row, 2))
			break
		}
	}
	titled := func(prefixes ...string) bool {
		return slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(title, prefix) })
	}
	if !footered {
		if titled("Background server has incompatible feature settings", "Cannot use the background server") {
			return codexOverlay("setup", "codex.setup.daemon_recovery"), true
		}
		// Precaution, safety buffering, usage progress and reserve fall
		// through; the composer rule rejects their selected row.
		return reading{}, false
	}
	switch {
	case titled("Implement this plan?"):
		return codexOverlay("confirmation", "codex.confirmation.plan"), true
	case titled("Approaching rate limits", "Resume paused goal?", "Usage limit reached", "You've reached your workspace credit limit"):
		return codexOverlay("confirmation", "codex.confirmation.provider_picker"), true
	case titled("Folder access"):
		return codexOverlay("setup", "codex.setup.trust"), true
	case titled("Update available"):
		return codexOverlay("setup", "codex.setup.update"), true
	case titled("Codex just got an upgrade"):
		return codexOverlay("setup", "codex.setup.migration"), true
	case titled("Hooks need review"):
		return codexOverlay("setup", "codex.setup.hooks_review"), true
	default:
		return codexOverlay("menu", "codex.menu.picker"), true
	}
}

// codexKeyHintFooter is a picker footer: a key at column 2, a dim label
// starting with a space, then only keys and dim text. Composer hint rows fail
// because their labels are plain or coloured, never dim.
func codexKeyHintFooter(row row) bool {
	if !codexIndented(row) {
		return false
	}
	runs := codexRuns(codexCells(row, 2))
	if len(runs) < 2 || !runs[0].bold || !strings.HasPrefix(runs[1].text, " ") {
		return false
	}
	return !slices.ContainsFunc(runs, func(run codexRun) bool { return run.bold && !run.plain || !run.bold && !run.dim })
}

// codexOptionScan walks up from start over blank, indented and scroll
// indicator rows; the first other row must be a picker's selected row.
func codexOptionScan(screen screen, start int) (int, bool) {
	for index := start; index >= 0; index-- {
		row := screen.rows[index]
		if row.presence != rowParsed {
			return 0, false
		}
		if row.blank() || codexIndented(row) || codexScrollIndicator(row) {
			continue
		}
		// The glyph and column 2 agree on reverse: selection is bold+reverse
		// over the row, or bold on a highlight colour when the terminal
		// background is known.
		glyph, label := row.cell(0), row.cell(2)
		return index, glyph.text == "›" && glyph.style.bold && !glyph.style.dim && label.style.bold && glyph.style.reverse == label.style.reverse
	}
	return 0, false
}

func codexScrollIndicator(row row) bool {
	return (row.cell(0).text == "↑" || row.cell(0).text == "↓") && len(codexCells(row, 1)) == 0
}

// codexBand is what codexComposer reads from the composer band it anchors:
// SL and the qualifications the composer (4), interaction (2.1) and activity
// (3) rules read.
type codexBand struct {
	statusLine   int    // SL, or -1
	bang         bool   // the glyph is `!`
	enabled      bool   // the glyph is bold, not dim
	disabled     bool   // the glyph is a dim `›`, not bold
	dimmed       bool   // the composer is dimmed under a transcript footer
	typed        bool   // a non-dim glyph from column 2 of C or its continuation rows
	images       bool   // remote image rows sit above C
	run          string // the dim placeholder run at column 2
	clean        bool   // the placeholder run and the glyph are the band's only glyphs
	main         bool   // the main placeholder shows
	side         bool   // the side conversation's placeholder shows
	editor       bool   // the hint row is the external editor's
	disconnected bool   // the hint row is the disconnect hint
	state        codexRunState
}

// codexComposer is rule 10, the composer surface: it anchors the band, then
// reads the composer (4), the interaction (2.1), the activity (3) and the
// notice (2.9) from it.
func codexComposer(screen screen, end int) (reading, bool) {
	// Below the composer the status line and hints can wrap.
	// Codex can draw a horizontal border in each padding row when the
	// terminal background is unknown. Match the two borders as a pair.
	footerFirst := end
	for footerFirst > 0 {
		line := screen.rows[footerFirst-1]
		if line.presence != rowParsed || line.blank() || codexBorder(line, screen.width) {
			break
		}
		footerFirst--
	}
	padding := footerFirst - 1
	switch {
	case padding < 0:
		return reading{}, false
	case screen.rows[padding].presence == rowAbsent:
		return unknownReading(causeClipped), true
	case screen.rows[padding].presence == rowUnparseable:
		return reading{}, false
	}
	bordered := !screen.rows[padding].blank()
	if bordered && slices.ContainsFunc(screen.rows[footerFirst:end+1], func(line row) bool { return !codexIndented(line) }) {
		return reading{}, false
	}
	inputRow := padding - 1
	for inputRow >= 0 && (screen.rows[inputRow].blank() || codexIndented(screen.rows[inputRow])) {
		inputRow--
	}
	switch {
	case inputRow < 0 || screen.rows[inputRow].presence == rowUnparseable:
		return reading{}, false
	case screen.rows[inputRow].presence == rowAbsent:
		return unknownReading(causeClipped), true
	}
	input := screen.rows[inputRow]
	if input.cell(0).text == " " {
		return reading{}, false
	}
	// C is row-local: its glyph is enabled, disabled or dimmed, and no later
	// cell is bold unless also reverse (history-search highlights).
	glyph := input.cell(0)
	band := codexBand{bang: glyph.text == "!"}
	allDim := true
	for _, row := range screen.rows[inputRow:padding] {
		for column, cell := range row.cells {
			if column > 0 && cell.text != " " && !cell.style.dim {
				allDim, band.typed = false, band.typed || column >= 2
			}
		}
	}
	marked := glyph.text == "›" || glyph.text == "»" || glyph.text == "!"
	band.enabled = marked && glyph.style.bold && !glyph.style.dim
	band.disabled = glyph.text == "›" && glyph.style.dim && !glyph.style.bold
	band.dimmed = marked && glyph.style.bold && glyph.style.dim && allDim
	if glyph.style.reverse || !band.enabled && !band.disabled && !band.dimmed ||
		slices.ContainsFunc(input.cells[1:], func(cell cell) bool { return cell.style.bold && !cell.style.reverse }) {
		return reading{}, false
	}

	// SL and the hint row: multiple footer rows are SL then the hint row;
	// one row is SL only when it starts with a run-state word.
	band.statusLine, band.state = footerFirst, codexReadRunState(screen.rows[footerFirst])
	hint := end
	if footerFirst == end {
		if band.state == codexNoRunState {
			band.statusLine = -1
		} else {
			hint = -1
		}
	}
	// The hint-row overrides (3 step 1): the disconnect hint `K quit` and the
	// external editor's constant, each optionally followed by right context.
	if hint >= 0 && codexIndented(screen.rows[hint]) {
		cells := codexCells(screen.rows[hint], 2)
		key := codexKey(cells)
		quit := codexToken(cells, key, " quit")
		band.disconnected = key > 0 && quit >= 0 &&
			!slices.ContainsFunc(cells[key:quit], func(cell cell) bool { return cell.style.dim || cell.style.bold })
		band.editor = cellText(cells[:key]) == "Save and close external editor to continue." && (key == len(cells) || cells[key].text == " ")
	}

	// The band: the top padding C-1, C, its continuation rows and B; remote
	// image rows add themselves and one more padding row above them. The
	// transcript scan starts above the band.
	start := inputRow - 2
	for codexImageRow(codexRow(screen, start)) {
		start--
	}
	band.images = start < inputRow-2
	if band.images {
		start-- // the padding row above the image rows
	}
	top := codexRow(screen, start+1)
	if bordered && !slices.Equal(top.cells, screen.rows[padding].cells) {
		if top.presence == rowAbsent {
			return unknownReading(causeClipped), true
		}
		return reading{}, false
	}
	// The placeholder is the dim run at column 2; the band is clean when it and
	// the glyph are its only glyphs.
	after := 2
	if input.cell(2).text != " " {
		for after < len(input.cells) && input.cells[after].style.dim {
			after++
		}
		band.run = strings.TrimRight(cellText(input.cells[2:after]), " ")
	}
	band.clean = band.run != "" && input.cell(1).text == " " && len(codexCells(input, after)) == 0 && !band.images &&
		(bordered || top.blank()) && !slices.ContainsFunc(screen.rows[inputRow+1:padding], func(row row) bool { return !row.blank() })
	showing := func(placeholder string) bool {
		// A narrow pane clips the placeholder at its right edge.
		return band.clean && (band.run == placeholder || len(band.run) >= 5 && len(band.run) < len(placeholder) &&
			strings.HasPrefix(placeholder, band.run) && 2+len(band.run)-1 >= screen.width-4)
	}
	band.main, band.side = showing("Ask Codex to do anything"), showing("Ask a follow-up question")

	read := reading{composer: codexComposerState(band)}
	if band.side {
		read.rules = append(read.rules, "codex.scope.side")
	}
	if band.editor {
		read.rules = append(read.rules, "codex.composer.external_editor")
	}
	scan := codexScan(screen, start)
	var rule string
	if read.interaction, rule = codexInteraction(scan, band); rule != "" {
		read.rules = append(read.rules, rule)
	}
	var rules []string
	read.activity, read.activityCause, rules = codexActivity(scan, band, screen)
	read.rules = append(read.rules, rules...)
	// A notice cell that ends the transcript is the latest turn's interruption
	// or error; older cells sit above a later stop.
	if scan.ending == codexSettled {
		if read.notice = codexNotice(screen.rows[scan.stop]); read.notice != "" {
			read.rules = append(read.rules, "codex.notice."+string(read.notice))
		}
	}
	return read, true
}

func codexBorder(line row, width int) bool {
	return len(line.cells) == width && width > 0 && line.cells[0].text == "─" &&
		!slices.ContainsFunc(line.cells, func(c cell) bool { return c != line.cells[0] })
}

// codexComposerState is the composer (4): first match wins.
func codexComposerState(band codexBand) composer {
	switch {
	case band.disabled || band.dimmed || band.side || band.editor:
		return composerBlocked
	case band.images || band.bang:
		return composerDraft
	case band.run != "" && !band.clean:
		return composerUnknown // sparkle or ignition painted the band
	case band.typed:
		return composerDraft
	case band.enabled && band.main:
		return composerEmpty
	default:
		return composerUnknown
	}
}

// codexInteraction is the interaction (2.1) the elements between the
// transcript's stop and the band show, and its rule, if any.
func codexInteraction(scan codexTranscript, band codexBand) (api.Interaction, string) {
	switch {
	case scan.otherThread:
		return api.InteractionPermission, "codex.permission.other_thread"
	case scan.questions:
		return api.InteractionQuestion, "codex.question.async_collapsed"
	case scan.banner:
		return "confirmation", "codex.confirmation.inline_banner"
	case band.dimmed:
		return "menu", "codex.menu.transcript_footer"
	case scan.information:
		return api.InteractionUnknown, ""
	default:
		return api.InteractionNone, "codex.interaction.none"
	}
}

// codexActivity is the activity (3): the hint-row override, the status row,
// then a run-state word when SL carries one. Idle comes from the screen itself
// (step 4): codex hides the status row while it streams a final answer, so only
// a settled transcript under a qualified band proves no turn is running. Its
// rules are the status row's, the deciding one's and the run state's, in that
// order.
func codexActivity(scan codexTranscript, band codexBand, screen screen) (activity api.Activity, cause unknownCause, rules []string) {
	if scan.status {
		rules = append(rules, "codex.activity.status_row")
	}
	activity = api.ActivityUnknown
	switch state := band.state; {
	case band.disconnected:
		rules = append(rules, "codex.activity.disconnected")
		if scan.status || state != codexNoRunState {
			cause = causeConflict
		}
	case scan.status && state == codexReady:
		cause = causeConflict
	case scan.status || state == codexWorking:
		activity = api.ActivityWorking
	case state == codexStarting:
		activity = "starting"
	case !band.enabled && !band.dimmed || !band.main || band.editor:
		// No idle without the composer qualifications (3 step 4.1, 4.2).
	case band.statusLine >= 0 && codexGoalActive(screen.rows[band.statusLine]):
		cause = causeConflict
		rules = append(rules, "codex.activity.goal_active")
	case scan.ending == codexOpen:
		// A prompt ends the transcript with no status row: the submit window,
		// a final answer streaming, or a turn that ended without a terminator.
		rules = append(rules, "codex.activity.prompt_pending")
		if state == codexReady {
			cause = causeConflict
		}
	case scan.ending == codexUnproven:
		cause = causeClipped
	case scan.ending == codexUnreadable:
		// An unparseable row hides the transcript's end: unknown, not clipped.
	case scan.ending == codexSettled:
		activity = api.ActivityIdle
		rules = append(rules, "codex.activity.idle")
	}
	if band.state != codexNoRunState {
		rules = append(rules, "codex.run_state."+string(band.state))
	}
	return activity, cause, rules
}

// codexRunState is SL's run-state word (3), named as its rule suffix. Working,
// Thinking and Waiting all mean a running turn: SL refreshes lazily, so they
// lag one another.
type codexRunState string

const (
	codexNoRunState codexRunState = "" // no SL, or its first item is not a run-state word
	codexStarting   codexRunState = "starting"
	codexReady      codexRunState = "ready"
	codexWorking    codexRunState = "working"
)

// codexReadRunState reads SL's first item: items are ` · `-separated, and a
// right-aligned indicator follows a wider gap.
func codexReadRunState(row row) codexRunState {
	if !codexIndented(row) {
		return codexNoRunState
	}
	word, _, _ := strings.Cut(cellText(codexCells(row, 2)), " · ")
	word, _, _ = strings.Cut(word, "  ")
	switch word {
	case "Starting":
		return codexStarting
	case "Ready":
		return codexReady
	case "Working", "Thinking", "Waiting":
		return codexWorking
	default:
		return codexNoRunState
	}
}

// codexGoalActive finds the magenta `Pursuing goal` or `Pursuing goal (…)`
// indicator on SL, wherever IDE context or truncated items leave it; other
// goal states are not the indicator.
func codexGoalActive(row row) bool {
	for column := range row.cells {
		if next := codexToken(row.cells, column, "Pursuing goal"); next >= 0 &&
			!slices.ContainsFunc(row.cells[column:next], func(cell cell) bool { return cell.style.fg != codexMagenta }) {
			return true
		}
	}
	return false
}

// codexEnding is how the transcript ends, as the upward scan finds it.
type codexEnding uint8

const (
	codexSettled    codexEnding = iota // a terminator ends it
	codexOpen                          // a prompt ends it: a submitted turn has not started
	codexUnproven                      // no stop before pane row 0 or a dropped row
	codexUnreadable                    // an unparseable row, which could be the stop
)

// codexTranscript is what the upward transcript scan found: how the
// transcript ends and where, and the bottom-pane elements it passed over on
// the way. stop is -1 when no stop was found.
type codexTranscript struct {
	ending      codexEnding
	stop        int
	status      bool // a status row
	otherThread bool // `! Approval needed in …`
	questions   bool // collapsed async questions
	banner      bool // an inline banner's `Press a number to choose` hint
	information bool
}

// codexScan is the transcript scan (2.2): from start upward, the first stop
// (a prompt or a terminator) classifies the transcript's end. Every other row
// is passed over, never skipped by its text. A row that was not parsed could
// be the stop, so it ends the scan: unproven when dropped, unreadable when
// unparseable.
func codexScan(screen screen, start int) codexTranscript {
	scan := codexTranscript{ending: codexUnproven, stop: -1}
	for index := start; index >= 0; index-- {
		row := screen.rows[index]
		if row.presence != rowParsed {
			if row.presence == rowUnparseable {
				scan.ending = codexUnreadable
			}
			return scan
		}
		switch {
		case codexPrompt(row):
			scan.ending, scan.stop = codexOpen, index
			return scan
		case codexTerminator(row):
			scan.ending, scan.stop = codexSettled, index
			return scan
		}
		scan.status = scan.status || codexStatusRow(row)
		if !codexIndented(row) {
			continue
		}
		label := codexCells(row, 2)
		text := cellText(label)
		switch {
		case strings.HasPrefix(text, "! Approval needed") && label[0].style.bold && label[0].style.fg == codexRed:
			scan.otherThread = true
		case strings.HasPrefix(text, "? ") && label[0].style.dim &&
			codexQuestionCount.MatchString(cellText(label[2:2+codexKey(label[2:])])):
			scan.questions = true
		case codexDim(label) && strings.HasPrefix(text, "Press a number to choose"):
			if _, found := codexOptionScan(screen, index-1); found {
				scan.banner = true
			}
		case codexDim(label) && strings.HasPrefix(text, "esc to dismiss"):
			scan.information = true
		}
	}
	return scan
}

// codexPrompt is a prompt stop: a user row (`› ` bold+dim, or red+bold when
// spoken; the sticky prompt header renders the same), or the image-label row
// of an image-only prompt.
func codexPrompt(row row) bool {
	glyph := row.cell(0)
	return glyph.text == "›" && glyph.style.bold && !glyph.style.reverse && (glyph.style.dim || glyph.style.fg == codexRed) &&
		row.cell(1).text == " " || codexImageRow(row)
}

// codexTerminator is a terminator stop: a completion separator, a notice
// cell (`■`: interruption, goal budget, error) or the session header.
func codexTerminator(row row) bool {
	if row.cell(0).text == "■" {
		return true
	}
	cells := codexCells(row, 2)
	// In the fullscreen transcript, a disclosure triangle precedes a
	// completed turn's duration or clock at the same column as the inline label.
	if (row.cell(0).text == "▸" || row.cell(0).text == "▾") && row.cell(1).text == " " && codexDim(row.cells) {
		label, _, _ := strings.Cut(cellText(cells), " • ")
		return codexCompletion.MatchString(label)
	}
	if !codexIndented(row) || len(cells) == 0 || cells[0].text == " " {
		return false
	}
	text := cellText(cells)
	name := codexSpells(cells, 3, "OpenAI Codex")
	return codexDim(row.cells) && (strings.HasPrefix(text, "Worked for ") || codexClock.MatchString(text)) ||
		strings.HasPrefix(text, ">_ ") && name >= 0 && !slices.ContainsFunc(cells[3:name], func(cell cell) bool { return !cell.style.bold })
}

// codexNotice is the notice a terminator stop shows (2.9): codex draws an
// error cell's `■` red and the interruption cell's in the default colour.
// Other notice cells, such as the goal budget, are no notice (zero).
func codexNotice(row row) api.Notice {
	glyph := row.cell(0)
	switch {
	case glyph.text != "■":
		return ""
	case glyph.style.fg == codexRed:
		return api.NoticeError
	case strings.HasPrefix(cellText(row.cells), "■ Conversation interrupted"):
		return api.NoticeInterrupted
	}
	return ""
}

// codexImageRow is a row of `[Image #N]` labels at column 2, coloured and not
// dim: an image-only prompt in the transcript, or remote images in the band.
func codexImageRow(row row) bool {
	cells := codexCells(row, 2)
	return codexIndented(row) && codexImageLabels.MatchString(cellText(cells)) &&
		!slices.ContainsFunc(cells, func(cell cell) bool {
			return cell.text != " " && (cell.style.fg.kind == colorDefault || cell.style.dim)
		})
}

// codexStatusRow is the status row (2.2): a header from column 0 (with or
// without the activity glyph), a space, then the dim elapsed group in full
// `(D • K to interrupt)`, hintless `(D)` or cut before a final `…`,
// optionally followed by dim ` · ` details.
func codexStatusRow(row row) bool {
	cells := codexCells(row, 0)
	// History cells, the hook row and the reduced-motion static bullet start
	// with a dim `• `; the status glyph never does.
	if len(cells) == 0 || cells[0].text == " " || cells[0].text == "•" && cells[0].style.dim && row.cell(1).text == " " {
		return false
	}
	last := len(cells) - 1
	tail := func(from int) bool { return from > last || cells[from].text == " " && codexDim(cells[from:]) }
	for open := 2; open <= last; open++ {
		if cells[open].text != "(" || !cells[open].style.dim || cells[open-1].text != " " {
			continue
		}
		after := open + 1 + len(codexDuration.FindString(cellText(cells[open+1:]))) // D is ASCII: one cell per byte
		// Cut: dim through ` • `, then the key's bold run, then dim; the `…`
		// takes the style of whatever it follows.
		if cells[last].text == "…" && codexCutGroup.MatchString(cellText(cells[open+1:last])) {
			key := codexSpells(cells, after, " • ")
			if key < 0 {
				key = last
			}
			if codexDim(cells[open:key]) && codexDim(cells[key+codexKey(cells[key:last]):last]) {
				return true
			}
		}
		if after == open+1 || !codexDim(cells[open:after]) {
			continue
		}
		if closed := codexSpells(cells, after, ")"); closed >= 0 && cells[after].style.dim && tail(closed) {
			return true
		}
		if bullet := codexSpells(cells, after, " • "); bullet >= 0 && codexDim(cells[after:bullet]) {
			key := bullet + codexKey(cells[bullet:])
			if end := codexSpells(cells, key, " to interrupt)"); key > bullet && end >= 0 && codexDim(cells[key:end]) && tail(end) {
				return true
			}
		}
	}
	return false
}

// codexIndented is a parsed row with spaces at columns 0 and 1.
func codexIndented(row row) bool {
	return row.presence == rowParsed && row.cell(0).text == " " && row.cell(1).text == " "
}

// codexRow is pane row index; a row above the pane reads as absent.
func codexRow(screen screen, index int) row {
	if index < 0 {
		return row{}
	}
	return screen.rows[index]
}

// codexCells is a parsed row's cells from column from to its last glyph.
func codexCells(row row, from int) []cell {
	last := len(row.cells)
	for last > from && row.cells[last-1].text == " " {
		last--
	}
	if from >= last {
		return nil
	}
	return row.cells[from:last]
}

// codexDim reports that every glyph is dim; spaces may carry any style.
func codexDim(cells []cell) bool {
	return !slices.ContainsFunc(cells, func(cell cell) bool { return cell.text != " " && !cell.style.dim })
}

// codexKey is the length of the key label leading cells: bold, not dim.
func codexKey(cells []cell) int {
	key := 0
	for key < len(cells) && cells[key].style.bold && !cells[key].style.dim {
		key++
	}
	return key
}

// codexSpells reports the column after token when cells from at spell it, one
// rune per cell, or -1.
func codexSpells(cells []cell, at int, token string) int {
	for _, char := range token {
		if at >= len(cells) || cells[at].text != string(char) {
			return -1
		}
		at++
	}
	return at
}

// codexToken is codexSpells for a whole word: the cells end after token or
// continue with a space.
func codexToken(cells []cell, at int, token string) int {
	next := codexSpells(cells, at, token)
	if next < 0 || next < len(cells) && cells[next].text != " " {
		return -1
	}
	return next
}

// codexSplit splits cells into members at separator.
func codexSplit(cells []cell, separator string) [][]cell {
	var members [][]cell
	from := 0
	for column := 0; column < len(cells); column++ {
		if next := codexSpells(cells, column, separator); next >= 0 {
			members = append(members, cells[from:column])
			from, column = next, next-1
		}
	}
	return append(members, cells[from:])
}

// codexRun is a maximal span of cells that agree on bold: a key label, or the
// text between key labels. Like codexDim, dim and plain read only glyphs.
type codexRun struct {
	text  string
	bold  bool
	dim   bool // every glyph is dim
	plain bool // no glyph is dim
}

func codexRuns(cells []cell) []codexRun {
	var runs []codexRun
	for len(cells) > 0 {
		run := codexRun{bold: cells[0].style.bold, dim: true, plain: true}
		end := 0
		for end < len(cells) && cells[end].style.bold == run.bold {
			cell := cells[end]
			if cell.text != " " {
				run.dim, run.plain = run.dim && cell.style.dim, run.plain && !cell.style.dim
			}
			end++
		}
		run.text = cellText(cells[:end])
		runs = append(runs, run)
		cells = cells[end:]
	}
	return runs
}
