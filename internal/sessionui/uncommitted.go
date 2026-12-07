package sessionui

import (
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
)

// Keep git's order within each group. A short shelf should show a conflict first.
func checkoutFiles(repo *checkout.Repository) []checkout.SizedFile {
	if repo.Conflicts == 0 {
		return repo.Files
	}
	files := make([]checkout.SizedFile, 0, len(repo.Files))
	for _, conflict := range []bool{true, false} {
		for _, file := range repo.Files {
			if (file.Code == "U") == conflict {
				files = append(files, file)
			}
		}
	}
	return files
}

// The section's two right edges belong to the visible heading and files together.
// Each caller supplies content cells, excluding its own outer gutters.
func uncommittedRows(repo *checkout.Repository, files []checkout.SizedFile, width int, resolveVisible bool, headingLabel string) []line {
	conflict := ""
	if repo.Conflicts > 0 && !resolveVisible && (len(files) == 0 || files[0].Code != "U") {
		conflict = " U" + strconv.Itoa(repo.Conflicts)
	}
	label := headingLabel + " " + strconv.Itoa(repo.Changed)
	// The fleet decoder has already validated coverage, pairs and reasons.
	titleNumbers := repo.LineCountCoverage == "complete"
	type column struct {
		width, shortWidth int // digits, excluding the sign
		format            func(int) string
	}
	added, removed := column{format: strconv.Itoa}, column{format: strconv.Itoa}
	measure := func(c *column, n int) {
		c.width = max(c.width, len(strconv.Itoa(n)))
		c.shortWidth = max(c.shortWidth, len(shortCount(n)))
	}
	if titleNumbers {
		measure(&added, *repo.Added)
		measure(&removed, *repo.Removed)
	}
	// Drop only the directory prefix common to files with the same basename.
	// A long duplicate then retains both distinguishing parents and its extension.
	parents := make(map[string]string, len(files))
	for _, file := range files {
		dir, base := path.Split(strings.TrimSuffix(file.Path, "/"))
		if prefix, ok := parents[base]; ok {
			for !strings.HasPrefix(dir, prefix) {
				prefix, _ = path.Split(strings.TrimSuffix(prefix, "/"))
			}
			dir = prefix
		}
		parents[base] = dir
		if file.Added != nil {
			measure(&added, *file.Added)
			measure(&removed, *file.Removed)
		}
	}
	// A pair uses two sign cells and two separator cells. Shorten the heading
	// first, then the column which saves the most cells. Leave the other exact
	// whenever it still fits.
	headingStatWidth := len(repo.LineCountCoverage)
	if titleNumbers {
		headingStatWidth = added.width + removed.width + 4
	}
	fileWord := " files"
	if repo.Changed == 1 {
		fileWord = " file"
	}
	if len(label)+len(conflict)+1+headingStatWidth > width {
		label = strconv.Itoa(repo.Changed) + fileWord
		if len(label)+len(conflict)+1+headingStatWidth > width {
			label = shortCount(repo.Changed) + fileWord
			if conflict != "" {
				conflict = " U" + shortCount(repo.Conflicts)
			}
		}
	}
	left := 3 // code, space and at least one filename cell
	if titleNumbers {
		left = max(left, len(label)+len(conflict))
	}
	budget := width - left - 5 // one space and the pair's four sign/separator cells
	first, second := &added, &removed
	if removed.width-removed.shortWidth > added.width-added.shortWidth {
		first, second = second, first
	}
	for _, col := range []*column{first, second} {
		if added.width+removed.width <= budget {
			break
		}
		col.width, col.format = col.shortWidth, shortCount
	}
	longLabel := headingLabel + " " + strconv.Itoa(repo.Changed)
	if titleNumbers && len(longLabel)+len(conflict)+1+added.width+removed.width+4 <= width {
		label = longLabel
	}
	stats := func(aCount, rCount int) line {
		a, r := "+"+added.format(aCount), "−"+removed.format(rCount)
		addition, removal := span{text: a, role: mossRole}, span{text: r, role: emberRole}
		if aCount == 0 {
			addition.role = quietRole
		}
		if rCount == 0 {
			removal.role = quietRole
		}
		return line{addition, {text: strings.Repeat(" ", 3+removed.width-ansi.StringWidth(r))}, removal}
	}
	finish := func(left line, right line) line {
		left = append(left, span{text: strings.Repeat(" ", max(1, width-left.width()-right.width()))})
		return append(left, right...)
	}
	heading := line{{text: label, bold: true}}
	if conflict != "" {
		heading = append(heading, span{text: conflict, role: emberRole, bold: true})
	}
	fact := line{{text: repo.LineCountCoverage, role: quietRole}}
	if titleNumbers {
		fact = stats(*repo.Added, *repo.Removed)
	}
	rows := []line{finish(heading, fact)}
	for _, file := range files {
		var fact line
		if file.Added != nil {
			fact = stats(*file.Added, *file.Removed)
		} else {
			reason := file.LineCountReason
			if reason == "unmeasured" && repo.LineCountCoverage == "unavailable" {
				reason = "—"
			}
			fact = line{{text: reason, role: quietRole}}
		}
		room := width - 3 - fact.width()
		name := displaytext.SingleLine(strings.TrimPrefix(file.Path, parents[path.Base(file.Path)]))
		if ansi.StringWidth(name) > room && room >= 3 {
			name = ansi.Truncate(name, room/2, "") + "…" + tail(name, (room-1)/2)
		} else {
			name = ansi.Truncate(name, room, "…")
		}
		sign := span{text: file.Code, role: quietRole}
		if file.Code == "U" {
			sign.role, sign.bold = emberRole, true
		}
		rows = append(rows, finish(line{sign, {text: " "}, {text: name, strike: file.Code == "D"}}, fact))
	}
	return rows
}

func shortCount(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	units := "kmbtpe"
	scale, unit := 1000, 0
	for n/scale >= 1000 && unit+1 < len(units) {
		scale *= 1000
		unit++
	}
	whole, tenth := n/scale, (n%scale)/(scale/10)
	if tenth == 0 {
		return fmt.Sprintf("%d%c", whole, units[unit])
	}
	return fmt.Sprintf("%d.%d%c", whole, tenth, units[unit])
}
