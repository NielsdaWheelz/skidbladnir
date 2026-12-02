package sessionui

import (
	"context"
	"errors"
	"os"
	"sync"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalclient"
	"github.com/muesli/cancelreader"
)

type readerTerminal struct {
	program       *tea.Program
	input, output *os.File
	inputMu       sync.RWMutex
	source        cancelreader.CancelReader
	done          sync.WaitGroup
	err           error
}

// Supply Bubble Tea's term.File interface so it owns raw mode and decoding.
// Skid owns the cancellable read. Giving Bubble Tea the named os.File would
// allocate a poll descriptor it abandons when RestoreTerminal replaces its reader.
func (t *readerTerminal) Fd() uintptr                 { return t.input.Fd() }
func (t *readerTerminal) Write(b []byte) (int, error) { return t.input.Write(b) }

func (t *readerTerminal) Read(b []byte) (int, error) {
	t.inputMu.RLock()
	defer t.inputMu.RUnlock()
	if t.source == nil {
		return 0, cancelreader.ErrCanceled
	}
	return t.source.Read(b)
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
	if err := t.acquireInput(); err != nil {
		return err
	}
	return t.program.RestoreTerminal()
}

type readerTerminalEnded terminalclient.Result

func RunManaged(ctx context.Context, client *fleetclient.Client, ref fleetclient.Reference, row fleetclient.Session, input, output *os.File) error {
	tty := &readerTerminal{input: input, output: output}
	if err := tty.acquireInput(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	m := &model{ctx: ctx, client: client, readerTTY: tty, cursor: -1,
		ground: terminalGround(output)}
	m.initRoster()
	m.managed = m.reader(ref, row.Name, row.CWD, row.Agent.Profile)
	tty.program = tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(tty), tea.WithOutput(output), tea.WithColorProfile(m.ground.profile))
	_, err := tty.program.Run()
	cancel()
	tty.done.Wait()
	m.closeReaders()
	return errors.Join(err, tty.err, tty.Close())
}

// Release only the terminal. The event loop stays alive to settle outstanding
// reader writes while the native client owns input and output.
func (m *model) directTerminal(ref fleetclient.Reference) tea.Cmd {
	tty, p := m.readerTTY, m.managed
	if err := tty.Close(); err != nil {
		tty.err = err
		return tea.Quit
	}
	if err := tty.program.ReleaseTerminal(); err != nil {
		p.notice = "could not release the reader terminal"
		if err := tty.restore(); err != nil {
			tty.err = err
			return tea.Quit
		}
		return nil
	}
	p.sendAfterEdit = nil
	p.drag = false
	p.retireCheckout()
	m.terminalLent = true
	done := make(chan readerTerminalEnded, 1)
	tty.done.Go(func() {
		done <- readerTerminalEnded(terminalclient.Run(m.ctx, m.client, ref, tty.input, tty.output))
	})
	return func() tea.Msg { return <-done }
}

func (m *model) restoreReaderTerminal(result readerTerminalEnded) tea.Cmd {
	tty := m.readerTTY
	if err := tty.restore(); err != nil {
		tty.err = err
		return tea.Quit
	}
	p := m.managed
	if err := errors.Join(result.Err, result.RestoreErr); err != nil {
		p.notice = reviewError(err)
	} else if result.NotificationErr != nil {
		p.notice = "notifications unavailable"
	}
	m.terminalLent = false
	return m.resumeReader(p)
}
