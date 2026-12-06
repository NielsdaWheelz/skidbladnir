package tmux

import (
	"bytes"
	"io"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// The output-only tmux client renders with the advertised xterm capabilities.
// Its own terminal queries must not reach a keyboard connected to the pane.
// The pane's application negotiates with the original tmux server as usual.
type directDisplay struct {
	partial []byte
	ready   bytes.Buffer
}

func (d *directDisplay) read(src io.Reader, dst []byte) (int, error) {
	for d.ready.Len() == 0 {
		n, err := src.Read(dst)
		if n == 0 {
			return 0, err
		}
		input := dst[:n]
		if len(d.partial) > 0 {
			input = append(d.partial, input...)
			d.partial = nil
		}
		for len(input) > 0 {
			// A tty redraw is mostly text. Only the renderer controls need decoding.
			i := bytes.IndexByte(input, '\x1b')
			if i < 0 {
				d.ready.Write(input)
				break
			}
			d.ready.Write(input[:i])
			input = input[i:]
			seq, _, used, state := ansi.DecodeSequence(input, ansi.NormalState, nil)
			// An OSC string ending at the first byte of ST needs one more byte.
			splitTerminator := used+1 == len(input) && input[used] == '\x1b' && (ansi.HasOscPrefix(seq) || ansi.HasDcsPrefix(seq))
			if state != ansi.NormalState || splitTerminator {
				d.partial = append(d.partial, input...)
				break
			}
			if !rendererQuery(seq) {
				d.ready.Write(seq)
			}
			input = input[used:]
		}
	}
	return d.ready.Read(dst)
}

// The direct surface carries keyboard input to the pane. Leave display modes
// and ordinary key/paste encodings intact. Reports addressed to tmux use
// whole-window coordinates or renderer state and have no meaning at the pane.
func rendererQuery(seq []byte) bool {
	if ansi.HasCsiPrefix(seq) && len(seq) > 2 {
		s := string(seq[2:])
		switch s[len(s)-1] {
		case 'c', 'n', 't': // device attributes, status, window operations
			return true
		case 'p':
			return strings.HasSuffix(s, "$p")
		case 'q':
			return s[0] == '>'
		case 'u':
			return strings.ContainsAny(s[:1], "<=>?")
		case 'm':
			return s[0] == '>'
		case 'h':
			if s[0] == '?' {
				for mode := range strings.SplitSeq(s[1:len(s)-1], ";") {
					switch mode {
					case "1", "5", "6", "7", "12", "25", "47", "69", "1047", "1048", "1049", "2004", "2026":
					default:
						return true
					}
				}
			}
		}
	}
	if ansi.HasOscPrefix(seq) {
		payload := bytes.TrimSuffix(bytes.TrimSuffix(seq[2:], []byte("\x1b\\")), []byte("\x07"))
		for parameter := range bytes.SplitSeq(payload, []byte(";")) {
			if bytes.Equal(parameter, []byte("?")) {
				return true
			}
		}
	}
	return ansi.HasDcsPrefix(seq) && (bytes.HasPrefix(seq[2:], []byte("+q")) || bytes.HasPrefix(seq[2:], []byte("$q")) || bytes.HasPrefix(seq[2:], []byte("tmux;")))
}
