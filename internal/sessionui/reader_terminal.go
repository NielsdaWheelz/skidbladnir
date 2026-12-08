package sessionui

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"sync"
	"syscall"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalclient"
	"github.com/muesli/cancelreader"
)

type readerTerminal struct {
	program       *tea.Program
	input, output *os.File
	fd            uintptr
	inputMu       sync.RWMutex
	source        cancelreader.CancelReader
	reviewInput   *terminalclient.ReviewInput
	reviewTail    func([]byte) []byte
	done          sync.WaitGroup
	err           error
}

// Supply Bubble Tea's term.File interface so it owns raw mode and decoding.
// Skid owns the cancellable read. Giving Bubble Tea the named os.File would
// allocate a poll descriptor it abandons when RestoreTerminal replaces its reader.
func (t *readerTerminal) Fd() uintptr                 { return t.fd }
func (t *readerTerminal) Write(b []byte) (int, error) { return t.input.Write(b) }

func (t *readerTerminal) Read(b []byte) (int, error) {
	t.inputMu.RLock()
	defer t.inputMu.RUnlock()
	if t.source == nil {
		return 0, cancelreader.ErrCanceled
	}
	for {
		n, err := t.source.Read(b)
		if n == 0 {
			return n, err
		}
		if t.reviewTail != nil {
			n = copy(b, t.reviewTail(b[:n]))
		}
		if n > 0 || err != nil {
			t.reviewInput.Track(b[:n])
			return n, err
		}
	}
}

func (t *readerTerminal) acquireInput() error {
	t.inputMu.Lock()
	defer t.inputMu.Unlock()
	var err error
	t.source, err = cancelreader.NewReader(t.input)
	return err
}

// Acquisition and release are serialized by the owning event loop. Cancel
// first, then wait for any physical read to leave the poller before closing it.
func (t *readerTerminal) Close() error {
	source := t.source
	if source == nil {
		return nil
	}
	source.Cancel()
	t.inputMu.Lock()
	defer t.inputMu.Unlock()
	t.source = nil
	return source.Close()
}

func (t *readerTerminal) restore() error {
	t.reviewTail = t.reviewInput.ReturnToWork()
	if err := t.acquireInput(); err != nil {
		return err
	}
	return t.program.RestoreTerminal()
}

// RunManaged opens the chat directly, without a browser compositor.
func RunManaged(ctx context.Context, client *fleetclient.Client, row fleetclient.Session, input, output *os.File) error {
	tty := &readerTerminal{input: input, output: output, fd: input.Fd(), reviewInput: new(terminalclient.ReviewInput)}
	if err := tty.acquireInput(); err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGHUP)
	m := &model{ctx: ctx, client: client, standalone: true, inputTTY: tty, cursor: -1, ground: terminalGround(output)}
	m.initRoster()
	m.tenant = m.readerForSession(&fleetclient.Row{Session: row})
	m.recapFocus = startDesktopReviewFocus(ctx, client)
	m.navOutput = &paneOutput{File: output}
	tty.program = tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(tty), tea.WithOutput(m.navOutput), tea.WithColorProfile(m.ground.profile))
	_, err := tty.program.Run()
	m.recapFocus.close()
	cancel()
	tty.done.Wait()
	m.closeReaders()
	return errors.Join(err, m.rail.err, tty.err, tty.Close())
}
