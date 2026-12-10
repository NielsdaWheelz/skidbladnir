package sessionui

import (
	"bytes"
	"context"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// UV decodes events but its stream drops read boundaries. Keep the byte spans
// here so an escape sequence split across reads keeps its first byte's frame.
type ttyInput struct {
	decoder uv.EventDecoder
	pending []byte
	spans   []ttySpan
	paste   []byte
}

type ttySpan struct {
	length int
	frame  uint64
}

func (input *leasedTTY) stream(ctx context.Context, emit func(uv.Event, uint64)) error {
	type acquiredRead struct {
		data  []byte
		frame uint64
		err   error
	}
	reads := make(chan acquiredRead)
	go func() {
		for {
			var buf [4096]byte
			n, frame, err := input.read(buf[:])
			select {
			case <-ctx.Done():
				return
			case reads <- acquiredRead{buf[:n], frame, err}:
			}
			if err != nil {
				return
			}
		}
	}()
	var d ttyInput
	timer := time.NewTimer(uv.DefaultEscTimeout)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			d.scan(true, emit)
		case read := <-reads:
			if len(read.data) != 0 {
				d.pending = append(d.pending, read.data...)
				d.spans = append(d.spans, ttySpan{len(read.data), read.frame})
			}
			d.scan(read.err != nil, emit)
			if read.err != nil {
				return read.err
			}
			if len(d.pending) != 0 {
				timer.Reset(uv.DefaultEscTimeout)
			} else {
				timer.Stop()
			}
		}
	}
}

func (d *ttyInput) scan(expired bool, emit func(uv.Event, uint64)) {
	pending, spans := d.pending, d.spans
	for len(pending) != 0 {
		n, event := d.decoder.Decode(pending)
		_, unknown := event.(uv.UnknownEvent)
		if n == 0 || !expired && (unknown || pending[0] == ansi.ESC && n <= 2) {
			break
		}
		frame, wire := spans[0].frame, pending[:n]
		pending = pending[n:]
		for n > 0 && n >= spans[0].length {
			n -= spans[0].length
			spans = spans[1:]
		}
		if n != 0 {
			spans[0].length -= n
		}
		switch event := event.(type) {
		case uv.PasteStartEvent:
			if d.paste == nil {
				d.paste = []byte{}
				emit(event, frame)
			}
		case uv.PasteEndEvent:
			emit(uv.PasteEvent{Content: string(bytes.ToValidUTF8(d.paste, nil))}, frame)
			d.paste = nil
			emit(event, frame)
		default:
			if d.paste != nil {
				if k, ok := event.(uv.KeyPressEvent); ok {
					if k.Text != "" {
						d.paste = append(d.paste, k.Text...)
					} else {
						d.paste = append(d.paste, wire...)
					}
				}
			} else if events, ok := event.(uv.MultiEvent); ok {
				for _, e := range events {
					emit(e, frame)
				}
			} else {
				emit(event, frame)
			}
		}
	}
	d.pending = append(d.pending[:0], pending...)
	d.spans = append(d.spans[:0], spans...)
}
