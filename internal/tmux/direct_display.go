package tmux

import (
	"bytes"
	"io"

	"github.com/charmbracelet/x/ansi"
)

// The read-only tmux client renders with the advertised xterm capabilities.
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
		input := append(d.partial, dst[:n]...)
		d.partial = nil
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
			splitTerminator := used+1 == len(input) && input[used] == '\x1b' && ansi.HasOscPrefix(seq)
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

func rendererQuery(seq []byte) bool {
	switch string(seq) {
	case "\x1b[c", "\x1b[>c", "\x1b[>q", "\x1b[?2026$p", "\x1b[?2031h", "\x1b[?996n",
		"\x1b[18t", "\x1b[14t", "\x1b[?1004h":
		return true
	}
	// tmux queries foreground, background, and the clipboard with OSC.
	return (bytes.HasPrefix(seq, []byte("\x1b]10;")) || bytes.HasPrefix(seq, []byte("\x1b]11;")) || bytes.HasPrefix(seq, []byte("\x1b]52;"))) &&
		(bytes.HasSuffix(seq, []byte(";?\x1b\\")) || bytes.HasSuffix(seq, []byte(";?\x07")))
}
