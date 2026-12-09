package terminalclient

import (
	"bytes"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/charmbracelet/x/ansi"
)

const (
	ctrlBracket = 0x1d
	pasteStart  = "\x1b[200~"
	pasteEnd    = "\x1b[201~"
	framingTime = 25 * time.Millisecond
)

type inputKind uint8

const (
	keyPress inputKind = iota
	keyRepeat
	keyRelease
	terminalData
	focusOut
	focusIn
	bracketedPaste
	pasteBody
	mousePress
	mouseRelease
	mouseMotion
)

type key = compositor.NavKey

const (
	otherKey     = compositor.NavOther
	escapePrefix = compositor.NavPrefixKey
	detachSuffix = compositor.NavDetachKey
)

type inputToken struct {
	kind inputKind
	key  key
	wire []byte
}

func (t inputToken) typeahead() bool {
	return t.kind == keyPress || t.kind == keyRepeat || t.kind == bracketedPaste || t.kind == mousePress
}

type visitKeys struct {
	framing          []byte
	deadline         time.Time
	pasting          bool
	pasteMatch       int
	pasteStartMatch  int  // opener bytes already emitted after the escape timer
	suppressedEscape bool // a command consumed the ambiguous first escape
}

func (k *visitKeys) flushFraming() []byte {
	wire := k.framing
	k.framing = nil
	k.deadline = time.Time{}
	return wire
}

func (k *visitKeys) expired() inputToken {
	wire := k.flushFraming()
	if len(wire) > 0 && bytes.HasPrefix([]byte(pasteStart), wire) {
		k.pasteStartMatch = len(wire)
	}
	if len(wire) == 1 && wire[0] == ansi.ESC {
		return inputToken{keyPress, compositor.NavEscape, wire}
	}
	if len(wire) == 2 && wire[1] != '[' && wire[1] != 'O' {
		return inputToken{keyPress, otherKey, wire}
	}
	return inputToken{terminalData, otherKey, wire}
}

func (k *visitKeys) incomplete() bool {
	return k.pasting || k.pasteStartMatch != 0 || len(k.framing) != 0
}

// An incomplete event acquired by a different owner retains that owner even
// when drawing the next frame took longer than the normal escape timeout.
func (k *visitKeys) scanOwned(data []byte, stop func(inputToken) bool) []byte {
	now := time.Now()
	if len(k.framing) != 0 {
		k.deadline = now.Add(framingTime)
	}
	return k.scan(data, now, stop)
}

// resume discards a frame inherited at the input grant. If a tentative paste
// opener is disproved, only literal bytes acquired after the grant are replayed.
func (k *visitKeys) resume() func([]byte) ([]byte, bool) {
	discard := k.incomplete()
	inherited := max(0, k.pasteStartMatch-1)
	return func(data []byte) ([]byte, bool) {
		if !discard {
			return data, false
		}
		lateOpener := k.suppressedEscape
		var literal []byte
		ignored := false
		tail := k.scanOwned(data, func(token inputToken) bool {
			ignored = ignored || token.typeahead()
			if lateOpener && k.pasteStartMatch != 0 {
				return false
			}
			if lateOpener && token.kind == terminalData {
				skip := min(inherited, len(token.wire))
				ignored = ignored || skip != 0
				literal = token.wire[skip:]
			}
			return !k.pasting
		})
		discard = k.incomplete()
		if len(literal) != 0 {
			tail = append(literal, tail...)
		}
		return tail, ignored
	}
}

// scan yields whole tokens, leaving the unread part of a read with its owner.
func (k *visitKeys) scan(input []byte, now time.Time, stop func(inputToken) bool) []byte {
	var deadline time.Time
	if len(k.framing) != 0 {
		deadline = k.deadline
		if deadline.IsZero() || now.Before(deadline) {
			input = append(k.flushFraming(), input...)
		} else {
			deadline = time.Time{}
			if stop(k.expired()) {
				return input
			}
		}
	}
	for len(input) != 0 {
		var token inputToken
		if k.pasteStartMatch != 0 {
			// The ambiguous prefix already reached its owner on time. Recognize
			// the rest without replaying it or interpreting paste as keys.
			n := 0
			for n < len(input) && k.pasteStartMatch < len(pasteStart) && input[n] == pasteStart[k.pasteStartMatch] {
				n++
				k.pasteStartMatch++
			}
			token = inputToken{terminalData, otherKey, input[:n]}
			matched := k.pasteStartMatch
			if matched == len(pasteStart) {
				k.pasting, k.pasteStartMatch, token.kind = true, 0, bracketedPaste
			} else if n < len(input) {
				k.pasteStartMatch = 0
			}
			if k.suppressedEscape {
				// Hold the possible continuation until we know whether the
				// escape belonged to a paste or was an ordinary consumed key.
				token.wire = nil
				if k.pasting {
					token.wire = []byte(pasteStart)
				} else if k.pasteStartMatch == 0 {
					token.wire = []byte(pasteStart[1:matched])
				}
				k.suppressedEscape = k.pasteStartMatch != 0
			}
			input = input[n:]
			if stop(token) {
				return input
			}
			continue
		} else if k.pasting {
			n := 0
			for n < len(input) && k.pasting {
				b := input[n]
				n++
				switch {
				case b == pasteEnd[k.pasteMatch]:
					k.pasteMatch++
					if k.pasteMatch == len(pasteEnd) {
						k.pasting, k.pasteMatch = false, 0
					}
				case b == ansi.ESC:
					k.pasteMatch = 1
				default:
					k.pasteMatch = 0
				}
			}
			token = inputToken{pasteBody, otherKey, input[:n]}
		} else {
			token = nextInput(input)
			if len(token.wire) == 0 {
				k.framing = append(k.framing, input...)
				k.deadline = framingDeadline(input, now, deadline)
				return nil
			}
			if token.kind == bracketedPaste {
				k.pasting = true
			}
		}
		input, deadline = input[len(token.wire):], time.Time{}
		if stop(token) {
			return input
		}
	}
	return nil
}

func framingDeadline(input []byte, now, pending time.Time) time.Time {
	// UTF-8 has a definite width. Only an ambiguous escape needs a timer.
	text := bytes.TrimPrefix(input, []byte{ansi.ESC})
	if len(text) > 0 && text[0] >= utf8.RuneSelf && !utf8.FullRune(text) {
		return time.Time{}
	}
	if !pending.IsZero() {
		return pending
	}
	return now.Add(framingTime)
}

func nextInput(input []byte) inputToken {
	if input[0] != ansi.ESC {
		if !utf8.FullRune(input) {
			return inputToken{}
		}
		_, width := utf8.DecodeRune(input)
		return inputToken{keyPress, classifyKey(int(input[0]), 1), input[:width]}
	}
	if len(input) < 2 {
		return inputToken{}
	}
	switch input[1] {
	case 'O':
		// SS3 cursor, keypad and function keys.
		if len(input) < 3 {
			return inputToken{}
		}
		return inputToken{keyPress, cursorKey(input[2]), input[:3]}
	case ']', 'P', 'X', '^', '_':
		// An OSC begins with its numeric selector. Alt+] followed by an
		// ordinary key must not absorb the next key in escape framing.
		if input[1] == ']' && len(input) > 2 && (input[2] < '0' || input[2] > '9') {
			return inputToken{keyPress, otherKey, input[:2]}
		}
		// OSC, DCS, SOS, PM and APC replies are never keyboard chords.
		end := bytes.Index(input[2:], []byte("\x1b\\"))
		if input[1] == ']' {
			bel := bytes.IndexByte(input[2:], ansi.BEL)
			if bel >= 0 && (end < 0 || bel < end) {
				return inputToken{terminalData, otherKey, input[:bel+3]}
			}
		}
		if end < 0 {
			return inputToken{}
		}
		return inputToken{terminalData, otherKey, input[:end+4]}
	case '[':
		seq, _, _, state := ansi.DecodeSequence(input, ansi.NormalState, nil)
		if state != ansi.NormalState {
			return inputToken{}
		}
		if bytes.Equal(seq, []byte("\x1b[M")) {
			if len(input) < 6 {
				return inputToken{}
			}
			return inputToken{mouseKind(int(input[3])-32, input[3]&3 == 3), compositor.NavWorkClick, input[:6]}
		}
		return csiInput(seq)
	default:
		if input[1] == ansi.ESC {
			return inputToken{keyPress, compositor.NavEscape, input[:1]}
		}
		if !utf8.FullRune(input[1:]) {
			return inputToken{}
		}
		_, width := utf8.DecodeRune(input[1:])
		return inputToken{keyPress, otherKey, input[:1+width]}
	}
}

func csiInput(wire []byte) inputToken {
	if len(wire) <= 2 {
		return inputToken{terminalData, otherKey, wire}
	}
	p := wire[2 : len(wire)-1]
	end := wire[len(wire)-1]
	if bytes.Equal(wire, []byte(pasteStart)) {
		return inputToken{bracketedPaste, otherKey, wire}
	}
	if len(p) == 0 && end == 'O' {
		return inputToken{focusOut, otherKey, wire}
	}
	if len(p) > 0 && p[0] == '<' && (end == 'M' || end == 'm') {
		button, _, _ := bytes.Cut(p[1:], []byte(";"))
		b, _ := strconv.Atoi(string(button))
		return inputToken{mouseKind(b, end == 'm'), compositor.NavWorkClick, wire}
	}
	if len(p) == 0 && end == 'I' {
		return inputToken{focusIn, otherKey, wire}
	}
	if len(p) > 0 && (p[0] >= '<' && p[0] <= '?' || end == 'R' || end == 'c' || end == 'n' || end == 't' || end == 'y') {
		return inputToken{terminalData, otherKey, wire}
	}
	if end == 'u' || end == '~' && bytes.HasPrefix(p, []byte("27;")) {
		code, mods, event := extendedKey(p, end == '~')
		return inputToken{event, classifyKey(code, mods), wire}
	}
	if nav := cursorKey(end); nav != otherKey {
		code, mods, event := extendedKey(p, false)
		if len(p) == 0 || code == 1 && (mods == 1 || mods == 2 && nav == compositor.NavBackTab) {
			return inputToken{event, nav, wire}
		}
		return inputToken{event, otherKey, wire}
	}
	return inputToken{keyPress, otherKey, wire}
}

func cursorKey(end byte) key {
	switch end {
	case 'A':
		return compositor.NavUp
	case 'B':
		return compositor.NavDown
	case 'C':
		return compositor.NavRight
	case 'D':
		return compositor.NavLeft
	case 'Z':
		return compositor.NavBackTab
	default:
		return otherKey
	}
}

func mouseKind(button int, up bool) inputKind {
	switch {
	case up:
		return mouseRelease
	case button&0x60 != 0:
		return mouseMotion
	default:
		return mousePress
	}
}

func extendedKey(p []byte, modifyOther bool) (code, mods int, event inputKind) {
	parts := strings.SplitN(string(p), ";", 3)
	event, mods = keyPress, 1
	if modifyOther {
		if len(parts) == 3 {
			code, _ = strconv.Atoi(parts[2])
			mods, _ = strconv.Atoi(parts[1])
		}
		return code, mods, event
	}
	codePoint, _, _ := strings.Cut(parts[0], ":")
	code, _ = strconv.Atoi(codePoint)
	if len(parts) > 1 {
		m, action, _ := strings.Cut(parts[1], ":")
		if m != "" {
			mods, _ = strconv.Atoi(m)
		}
		switch action {
		case "2":
			event = keyRepeat
		case "3":
			event = keyRelease
		}
	}
	return code, mods, event
}

func classifyKey(code, mods int) key {
	// Kitty includes Caps Lock and Num Lock in its modifier parameter.
	mods = ((mods - 1) &^ 192) + 1
	switch {
	case code == ']' && mods == 5:
		return escapePrefix
	case code == 9 && mods == 2:
		return compositor.NavBackTab
	case mods != 1:
		return otherKey
	}
	switch code {
	case ctrlBracket:
		return escapePrefix
	case 'd':
		return detachSuffix
	case 'x':
		return compositor.NavCloseKey
	case 'n':
		return compositor.NavFreshKey
	case 'c':
		return compositor.NavCloneKey
	case 9:
		return compositor.NavTab
	case 13:
		return compositor.NavEnter
	case 27:
		return compositor.NavEscape
	case 57350:
		return compositor.NavLeft
	case 57351:
		return compositor.NavRight
	case 57352:
		return compositor.NavUp
	case 57353:
		return compositor.NavDown
	default:
		return otherKey
	}
}
