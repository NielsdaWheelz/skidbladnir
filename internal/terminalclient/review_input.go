package terminalclient

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"sync/atomic"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"golang.org/x/sys/unix"
)

// ErrEarlyConfirm ends a proposal when a legacy tty cannot distinguish the
// next y from another repeat of one already received before the question.
var ErrEarlyConfirm = errors.New("early y received · release y and reopen close review")

// ReviewStroke carries the grant held when the first byte was acquired.
type ReviewStroke struct {
	Question uint64
	Key      string
	LegacyY  bool // its wire encoding cannot distinguish a press from a repeat
}

// ReviewInput follows a single tty across its handoff. Its methods require
// exclusive ownership: join the departing reader before starting Read.
type ReviewInput struct {
	keys                  visitKeys
	fragment, question    uint64
	blurred               bool
	earlyY                bool
	workY, workBlur       atomic.Uint64 // acquired by the physical work reader
	lastPlainY            uint64
	handledY, handledBlur uint64 // advanced by the working UI, in delivery order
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

// ReturnToWork runs after joining the review reader. Apply its filter before
// tracking or decoding any bytes for the restored UI. Only a continuation of
// an event that began in the review is discarded.
func (r *ReviewInput) ReturnToWork() func([]byte) []byte {
	r.earlyY = false
	r.resetWorkCounts()
	resume := r.keys.resume()
	return func(data []byte) []byte {
		work, _ := resume(data)
		return work
	}
}

// Track frames a physical read destined for the working UI. Its y events
// can already be queued in the decoder when an earlier x opens a review.
func (r *ReviewInput) Track(data []byte) { r.acquire(data, 0, true, nil) }

// EscapeHandled retires a bare Escape the old UI already dispatched. Keep
// recognizing a late paste opener without eating the next ordinary key.
func (r *ReviewInput) EscapeHandled() {
	if bytes.Equal(r.keys.framing, []byte{0x1b}) {
		_ = r.keys.expired()
		r.keys.suppressedEscape = true
	}
}

// WorkYHandled accounts for one unmodified y press dispatched to the working
// UI, including a raw tty's indistinguishable repeat. Skip reported repeats.
func (r *ReviewInput) WorkYHandled() {
	if r.handledY < r.workY.Load() {
		r.handledY++
	}
}

// WorkBlurHandled acknowledges one focus loss dispatched under the active lease.
func (r *ReviewInput) WorkBlurHandled() {
	if r.handledBlur < r.workBlur.Load() {
		r.handledBlur++
	}
}

func (r *ReviewInput) resetWorkCounts() {
	r.workY.Store(0)
	r.lastPlainY, r.handledY = 0, 0
}

// LeaveWork runs after the working reader has joined, before its queued UI
// events are discarded. Only a plain y still behind the opening x is early.
func (r *ReviewInput) LeaveWork() {
	r.earlyY = r.earlyY || r.lastPlainY > r.handledY
	r.resetWorkCounts()
}

// EarlyConfirmation reports the captured vote after joining the old reader,
// before Read takes ownership. A positive result cancels this proposal.
func (r *ReviewInput) EarlyConfirmation() bool { return r.earlyY }

type ParkedInput struct {
	Ignored bool
	Blurred bool
}

// Park drains input after the physical reader joins. The same ReviewInput
// must pass unfinished framing to the next reader through ReturnToWork.
func (r *ReviewInput) Park(ctx context.Context, tty *os.File, queued []byte) (ParkedInput, error) {
	parked := r.acquire(queued, 0, false, nil)
	err := drainTTY(ctx, int(tty.Fd()), func(data []byte) {
		got := r.acquire(data, 0, false, nil)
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

func (r *ReviewInput) discard(data []byte) bool { return r.acquire(data, 0, false, nil).Ignored }

func (r *ReviewInput) scan(data []byte, grant uint64, emit func(ReviewStroke)) {
	r.acquire(data, grant, false, emit)
}

func (r *ReviewInput) acquire(data []byte, grant uint64, work bool, emit func(ReviewStroke)) ParkedInput {
	var acquired ParkedInput
	wasPartial := len(r.keys.framing) != 0
	first := true
	r.keys.scanOwned(data, func(t inputToken) bool {
		q := grant
		if first && wasPartial {
			q = r.fragment
		}
		first = false
		acquired.Ignored = acquired.Ignored || t.typeahead()
		key := ""
		legacyY := false
		switch t.kind {
		case focusOut:
			acquired.Blurred = true
			if work {
				r.workBlur.Add(1)
			}
			r.blurred, r.question, grant = true, 0, 0
			key = "blur"
		case focusIn:
			r.blurred = false
			key = "focus"
		case keyPress:
			pressed := reviewKey(t)
			if pressed == "y" {
				// A raw byte, modifyOtherKeys, or CSI-u without an event
				// type can repeat with exactly the same wire representation.
				legacyY = !explicitPress(t.wire)
				if work {
					ordinal := r.workY.Add(1)
					if legacyY {
						r.lastPlainY = ordinal
					}
				} else if legacyY && (q == 0 || q != r.question) {
					r.earlyY = true
				}
			}
			if !r.earlyY && !r.blurred && (pressed == "n" || pressed == "esc" || q != 0 && q == r.question) {
				key = pressed
			}
		}
		if key != "" && emit != nil {
			emit(ReviewStroke{Question: q, Key: key, LegacyY: legacyY})
		}
		return false
	})
	if !wasPartial || !first {
		r.fragment = grant
	}
	return acquired
}

func explicitPress(wire []byte) bool {
	if len(wire) < 4 || wire[len(wire)-1] != 'u' {
		return false
	}
	_, params, _ := bytes.Cut(wire[2:len(wire)-1], []byte(";"))
	mods, _, _ := bytes.Cut(params, []byte(";"))
	_, event, _ := bytes.Cut(mods, []byte(":"))
	return bytes.Equal(event, []byte("1"))
}

func reviewKey(t inputToken) string {
	switch t.key {
	case compositor.NavEscape:
		return "esc"
	case compositor.NavUp:
		return "up"
	case compositor.NavDown:
		return "down"
	}
	switch string(t.wire) {
	case "y", "n":
		return string(t.wire)
	case "\x1b[5~":
		return "pgup"
	case "\x1b[6~":
		return "pgdown"
	}
	wire := t.wire
	if len(wire) < 4 || wire[0] != '\x1b' || wire[1] != '[' {
		return ""
	}
	end, p := wire[len(wire)-1], wire[2:len(wire)-1]
	if end != 'u' && !(end == '~' && bytes.HasPrefix(p, []byte("27;"))) {
		return ""
	}
	code, mods, _ := extendedKey(p, end == '~')
	if (mods-1)&^192 != 0 {
		return ""
	}
	switch code {
	case 'y', 'n':
		return string(rune(code))
	case 57354:
		return "pgup"
	case 57355:
		return "pgdown"
	}
	return ""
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

// Read owns raw tty input until cancellation or closure of painted. Send a
// strictly increasing question id after its complete frame has been written.
// Zero revokes. Focus changes always reach emit, including while loading.
func (r *ReviewInput) Read(ctx context.Context, tty *os.File, painted <-chan uint64, emit func(ReviewStroke)) (err error) {
	// Each caller has its own painted/stroke channels and joins the previous
	// loop. No grant, including a fragmented key's grant, crosses that join.
	r.fragment, r.question = 0, 0
	var lastQuestion uint64
	readHere := false
	fd := int(tty.Fd())
	defer func() {
		_, drainErr := r.Park(context.WithoutCancel(ctx), tty, nil)
		err = errors.Join(err, drainErr)
		r.earlyY = false
	}()
	poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	var buf [8192]byte
	for ctx.Err() == nil {
		if r.earlyY {
			return ErrEarlyConfirm
		}
		select {
		case q, ok := <-painted:
			if !ok {
				return nil
			}
			if q == 0 {
				r.question = 0
				continue
			}
			if q <= lastQuestion {
				continue
			}
			lastQuestion, r.question = q, 0
			blur := false
			err := drainTTY(ctx, fd, func(data []byte) {
				readHere = true
				r.scan(data, 0, func(s ReviewStroke) {
					blur = blur || s.Key == "blur"
					emit(s)
				})
			})
			if err != nil {
				return err
			}
			if !r.earlyY && !r.blurred && !blur {
				r.question = q
			}
			continue
		default:
		}
		// The short poll bounds paint and cancellation latency while the
		// modal is open. One physical reader owns both draining and granting.
		n, err := unix.Poll(poll, 10)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return err
		}
		if n == 0 {
			// A lone escape inherited from work may still begin a paste.
			if readHere && !r.blurred && r.fragment == r.question && bytes.Equal(r.keys.framing, []byte{0x1b}) && !time.Now().Before(r.keys.deadline) {
				r.EscapeHandled()
				emit(ReviewStroke{Question: r.fragment, Key: "esc"})
			}
			continue
		}
		n, err = unix.Read(fd, buf[:])
		if n > 0 {
			readHere = true
			r.scan(buf[:n], r.question, emit)
		}
		if errors.Is(err, unix.EINTR) || errors.Is(err, unix.EAGAIN) {
			continue
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.EOF
		}
	}
	return ctx.Err()
}
