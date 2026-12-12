package terminalclient

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"sync/atomic"

	"golang.org/x/sys/unix"
)

// ReviewInput follows a single tty across a handoff. Join the departing
// reader before taking its framing or draining kernel typeahead.
type ReviewInput struct {
	keys        visitKeys
	blurred     bool
	workBlur    atomic.Uint64
	handledBlur uint64
}

// takeFraming transfers only the unfinished event. Grants end with their reader.
func (r *ReviewInput) takeFraming() visitKeys {
	if r == nil {
		return visitKeys{}
	}
	keys := r.keys
	r.keys = visitKeys{}
	return keys
}

// ReturnToWork discards only the unfinished suffix owned by the departing
// reader. Apply it before tracking or decoding input for the restored UI.
func (r *ReviewInput) ReturnToWork() func([]byte) []byte {
	resume := r.keys.resume()
	return func(data []byte) []byte {
		work, _ := resume(data)
		return work
	}
}

// Track follows framing and focus events acquired by the working reader.
func (r *ReviewInput) Track(data []byte) { r.acquire(data, true) }

// EscapeHandled retires a bare Escape the old UI already dispatched. Keep
// recognizing a late paste opener without eating the next ordinary key.
func (r *ReviewInput) EscapeHandled() {
	if bytes.Equal(r.keys.framing, []byte{0x1b}) {
		_ = r.keys.expired()
		r.keys.suppressedEscape = true
	}
}

// WorkBlurHandled acknowledges one focus loss dispatched under the active lease.
func (r *ReviewInput) WorkBlurHandled() {
	if r.handledBlur < r.workBlur.Load() {
		r.handledBlur++
	}
}

type ParkedInput struct {
	Ignored bool
	Blurred bool
}

// Park drains input after the physical reader joins. The same ReviewInput
// must pass unfinished framing to the next reader through ReturnToWork.
func (r *ReviewInput) Park(ctx context.Context, tty *os.File, queued []byte) (ParkedInput, error) {
	parked := r.acquire(queued, false)
	err := drainTTY(ctx, int(tty.Fd()), func(data []byte) {
		got := r.acquire(data, false)
		parked.Blurred = parked.Blurred || got.Blurred
		parked.Ignored = parked.Ignored || got.Ignored
	})
	// A refocus cannot erase a blur the departing reader acquired but never
	// delivered. Dispatched focus changes already belonged to that UI.
	parked.Blurred = parked.Blurred || r.blurred || r.handledBlur < r.workBlur.Load()
	r.workBlur.Store(0)
	r.handledBlur = 0
	return parked, err
}

func (r *ReviewInput) discard(data []byte) bool { return r.acquire(data, false).Ignored }

func (r *ReviewInput) acquire(data []byte, work bool) ParkedInput {
	var acquired ParkedInput
	r.keys.scanOwned(data, func(t inputToken) bool {
		acquired.Ignored = acquired.Ignored || t.typeahead()
		switch t.kind {
		case focusOut:
			acquired.Blurred, r.blurred = true, true
			if work {
				r.workBlur.Add(1)
			}
		case focusIn:
			r.blurred = false
		}
		return false
	})
	return acquired
}

// drainTTY drains kernel typeahead through the same decoder as ordinary input.
func drainTTY(ctx context.Context, fd int, consume func([]byte)) error {
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		return err
	}
	if flags&unix.O_NONBLOCK == 0 {
		if err := unix.SetNonblock(fd, true); err != nil {
			return err
		}
		defer unix.SetNonblock(fd, false)
	}
	var buf [8192]byte
	for ctx.Err() == nil {
		n, err := unix.Read(fd, buf[:])
		if n > 0 {
			consume(buf[:n])
		}
		switch {
		case errors.Is(err, unix.EAGAIN):
			return nil
		case errors.Is(err, unix.EINTR):
		case err != nil:
			return err
		case n == 0:
			return io.EOF
		}
	}
	return ctx.Err()
}
