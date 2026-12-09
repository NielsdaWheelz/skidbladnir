// Package terminalclient lends a local tty to one exact remote tmux session.
package terminalclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/attention"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminal"
	"github.com/charmbracelet/x/ansi"
	"github.com/coder/websocket"
	"github.com/muesli/cancelreader"
	"golang.org/x/term"
)

var errDimensions = errors.New("terminal size must be 20–1024 columns and 5–512 rows; detached, work continues")
var errDetached = errors.New("terminal detached")

// ErrClientEnded matches a stage's ReconnectRequired frame after Hello.
var ErrClientEnded = errors.New("the host ended the terminal connection")

// ErrDisconnected is a lost stream after its terminal greeting.
var ErrDisconnected = errors.New("terminal connection ended; work may continue")

type clientEnded struct{ frame terminal.ErrorFrame }

func (err clientEnded) Error() string { return err.frame.Message }
func (err clientEnded) Unwrap() error { return ErrClientEnded }

// ErrCloseRequested gives the direct caller the tty for a local confirmation.
var ErrCloseRequested = errors.New("close requested")

// ErrOpeningRevoked leaves the exact destination unopened after a focus loss.
var ErrOpeningRevoked = errors.New("terminal opening lost focus")

// DraftRequested gives the direct caller the tty for a fresh or seeded form.
type DraftRequested struct {
	Clone   bool
	ignored bool
}

func (DraftRequested) Error() string { return "session draft requested" }

// Result keeps optional notification failures separate from terminal ownership.
type Result struct {
	Err               error
	RestoreErr        error
	NotificationErr   error
	EarlyInputIgnored bool
	ReviewInput       *ReviewInput
}

// Run owns one exact terminal visit. Notification failures remain secondary.
// The caller holds input and output as ttys.
func Run(ctx context.Context, client *fleetclient.Client, target fleetclient.RawTerminalTarget, input, output *os.File) Result {
	return RunAfterReview(ctx, client, target, input, output, nil)
}

// RunAfterReview returns the tty to the same guest, consuming any unfinished
// paste or key from the review before accepting input for the new connection.
func RunAfterReview(ctx context.Context, client *fleetclient.Client, target fleetclient.RawTerminalTarget, input, output *os.File, prior *ReviewInput) Result {
	return run(ctx, client, target, input, output, stageOptions{reservePrefix: true, review: prior})
}

// RunOpening accepts a direct launch handoff whose terminal still reports focus.
func RunOpening(ctx context.Context, client *fleetclient.Client, target fleetclient.RawTerminalTarget, input, output *os.File, prior *ReviewInput) Result {
	return run(ctx, client, target, input, output, stageOptions{opening: true, reservePrefix: true, review: prior})
}

// RunStage reports stage presentation and a rejected resize to the compositor.
func RunStage(ctx context.Context, client *fleetclient.Client, target fleetclient.RawTerminalTarget, input, output *os.File, navigation *compositor.NavWire, opening bool, onPresent func() error, onResizeRejected func(bool) error) Result {
	return run(ctx, client, target, input, output, stageOptions{navigation: navigation, opening: opening, onPresent: onPresent, onResizeRejected: onResizeRejected, reservePrefix: true})
}

// RunReaderStage transports keys already interpreted by the managed reader.
func RunReaderStage(ctx context.Context, client *fleetclient.Client, target fleetclient.RawTerminalTarget, input, output *os.File, onReady func() error) Result {
	return run(ctx, client, target, input, output, stageOptions{onReady: onReady})
}

type stageOptions struct {
	navigation       *compositor.NavWire
	opening          bool
	reservePrefix    bool
	review           *ReviewInput
	park             func([]byte, bool) (compositor.NavKey, bool, error)
	firstPaint       func(func() error) error
	onReady          func() error
	onPresent        func() error
	onResizeRejected func(bool) error
}

type inputRead struct {
	body []byte
	err  error
}

// The tty reader classifies early input before the first frame. A paste or
// escape sequence started early keeps that owner through its last byte.
type inputGate struct {
	mu      sync.Mutex
	resume  func([]byte) ([]byte, bool)
	onBlur  func()
	ignored bool
	keys    visitKeys
}

func (g *inputGate) read(body []byte) []byte {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.resume != nil {
		work, ignored := g.resume(body)
		g.ignored = g.ignored || ignored
		return work
	}
	g.keys.scanOwned(body, func(token inputToken) bool {
		g.ignored = g.ignored || token.typeahead()
		if token.kind == focusOut && g.onBlur != nil {
			g.onBlur()
		}
		return false
	})
	return nil
}

func (g *inputGate) presented() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.resume != nil {
		return false
	}
	g.resume = g.keys.resume()
	g.ignored = g.ignored || len(g.keys.framing) == 1
	return g.ignored
}

func run(ctx context.Context, client *fleetclient.Client, target fleetclient.RawTerminalTarget, input, output *os.File, stage stageOptions) (result Result) {
	if stage.review == nil {
		stage.review = &ReviewInput{}
	}
	returningTTY := stage.reservePrefix && stage.navigation == nil
	if returningTTY {
		stage.review.earlyY = false
		stage.review.resetWorkCounts()
		defer func() { result.ReviewInput = stage.review }()
	}
	directOpening := stage.opening && stage.navigation == nil
	var original *term.State
	if directOpening {
		defer func() {
			// Even failure before entering raw mode returns the transferred focus mode.
			if original == nil {
				if _, err := io.WriteString(output, ansi.ResetModeFocusEvent); err != nil {
					result.RestoreErr = errors.Join(result.RestoreErr, err)
				}
			}
		}()
	}
	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)
	defer signal.Stop(resized)
	columns, rows, err := term.GetSize(int(output.Fd()))
	if err != nil {
		return Result{Err: errors.New("cannot measure terminal")}
	}
	if !terminal.ValidSize(columns, rows) {
		return Result{Err: errDimensions}
	}
	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	var revokeOpening func()
	if directOpening {
		opening, revoke := context.WithCancelCause(ctx)
		ctx = opening
		defer revoke(nil)
		defer func() {
			if context.Cause(opening) == ErrOpeningRevoked {
				result.Err = ErrOpeningRevoked
			}
		}()
		revokeOpening = func() { revoke(ErrOpeningRevoked) }
		if stage.review.blurred {
			revokeOpening()
		}
	}
	presented := make(chan struct{})
	acknowledged := make(chan error, 1)
	go func(visit context.Context) {
		acknowledged <- acknowledgeVisit(visit, client, target.Reference.Encode(), presented)
	}(ctx)
	defer func() {
		// The visit owns the notification request. Slow hub I/O must not
		// retain the tty on detach or before a local close review.
		cancel()
		err := <-acknowledged
		select {
		case <-presented:
			result.NotificationErr = err
		default:
		}
	}()
	original, err = term.MakeRaw(int(input.Fd()))
	if err != nil {
		return Result{Err: errors.New("cannot enter raw terminal mode")}
	}
	defer func() {
		// The remote program may have enabled presentation modes before transport loss.
		_, writeErr := io.WriteString(output, ansi.ResetStyle+ansi.ResetModeCursorKeys+ansi.KeypadNumericMode+
			ansi.ResetModeFocusEvent+ansi.ShowCursor+ansi.ResetModeMouseNormal+ansi.ResetModeMouseButtonEvent+
			ansi.ResetModeMouseAnyEvent+ansi.ResetModeMouseExtSgr+ansi.ResetModeBracketedPaste+ansi.ResetModeLightDark+
			ansi.ResetModifyOtherKeys+ansi.ResetModeLeftRightMargin+ansi.SetTopBottomMargins(0, 0)+ansi.ResetModeAltScreenSaveCursor)
		restoreErr := term.Restore(int(input.Fd()), original)
		if writeErr != nil || restoreErr != nil {
			result.RestoreErr = errors.Join(result.RestoreErr, errors.New("terminal restoration failed"))
		}
	}()
	gate := inputGate{keys: stage.review.takeFraming(), onBlur: revokeOpening}
	reads := make(chan inputRead)
	var join func() []byte
	startReading := func() error {
		reader, err := cancelreader.NewReader(input)
		if err != nil {
			return errors.New("cannot acquire cancellable terminal input")
		}
		inputCtx, stopInput := context.WithCancel(ctx)
		done := make(chan struct{})
		var queued []byte
		go func() {
			defer close(done)
			for {
				buffer := make([]byte, 32*1024)
				n, err := reader.Read(buffer)
				body := gate.read(buffer[:n])
				if len(body) != 0 || err != nil {
					select {
					case reads <- inputRead{body, err}:
					case <-inputCtx.Done():
						queued = body
						return
					}
				}
				if err != nil {
					return
				}
			}
		}()
		join = func() []byte {
			stopInput()
			reader.Cancel()
			<-done
			reader.Close()
			join = nil
			return queued
		}
		return nil
	}
	defer func() {
		var queued []byte
		var ignored bool
		if join != nil {
			queued = join()
		}
		if returningTTY {
			// Before first paint, fragments belong to the opening gate.
			// After first paint, the route already holds the live decoder.
			if gate.keys.incomplete() {
				stage.review.keys = gate.keys
			}
			parked, err := stage.review.Park(context.WithoutCancel(ctx), input, queued)
			if err != nil && !errors.Is(err, io.EOF) {
				result.RestoreErr = errors.Join(result.RestoreErr, err)
			}
			if draft, ok := errors.AsType[DraftRequested](result.Err); ok {
				ignored = parked.Ignored || draft.ignored
			}
			if !errors.Is(result.Err, ErrCloseRequested) {
				stage.review.earlyY = false
			}
		}
		result.EarlyInputIgnored = gate.ignored || ignored
	}()
	if err := startReading(); err != nil {
		return Result{Err: err}
	}
	if directOpening {
		stage.firstPaint = func(paint func() error) error {
			join()
			// Classify kernel typeahead on either side of the exact write,
			// with no live reader or destination grant during the drain.
			drain := func() error {
				return drainTTY(ctx, int(input.Fd()), func(b []byte) { gate.read(b) })
			}
			if err := drain(); err != nil {
				return err
			}
			if err := paint(); err != nil {
				return err
			}
			if err := drain(); err != nil {
				return err
			}
			gate.presented()
			return startReading()
		}
	}
	// The browser moves physical focus before requesting a park. Its new
	// reader must wait for this boundary before it can acquire a lease.
	stage.park = func(tail []byte, closeReview bool) (compositor.NavKey, bool, error) {
		ignored := stage.review.discard(tail)
		parked, err := stage.review.Park(ctx, input, join())
		if err != nil {
			return 0, false, err
		}
		clear := !stage.review.keys.incomplete()
		if !clear {
			// Even after a refused handoff this discarded frame must finish
			// in the input gate. Its suffix must never reach the guest.
			gate.keys, stage.review.keys = stage.review.keys, visitKeys{}
			if gate.resume != nil {
				gate.resume = gate.keys.resume()
			}
		}
		ack := compositor.NavParked
		if !clear {
			ack = compositor.NavParkUncertain
		}
		if closeReview && stage.review.earlyY {
			ack = compositor.NavParkEarlyConfirm
		}
		stage.review.earlyY = false
		return ack, ignored || parked.Ignored, startReading()
	}
	initial := terminal.Resize{Columns: columns, Rows: rows}
	connection, failure := client.OpenTerminal(ctx, target, initial)
	if failure != nil {
		return Result{Err: failure}
	}
	defer connection.CloseNow()
	columns, rows, err = term.GetSize(int(output.Fd()))
	if err != nil || !terminal.ValidSize(columns, rows) {
		return Result{Err: errDimensions}
	}
	onPresent := stage.onPresent
	stage.onPresent = func() error {
		close(presented)
		if onPresent != nil {
			return onPresent()
		}
		return nil
	}
	result.Err = stream(ctx, connection, output, columns, rows, target.Live == nil || initial.Columns != columns || initial.Rows != rows, resized, reads, &gate, stage)
	return result
}

// acknowledgeVisit acknowledges the hub row read at entry, its episode and
// pending ready generation, once the visit has shown output. The read runs
// concurrently with dialing and never delays output. If the pane or agent was
// replaced since, the hub's record changed and it ignores the stale capture.
func acknowledgeVisit(ctx context.Context, client *fleetclient.Client, encodedRef string, presented <-chan struct{}) error {
	state, err := client.NotificationState(ctx)
	if err != nil {
		return err
	}
	select {
	case <-presented:
	case <-ctx.Done():
		return ctx.Err()
	}
	for _, machine := range state.Machines {
		for _, row := range machine.Sessions {
			if row.Ref != encodedRef {
				continue
			}
			if row.Episode == 0 && row.ReadyGeneration == 0 {
				return nil
			}
			return client.NotificationHandled(ctx, attention.Handled{Slot: row.Slot, Episode: row.Episode, ReadyGeneration: row.ReadyGeneration})
		}
	}
	return nil
}

// stream cancels and joins both readers before returning ownership of stdin.
// It reports presentation after the first nonempty output is written.
func stream(ctx context.Context, connection *websocket.Conn, output *os.File, columns, rows int, sendInitialResize bool, resized <-chan os.Signal, reads <-chan inputRead, gate *inputGate, stage stageOptions) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	connection.SetReadLimit(terminal.MaximumFrameBytes)
	if sendInitialResize {
		if err := write(ctx, connection, websocket.MessageText, terminal.EncodeResize(columns, rows)); err != nil {
			return err
		}
	}
	helloContext, cancelHello := context.WithTimeout(ctx, fleetclient.Timeout)
	kind, body, err := connection.Read(helloContext)
	cancelHello()
	if err != nil {
		return errors.New("terminal connection ended before ready")
	}
	if kind != websocket.MessageText {
		return errors.New("invalid terminal greeting")
	}
	switch frame := terminal.ParseServerText(body).(type) {
	case terminal.Hello:
		if stage.onReady != nil {
			if err := stage.onReady(); err != nil {
				return err
			}
		}
	case terminal.Failure:
		return errors.New(frame.Error.Message)
	default:
		return errors.New("invalid terminal greeting")
	}
	type event struct {
		kind websocket.MessageType
		body []byte
		err  error
	}
	outputs := make(chan event)
	var workers sync.WaitGroup
	workers.Add(1)
	go func() {
		defer workers.Done()
		for {
			kind, body, err := connection.Read(ctx)
			select {
			case outputs <- event{kind: kind, body: body, err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	defer func() { cancel(); connection.CloseNow(); workers.Wait() }()
	rejected := false
	size := func() (int, int, error) { return term.GetSize(int(output.Fd())) }
	resize := func(width, height int, err error) error {
		if err != nil {
			return errors.New("cannot measure terminal; detached")
		}
		if !terminal.ValidSize(width, height) {
			return errDimensions
		}
		if width == columns && height == rows {
			return nil
		}
		if err := write(ctx, connection, websocket.MessageText, terminal.EncodeResize(width, height)); err != nil {
			return err
		}
		columns, rows = width, height
		if rejected && stage.onResizeRejected != nil {
			rejected = false
			return stage.onResizeRejected(false)
		}
		return nil
	}
	keys := &stage.review.keys
	route := stageNavigation{wire: stage.navigation, park: stage.park}
	type verdict struct {
		compositor.NavDecision
		err error
	}
	var decisions <-chan verdict
	if stage.navigation != nil {
		incoming := make(chan verdict)
		decisions = incoming
		workers.Go(func() {
			for {
				decision, err := stage.navigation.Receive()
				select {
				case incoming <- verdict{decision, err}:
				case <-ctx.Done():
					return
				}
				if err != nil {
					return
				}
			}
		})
		defer stage.navigation.Close()
	}
	forward := func(body []byte) error {
		if len(body) == 0 {
			return nil
		}
		return write(ctx, connection, websocket.MessageBinary, body)
	}
	detach := func(err error) error {
		return errors.Join(err, forward(route.releaseHeld()), write(ctx, connection, websocket.MessageText, terminal.EncodeDetach()))
	}
	present := func(body []byte) error {
		if ctx.Err() != nil {
			return errDetached
		}
		if stage.firstPaint != nil {
			// Relinquish the temporary focus mode in the first admitted write.
			// The exact renderer's own mode changes take precedence.
			body = append([]byte(ansi.ResetModeFocusEvent), body...)
		}
		paint := func() error {
			if n, err := output.Write(body); err != nil || n != len(body) {
				return errors.New("terminal output unavailable")
			}
			return nil
		}
		if stage.firstPaint != nil {
			if err := stage.firstPaint(paint); err != nil {
				return err
			}
			stage.firstPaint = nil
		} else {
			// A failed write never admits the browser or ordinary visit.
			if err := paint(); err != nil {
				return err
			}
			if gate.presented() && route.wire != nil {
				if err := route.ignored(); err != nil {
					return err
				}
			}
		}
		if stage.onPresent != nil {
			err := stage.onPresent()
			stage.onPresent = nil
			return err
		}
		return nil
	}
	var openingFrame []byte
	framing := time.NewTimer(time.Hour)
	framing.Stop()
	defer framing.Stop()
	var frameTimeout <-chan time.Time
	inputClosed := false
	for {
		input, incomingOutput := reads, (<-chan event)(outputs)
		if route.pending != nil || inputClosed {
			input = nil
		}
		if openingFrame != nil {
			incomingOutput = nil
		}
		deadline := keys.deadline
		if deadline.IsZero() {
			frameTimeout = nil
		} else {
			framing.Reset(time.Until(deadline))
			frameTimeout = framing.C
		}
		select {
		case decision := <-decisions:
			if decision.err != nil {
				return errors.New("desktop keyboard connection ended")
			}
			if openingFrame != nil && decision.Lifetime == 0 {
				if decision.Verdict != compositor.NavResume {
					return detach(nil)
				}
				if err := present(openingFrame); err != nil {
					return err
				}
				openingFrame, route.pending = nil, nil
				continue
			}
			leaving, err := route.decide(keys, decision.NavDecision, forward)
			if leaving || err != nil || inputClosed && route.pending == nil {
				return detach(err)
			}
		case <-ctx.Done():
			return errDetached
		case <-resized:
			if err := resize(size()); err != nil {
				return err
			}
		case event := <-incomingOutput:
			if event.err != nil {
				if ctx.Err() != nil {
					return errDetached
				}
				var transport *net.OpError
				switch status := websocket.CloseStatus(event.err); status {
				case websocket.StatusNormalClosure, websocket.StatusGoingAway, websocket.StatusNoStatusRcvd:
					return ErrDisconnected
				case -1:
					if errors.Is(event.err, io.EOF) || errors.Is(event.err, io.ErrUnexpectedEOF) || errors.As(event.err, &transport) {
						return ErrDisconnected
					}
					if errors.Is(event.err, websocket.ErrMessageTooBig) {
						return errors.New("terminal response exceeds the size limit")
					}
					return errors.New("invalid terminal stream; work may continue")
				default:
					return fmt.Errorf("terminal protocol error (websocket %d); work may continue", status)
				}
			}
			if event.kind == websocket.MessageBinary {
				if len(event.body) == 0 {
					continue
				}
				if stage.opening && stage.navigation != nil && stage.onPresent != nil {
					openingFrame = event.body
					if err := route.request(compositor.NavReady, inputToken{}); err != nil {
						return err
					}
				} else if err := present(event.body); err != nil {
					return err
				}
				continue
			}
			switch frame := terminal.ParseServerText(event.body).(type) {
			case terminal.Presence:
			case terminal.OpenLink:
				if stage.onPresent == nil {
					command := applicationLink(ctx, frame.URL)
					if command != nil && command.Start() == nil {
						go func() { _ = command.Wait() }()
					}
				}
			case terminal.ResizeRejected:
				if frame.Columns != columns || frame.Rows != rows {
					continue
				}
				rejected = true
				if stage.onResizeRejected != nil {
					if err := stage.onResizeRejected(true); err != nil {
						return err
					}
				}
			case terminal.Failure:
				if frame.Error.Code == terminal.ErrorReconnectRequired {
					return clientEnded{frame.Error}
				}
				return errors.New(frame.Error.Message)
			case terminal.Hello:
				return errors.New("unexpected terminal greeting")
			default:
				return errors.New("invalid terminal response")
			}
		case event := <-input:
			var inputErr error
			inputClosed = event.err != nil
			if inputClosed && !errors.Is(event.err, io.EOF) {
				inputErr = errors.New("terminal input unavailable")
			}
			if stage.reservePrefix {
				leaving, err := route.read(keys, event.body, false, forward)
				if inputClosed && err == nil && route.pending == nil {
					err = forward(keys.flushFraming())
				}
				if leaving || err != nil || inputClosed && route.pending == nil {
					if stage.navigation == nil {
						ignored := stage.review.discard(route.tail)
						if draft, ok := errors.AsType[DraftRequested](err); ok {
							draft.ignored = ignored
							err = draft
						}
					}
					return detach(errors.Join(inputErr, err))
				}
				continue
			}
			if err := forward(event.body); err != nil {
				return errors.Join(inputErr, err)
			}
			if inputClosed {
				return detach(inputErr)
			}
		case <-frameTimeout:
			leaving, err := route.read(keys, nil, true, forward)
			if leaving || err != nil {
				return detach(err)
			}
		}
	}
}

func write(ctx context.Context, connection *websocket.Conn, kind websocket.MessageType, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if connection.Write(ctx, kind, body) != nil {
		return errors.New("terminal write unconfirmed; not repeated")
	}
	return nil
}
