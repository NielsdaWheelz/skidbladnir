package agentcontrol

import (
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/sessionselection"
)

// The enrolled renderer starts immediately after the ordinary composer's
// lower rule or its single stacked stock status row. An overlay between them
// withdraws the reading. Callback evidence owns activity independently.
func agySelection(screen screen) sessionselection.Selection {
	bottom := len(screen.rows) - 1
	for bottom >= 2 && !screen.rows[bottom].fullRule(screen.width) {
		if screen.rows[bottom].presence != rowParsed {
			return sessionselection.Selection{}
		}
		bottom--
	}
	if bottom < 2 || bottom+1 == len(screen.rows) {
		return sessionselection.Selection{}
	}
	prompt := bottom - 1
	for prompt > 0 && screen.rows[prompt].presence == rowParsed &&
		strings.HasPrefix(cellText(screen.rows[prompt].cells), "  ") {
		prompt--
	}
	if prompt == 0 || screen.rows[prompt].presence != rowParsed || !screen.rows[prompt-1].fullRule(screen.width) {
		return sessionselection.Selection{}
	}
	text := strings.TrimRight(cellText(screen.rows[prompt].cells), " ")
	if text != ">" && !strings.HasPrefix(text, "> ") {
		return sessionselection.Selection{}
	}

	index := bottom + 1
	if agyStockStatus(screen.rows[index]) {
		index++
	}
	if index == len(screen.rows) {
		return sessionselection.Selection{}
	}
	line := screen.rows[index]
	if line.presence != rowParsed || len(line.cells) >= screen.width {
		return sessionselection.Selection{}
	}
	selection, rest, ok := readSettingsSegment(cellText(line.cells))
	if !ok || strings.TrimRight(rest, " ") != "" {
		return sessionselection.Selection{}
	}
	for _, other := range screen.rows[index+1:] {
		if looksLikeSettingsSegment(cellText(other.cells)) {
			return sessionselection.Selection{}
		}
	}
	return selection
}

func agyStockStatus(row row) bool {
	if row.presence != rowParsed {
		return false
	}
	text := cellText(row.cells)
	for _, hint := range [...]string{"? for shortcuts", "esc to cancel"} {
		if rest, ok := strings.CutPrefix(text, hint); ok {
			return rest == "" || strings.HasPrefix(rest, "  ")
		}
	}
	// Drafts can hide the left hint while leaving the dim right status.
	if !strings.HasPrefix(text, "  ") {
		return false
	}
	for i := len(row.cells) - 1; i >= 0; i-- {
		if cell := row.cells[i]; cell.text != "" && cell.text != " " {
			return cell.style.dim
		}
	}
	return false
}
