package sessionui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalclient"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/cancelreader"
)

type readerTerminal struct {
	savedOnly     bool
	program       *tea.Program
	loan          *readerTerminalLoan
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
	if err := t.acquireInput(); err != nil {
		return err
	}
	return t.program.RestoreTerminal()
}

type readerTerminalLoan struct {
	source   navManaged
	target   fleetclient.RawTerminalTarget
	progress string
	ignored  bool
	revoked  bool
}

type readerTerminalReleased struct {
	loan *readerTerminalLoan
	err  error
}

type readerTerminalEnded struct {
	terminalclient.Result
	source navManaged
	target fleetclient.RawTerminalTarget
}

func RunManaged(ctx context.Context, client *fleetclient.Client, ref fleetclient.Reference, row *fleetclient.Session, input, output *os.File) error {
	tty := &readerTerminal{input: input, output: output, fd: input.Fd(), reviewInput: new(terminalclient.ReviewInput), savedOnly: row == nil}
	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGHUP)
	m := &model{ctx: ctx, client: client, readerTTY: tty, inputTTY: tty, cursor: -1,
		ground: terminalGround(output)}
	m.initRoster()
	if row == nil {
		p := m.reader(ref, "", "", "")
		tty.savedOnly = false
		if p.localUnavailable || p.local.Recipient == nil {
			cancel()
			m.closeReaders()
			return errors.New("host unavailable · no saved reader for this exact pane")
		}
		r := p.local.Recipient
		p.name, p.profile = r.Name, r.Profile
		p.latestFailure = "offline"
		p.note = len(p.local.Note) != 0 || len(p.local.NoteAttachments) != 0
		m.managed = p
	} else {
		m.managed = m.readerForSession(&fleetclient.Row{Session: *row})
	}
	if err := tty.acquireInput(); err != nil {
		cancel()
		m.closeReaders()
		return err
	}
	m.recapFocus = startDesktopReviewFocus(ctx, client)
	m.navOutput = &paneOutput{File: output}
	tty.program = tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(tty), tea.WithOutput(m.navOutput), tea.WithColorProfile(m.ground.profile))
	_, err := tty.program.Run()
	m.recapFocus.close()
	cancel()
	tty.done.Wait()
	m.closeReaders()
	return errors.Join(err, tty.err, tty.Close())
}

// Release only the terminal. The event loop stays alive to settle outstanding
// reader writes while the native client owns input and output.
func (m *model) directTerminal(target fleetclient.RawTerminalTarget) tea.Cmd {
	tty := m.readerTTY
	if err := tty.Close(); err != nil {
		tty.err = err
		return tea.Quit
	}
	if m.nav == nil {
		return m.lendReaderTerminal(target, nil, tty.program.ReleaseTerminal())
	}
	name := target.Handle()
	if row := m.rowForReference(target.Reference); row != nil && row.Session.Name != "" {
		name = displaytext.SingleLine(row.Session.Name)
	}
	source, current := m.currentPaneBinding().(navManaged)
	if !current {
		tty.err = errors.New("the reader that yielded has ended")
		return tea.Quit
	}
	loan := &readerTerminalLoan{source: source, target: target, progress: "opening " + name + " · input paused"}
	tty.loan, m.nav = loan, nil
	// The model must discard messages already decoded from the departing read
	// while ReleaseTerminal joins that reader.
	released := make(chan readerTerminalReleased, 1)
	m.navOutput.lendingFocus.Store(true)
	tty.done.Go(func() {
		err := tty.program.ReleaseTerminal()
		m.navOutput.lendingFocus.Store(false)
		released <- readerTerminalReleased{loan, err}
	})
	return func() tea.Msg { return <-released }
}

func (m *model) lendReaderTerminal(target fleetclient.RawTerminalTarget, loan *readerTerminalLoan, releaseErr error) tea.Cmd {
	tty, p := m.readerTTY, m.managed
	if loan != nil {
		tty.loan = nil
		if releaseErr == nil && (loan.revoked || !m.samePaneReader(loan.source)) {
			releaseErr = errors.New("session opening canceled")
		}
	}
	if releaseErr != nil {
		if p == nil {
			_, resetErr := tty.output.WriteString(ansi.ResetModeFocusEvent)
			tty.err = errors.Join(releaseErr, resetErr)
			return tea.Quit
		}
		message := reviewError(releaseErr)
		if loan != nil && loan.ignored {
			message += " · early input ignored"
		}
		p.fail(message)
		tty.reviewTail = tty.reviewInput.ReturnToWork()
		if err := tty.restore(); err != nil {
			tty.err = err
			return tea.Quit
		}
		return nil
	}
	source := m.currentPaneBinding().(navManaged)
	if loan != nil {
		if _, err := fmt.Fprintln(tty.output, loan.progress); err != nil {
			tty.err = err
			return tea.Quit
		}
	}
	p.sendAfterEdit = nil
	p.drag = false
	p.retireCheckout()
	m.leaveClose()
	if r := m.recapFocus; r != nil {
		r.event, r.focused = 0, false
		r.show(reviewFocusTarget{})
	}
	return m.runReaderTerminal(source, target, loan, tty.reviewInput)
}

func (m *model) runReaderTerminal(source navManaged, target fleetclient.RawTerminalTarget, loan *readerTerminalLoan, prior *terminalclient.ReviewInput) tea.Cmd {
	tty := m.readerTTY
	m.terminalLent = true
	done := make(chan readerTerminalEnded, 1)
	tty.done.Go(func() {
		var result terminalclient.Result
		if loan != nil {
			result = terminalclient.RunHandoff(m.ctx, m.client, target, tty.input, tty.output, prior)
			result.EarlyInputIgnored = result.EarlyInputIgnored || loan.ignored
		} else {
			result = terminalclient.RunAfterReview(m.ctx, m.client, target, tty.input, tty.output, prior)
		}
		done <- readerTerminalEnded{Result: result, source: source, target: target}
	})
	return func() tea.Msg { return <-done }
}

func (m *model) restoreReaderTerminal(result readerTerminalEnded) tea.Cmd {
	tty := m.readerTTY
	p := m.managed
	m.terminalLent = false
	if errors.Is(result.Err, terminalclient.ErrCloseRequested) && result.RestoreErr == nil {
		result.Err = nil
		if m.samePaneReader(result.source) {
			d := p.closeViewedSession(&result.target)
			if d != nil && d.here(m) {
				d.input, d.released = result.ReviewInput, true
				d.resumeLoan = func() tea.Cmd {
					if m.samePaneReader(result.source) {
						return m.runReaderTerminal(result.source, result.target, nil, d.input)
					}
					return nil
				}
				return m.previewClose(d)
			}
			if d != nil {
				m.leaveClose()
			}
		}
		m.fail("session changed")
	}
	if result.ReviewInput != nil {
		tty.reviewInput = result.ReviewInput
	}
	tty.reviewTail = tty.reviewInput.ReturnToWork()
	if err := tty.restore(); err != nil {
		tty.err = err
		return tea.Quit
	}
	if p == nil {
		return tea.Quit
	}
	if err := errors.Join(result.Err, result.RestoreErr); err != nil {
		message := reviewError(err)
		if result.EarlyInputIgnored {
			message += " · early input ignored"
		}
		p.fail(message)
	} else if result.EarlyInputIgnored {
		p.fail("early input ignored")
	} else if result.NotificationErr != nil {
		p.fail("notifications unavailable")
	}
	return m.resumeReader(p)
}
