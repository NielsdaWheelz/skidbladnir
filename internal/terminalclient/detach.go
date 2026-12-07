package terminalclient

import "bytes"

const (
	ctrlB       = 0x02
	ctrlBracket = 0x1d
	pasteStart  = "\x1b[200~"
	pasteEnd    = "\x1b[201~"
)

type terminalKey struct {
	wire string
	code byte
}

// As in the terminal stream, an extended key counts only when read whole.
// This lets an editor receive a lone escape immediately.
var detachEncodings = [...]terminalKey{
	{"\x1b[98;5u", ctrlB}, {"\x1b[27;5;98~", ctrlB},
	{"\x1b[93;5u", ctrlBracket}, {"\x1b[27;5;93~", ctrlBracket},
	{"\x1b[100u", 'd'}, {"\x1b[100;1u", 'd'}, {"\x1b[27;1;100~", 'd'},
}

type detachKeys struct {
	prefix  terminalKey
	pasting bool
	matched int
}

// Paste markers pass through as they arrive, even when split across reads.
func (k *detachKeys) observePaste(b byte) {
	marker := pasteStart
	if k.pasting {
		marker = pasteEnd
	}
	switch {
	case b == marker[k.matched]:
		k.matched++
		if k.matched == len(marker) {
			k.pasting = !k.pasting
			k.matched = 0
		}
	case b == '\x1b':
		k.matched = 1
	default:
		k.matched = 0
	}
}

func (k *detachKeys) read(input []byte, stage bool) (out []byte, detach bool) {
	if k.prefix.code == 0 && k.matched == 0 && bytes.IndexAny(input, "\x1b\x02\x1d") < 0 {
		return input, false
	}
	for len(input) > 0 {
		wire, code := input[:1], input[0]
		pasting := k.pasting
		if !pasting && code == '\x1b' {
			for _, key := range detachEncodings {
				if bytes.HasPrefix(input, []byte(key.wire)) {
					wire, code = input[:len(key.wire)], key.code
					break
				}
			}
		}
		input = input[len(wire):]
		if len(wire) == 1 {
			k.observePaste(code)
		} else {
			k.matched = 0
		}
		if !pasting {
			switch {
			case k.prefix.code != 0:
				if code == 'd' {
					k.prefix = terminalKey{}
					return out, true
				}
				if code != k.prefix.code {
					out = append(out, k.prefix.wire...)
				}
				k.prefix = terminalKey{}
			case code == ctrlB || code == ctrlBracket && !stage:
				k.prefix = terminalKey{string(wire), code}
				continue
			}
		}
		out = append(out, wire...)
	}
	return out, false
}
