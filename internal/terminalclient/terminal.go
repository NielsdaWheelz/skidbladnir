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

// Result keeps optional notification failures separate from terminal ownership.
type Result struct {
	Err             error
	RestoreErr      error
	NotificationErr error
}

// Run owns one exact terminal visit. Notification failures remain secondary.
// The caller holds input and output as ttys.
func Run(ctx context.Context, client *fleetclient.Client, target fleetclient.RawTerminalTarget, input, output *os.File) Result {
	return run(ctx, client, target, input, output, nil, nil, nil, true)
}

// RunStage reports stage presentation and a rejected resize to the compositor.
func RunStage(ctx context.Context, client *fleetclient.Client, target fleetclient.RawTerminalTarget, input, output *os.File, onReady, onPresent func() error, onResizeRejected func(bool) error) Result {
	return run(ctx, client, target, input, output, onReady, onPresent, onResizeRejected, true)
}

// RunReaderStage transports keys already interpreted by the managed reader.
func RunReaderStage(ctx context.Context, client *fleetclient.Client, target fleetclient.RawTerminalTarget, input, output *os.File, onReady func() error) Result {
	return run(ctx, client, target, input, output, onReady, nil, nil, false)
}

func run(ctx context.Context, client *fleetclient.Client, target fleetclient.RawTerminalTarget, input, output *os.File, onReady, onPresent func() error, onResizeRejected func(bool) error, reservePrefix bool) (result Result) {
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
	presented := make(chan struct{})
	acknowledged := make(chan error, 1)
	readCtx, stopRead := context.WithCancel(context.WithoutCancel(ctx))
	defer stopRead()
	go func() { acknowledged <- acknowledgeVisit(readCtx, client, target.Reference.Encode(), presented) }()
	defer func() {
		cancel()
		select {
		case <-presented:
		default:
			stopRead() // No output was shown, so the hub row cannot be acknowledged.
		}
		result.NotificationErr = <-acknowledged
	}()
	connection, failure := client.OpenTerminal(ctx, target)
	if failure != nil {
		return Result{Err: failure}
	}
	defer connection.CloseNow()
	columns, rows, err = term.GetSize(int(output.Fd()))
	if err != nil {
		return Result{Err: errors.New("cannot measure terminal")}
	}
	if !terminal.ValidSize(columns, rows) {
		return Result{Err: errDimensions}
	}
	original, err := term.MakeRaw(int(input.Fd()))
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
			result.RestoreErr = errors.New("terminal restoration failed")
		}
	}()
	result.Err = stream(ctx, connection, input, output, columns, rows, resized, onReady, func() error {
		close(presented)
		if onPresent != nil {
			return onPresent()
		}
		return nil
	}, onResizeRejected, reservePrefix)
	return result
}

// acknowledgeVisit acknowledges the hub row read at entry, its episode and
// pending ready generation, once the visit has shown output. The read runs
// concurrently with dialing and never delays output. If the pane or agent was
// replaced since, the hub's record changed and it ignores the stale capture.
func acknowledgeVisit(ctx context.Context, client *fleetclient.Client, encodedRef string, presented <-chan struct{}) error {
	state, err := client.NotificationState(ctx)
	select {
	case <-presented:
	case <-ctx.Done():
		return nil
	}
	if err != nil {
		return err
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
func stream(ctx context.Context, connection *websocket.Conn, input, output *os.File, columns, rows int, resized <-chan os.Signal, onReady, onPresent func() error, onResizeRejected func(bool) error, reservePrefix bool) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	connection.SetReadLimit(terminal.MaximumFrameBytes)
	if err := write(ctx, connection, websocket.MessageText, terminal.EncodeResize(columns, rows)); err != nil {
		return err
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
		if onReady != nil {
			if err := onReady(); err != nil {
				return err
			}
		}
	case terminal.Failure:
		return errors.New(frame.Error.Message)
	default:
		return errors.New("invalid terminal greeting")
	}
	reader, err := cancelreader.NewReader(input)
	if err != nil {
		return errors.New("cannot acquire cancellable terminal input")
	}
	type event struct {
		kind websocket.MessageType
		body []byte
		err  error
	}
	inputs := make(chan event)
	outputs := make(chan event)
	var workers sync.WaitGroup
	workers.Add(2)
	go func() {
		defer workers.Done()
		for {
			buffer := make([]byte, 32*1024)
			n, err := reader.Read(buffer)
			select {
			case inputs <- event{body: buffer[:n], err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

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
	defer func() { cancel(); reader.Cancel(); connection.CloseNow(); workers.Wait(); reader.Close() }()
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
		if rejected && onResizeRejected != nil {
			rejected = false
			return onResizeRejected(false)
		}
		return nil
	}
	var keys visitKeys
	framing := time.NewTimer(time.Hour)
	framing.Stop()
	defer framing.Stop()
	var frameTimeout <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return errDetached
		case <-resized:
			if err := resize(size()); err != nil {
				return err
			}
		case event := <-outputs:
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
				if len(event.body) > 0 {
					if _, err := output.Write(event.body); err != nil {
						return errors.New("terminal output unavailable")
					}
					if onPresent != nil {
						if err := onPresent(); err != nil {
							return err
						}
						onPresent = nil
					}
				}
				continue
			}
			switch frame := terminal.ParseServerText(event.body).(type) {
			case terminal.Presence:
			case terminal.OpenLink:
				if onPresent == nil {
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
				if onResizeRejected != nil {
					if err := onResizeRejected(true); err != nil {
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
		case event := <-inputs:
			var inputErr error
			if event.err != nil && !errors.Is(event.err, io.EOF) {
				inputErr = errors.New("terminal input unavailable")
			}
			forwarded, detach := event.body, false
			if reservePrefix {
				forwarded, detach = keys.read(event.body, time.Now())
				if event.err != nil && !detach {
					forwarded = append(forwarded, keys.finish()...)
				}
			}
			if len(forwarded) != 0 {
				if err := write(ctx, connection, websocket.MessageBinary, forwarded); err != nil {
					return errors.Join(inputErr, err)
				}
			}
			if detach || event.err != nil {
				return errors.Join(inputErr, write(ctx, connection, websocket.MessageText, terminal.EncodeDetach()))
			}
			if keys.deadline.IsZero() {
				frameTimeout = nil
			} else {
				framing.Reset(time.Until(keys.deadline))
				frameTimeout = framing.C
			}
		case <-frameTimeout:
			frameTimeout = nil
			if bytes := keys.expire(); len(bytes) != 0 {
				if err := write(ctx, connection, websocket.MessageBinary, bytes); err != nil {
					return err
				}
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
