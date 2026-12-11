package textedit

import (
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
)

// Mode is a field's shape. A Line is one row; Lines wraps and takes newlines.
type Mode int

const (
	Line Mode = iota
	Lines
)

type intent int

// Motions come first: only they extend a selection under shift.
const (
	left intent = iota
	right
	wordLeft
	wordRight
	rowStart
	rowEnd
	up
	down
	typing
	newline
	deleteBack
	deleteForward
	killWordBack
	killWordForward
	killSpaceBack
	killRowStart
	killRowEnd
	yank
	undo
	redo
	copySelection
	cutSelection
)

// Claims reports whether a focused field in mode takes k. It is the one list
// of field chords: Key ignores exactly what Claims refuses, and the owner
// routes on it. Esc is not here; the owner collapses a selection.
func Claims(mode Mode, k tea.Key) bool {
	_, _, ok := parse(mode, k)
	return ok
}

// parse returns what k asks of a field in mode, and whether it extends the
// selection.
func parse(mode Mode, k tea.Key) (in intent, extend, ok bool) {
	if k.Text != "" && k.Mod&^(tea.ModShift|tea.ModCapsLock|tea.ModNumLock) == 0 {
		return typing, false, true
	}
	// Legacy ESC Z decodes as alt+shift+z, tmux's csi-u as alt+Z: one chord.
	if unicode.IsUpper(k.Code) {
		k.Code, k.Mod = unicode.ToLower(k.Code), k.Mod|tea.ModShift
	}
	chord := k.Keystroke()
	if in, ok = chordIntent(chord); !ok {
		in, ok = chordIntent(strings.Replace(chord, "shift+", "", 1))
		extend, ok = true, ok && in <= down
	}
	return in, extend, ok && (mode == Lines || in != up && in != down && in != newline)
}

// chordIntent reads ultraviolet's spelling of every chord the channel can
// deliver for a field intent.
func chordIntent(chord string) (intent, bool) {
	for in, chords := range [...]string{
		left: "left", right: "right",
		wordLeft: "alt+b alt+left ctrl+left", wordRight: "alt+f alt+right ctrl+right",
		rowStart: "ctrl+a home", rowEnd: "ctrl+e end",
		up: "up", down: "down",
		newline:    "shift+enter alt+enter ctrl+j",
		deleteBack: "backspace shift+backspace", deleteForward: "delete ctrl+d",
		killWordBack: "alt+backspace ctrl+h ctrl+backspace", killWordForward: "alt+d alt+delete",
		killSpaceBack: "ctrl+w", killRowStart: "ctrl+u", killRowEnd: "ctrl+k",
		yank: "ctrl+y",
		undo: "ctrl+_ ctrl+/ ctrl+- alt+z", redo: "alt+shift+z",
		copySelection: "alt+c", cutSelection: "alt+x",
	} {
		for c := range strings.FieldsSeq(chords) {
			if c == chord {
				return intent(in), true
			}
		}
	}
	return 0, false
}
