package terminalclient

import (
	"bytes"
	"strconv"
	"strings"
	"time"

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
	bracketedPaste
)

type key uint8

const (
	otherKey key = iota
	escapePrefix
	detachSuffix
)

type inputToken struct {
	kind inputKind
	key  key
	wire []byte
}

type visitKeys struct {
	framing    []byte
	deadline   time.Time
	pasting    bool
	pasteMatch int
	prefix     []byte
	release    []byte
	suppressUp bool
}

func (k *visitKeys) flushFraming() []byte {
	wire := k.framing
	k.framing = nil
	k.deadline = time.Time{}
	return wire
}

func (k *visitKeys) expire() []byte {
	wire := k.flushFraming()
	if len(wire) == 1 || len(wire) == 2 && wire[1] != '[' && wire[1] != 'O' {
		// A lone Escape and an incomplete legacy Alt chord resolve as keys.
		// A partial control response remains opaque.
		out, _ := k.accept(nil, inputToken{keyPress, otherKey, wire})
		return out
	}
	return wire
}

func (k *visitKeys) finish() []byte {
	out := k.expire()
	if len(k.prefix) != 0 {
		out = append(append(bytes.Clone(k.prefix), k.release...), out...)
		k.prefix, k.release = nil, nil
	}
	return out
}

func (k *visitKeys) read(input []byte, now time.Time) (out []byte, detach bool) {
	if len(k.framing) == 0 && !k.pasting && len(k.prefix) == 0 && bytes.IndexAny(input, "\x1b\x1d") < 0 {
		return input, false
	}
	var deadline time.Time
	if len(k.framing) != 0 {
		deadline = k.deadline
		if now.Before(deadline) {
			input = append(k.flushFraming(), input...)
		} else {
			out = k.expire()
			deadline = time.Time{}
		}
	}
	for len(input) != 0 {
		if k.pasting {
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
			out = append(out, input[:n]...)
			input, deadline = input[n:], time.Time{}
			continue
		}
		token := nextInput(input)
		if len(token.wire) == 0 {
			k.framing = append(k.framing, input...)
			k.deadline = framingDeadline(now, deadline)
			break
		}
		input, deadline = input[len(token.wire):], time.Time{}
		out, detach = k.accept(out, token)
		if detach {
			return out, true
		}
	}
	return out, false
}

func framingDeadline(now, pending time.Time) time.Time {
	if !pending.IsZero() {
		return pending
	}
	return now.Add(framingTime)
}

func (k *visitKeys) accept(out []byte, token inputToken) ([]byte, bool) {
	switch token.kind {
	case focusOut:
		k.suppressUp = k.suppressUp || len(k.prefix) != 0 && len(k.release) == 0
		k.prefix, k.release = nil, nil
	case bracketedPaste:
		k.pasting = true
		out = append(append(out, k.prefix...), k.release...)
		k.prefix, k.release = nil, nil
	case keyPress:
		if len(k.prefix) == 0 && token.key == escapePrefix {
			k.prefix = bytes.Clone(token.wire)
			k.suppressUp = false
			return out, false
		}
		if len(k.prefix) != 0 {
			switch token.key {
			case detachSuffix:
				return out, true
			case escapePrefix:
				// The second press represents the literal. Its later release
				// follows it. The saved first press and release are consumed.
			default:
				out = append(append(out, k.prefix...), k.release...)
			}
			k.prefix, k.release = nil, nil
		}
	case keyRepeat, keyRelease:
		if token.key == escapePrefix {
			if len(k.prefix) != 0 {
				if token.kind == keyRelease {
					k.release = bytes.Clone(token.wire)
				}
				return out, false
			}
			if k.suppressUp {
				k.suppressUp = token.kind != keyRelease
				return out, false
			}
		}
	}
	return append(out, token.wire...), false
}

func nextInput(input []byte) inputToken {
	if input[0] != ansi.ESC {
		code := otherKey
		switch input[0] {
		case ctrlBracket:
			code = escapePrefix
		case 'd':
			code = detachSuffix
		}
		return inputToken{keyPress, code, input[:1]}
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
		return inputToken{keyPress, otherKey, input[:3]}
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
			return inputToken{terminalData, otherKey, input[:6]}
		}
		return csiInput(seq)
	default:
		if input[1] == ansi.ESC {
			return inputToken{keyPress, otherKey, input[:1]}
		}
		return inputToken{keyPress, otherKey, input[:2]}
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
	if len(p) == 0 && end == 'I' || len(p) > 0 && (p[0] >= '<' && p[0] <= '?' || end == 'R' || end == 'c' || end == 'n' || end == 't' || end == 'y') {
		return inputToken{terminalData, otherKey, wire}
	}
	if end == 'u' || end == '~' && bytes.HasPrefix(p, []byte("27;")) {
		code, mods, event := extendedKey(p, end == '~')
		return inputToken{event, classifyKey(code, mods), wire}
	}
	return inputToken{keyPress, otherKey, wire}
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
	case code == 'd' && mods == 1:
		return detachSuffix
	default:
		return otherKey
	}
}
