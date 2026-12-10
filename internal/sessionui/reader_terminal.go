package sessionui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalclient"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/cancelreader"
	"golang.org/x/term"
)

type readerTerminal struct {
	ctx           context.Context
	program       *tea.Program
	input, output *os.File
	inputMu       sync.RWMutex
	source        cancelreader.CancelReader
	lease         uint64
	stopInput     context.CancelFunc
	reviewInput   *terminalclient.ReviewInput
	reviewTail    func([]byte) []byte
	painted       *atomic.Uint64
	done          sync.WaitGroup
	err           error
}

// Tea owns terminal modes and rendering, but never reads the physical tty.
type readerModes struct{ input *os.File }

func (m readerModes) Fd() uintptr                 { return m.input.Fd() }
func (m readerModes) Write(b []byte) (int, error) { return m.input.Write(b) }
func (readerModes) Read([]byte) (int, error)      { return 0, io.EOF }
func (readerModes) Close() error                  { return nil }

type acquiredInput struct {
	lease, painted uint64
	msg            tea.Msg
}

type paintedEnter struct {
	press tea.KeyPressMsg
	frame uint64
}

func (m *model) runReaderProgram() error {
	// Commands can finish after the event loop stops accepting their replies.
	locks, release := context.WithCancel(context.WithoutCancel(m.ctx))
	defer release()
	m.launchLocks = locks
	m.inputTTY.painted = &m.navOutput.statusFrame
	m.inputTTY.program = tea.NewProgram(m, tea.WithContext(m.ctx), tea.WithInput(readerModes{m.inputTTY.input}),
		tea.WithOutput(m.navOutput), tea.WithColorProfile(m.ground.profile), tea.WithFilter(m.inputTTY.admitInput))
	_, err := m.inputTTY.program.Run()
	return err
}

// The event loop must admit the concrete mouse event before Bubble Tea asks
// the last flushed view to route it. The decoder can outlive its tty lease.
func (t *readerTerminal) admitInput(_ tea.Model, msg tea.Msg) tea.Msg {
	input, ok := msg.(acquiredInput)
	if !ok {
		return msg
	}
	if input.lease != t.lease {
		return nil
	}
	switch event := input.msg.(type) {
	case error:
		t.err = event
		return tea.Quit()
	case tea.BlurMsg:
		t.reviewInput.WorkBlurHandled()
	case tea.KeyPressMsg:
		if enterKey(event.String()) {
			return paintedEnter{event, input.painted}
		}
	}
	return input.msg
}

type leasedTTY struct {
	tty      *readerTerminal
	lease    uint64
	overflow []byte
	painted  uint64
}

func (input *leasedTTY) read(b []byte) (int, uint64, error) {
	t := input.tty
	t.inputMu.RLock()
	defer t.inputMu.RUnlock()
	if t.source == nil || t.lease != input.lease {
		return 0, 0, cancelreader.ErrCanceled
	}
	if len(input.overflow) != 0 {
		n := copy(b, input.overflow)
		input.overflow = input.overflow[n:]
		return n, input.painted, nil
	}
	for {
		n, err := t.source.Read(b)
		if n == 0 {
			return n, 0, err
		}
		input.painted = t.painted.Load()
		data := b[:n]
		if t.reviewTail != nil {
			data = t.reviewTail(data)
		}
		if len(data) > 0 || err != nil {
			// Track the entire acquired read now, including a trailing fragment
			// the old decoder might never receive after this lease is retired.
			t.reviewInput.Track(data)
			n = copy(b, data)
			if n < len(data) {
				// The filter restored a retained literal prefix, so data has
				// its own allocation rather than aliasing the caller's buffer.
				input.overflow = data[n:]
			}
			return n, input.painted, err
		}
	}
}

func (t *readerTerminal) startInput() {
	ctx, cancel := context.WithCancel(t.ctx)
	t.stopInput = cancel
	lease := t.lease
	input := &leasedTTY{tty: t, lease: lease}
	go func() {
		err := input.stream(ctx, func(event uv.Event, painted uint64) {
			if msg := interactiveInput(event); msg != nil {
				t.program.Send(acquiredInput{lease, painted, msg})
			} else if ctx.Err() == nil {
				t.program.Send(event)
			}
		})
		if err != nil && ctx.Err() == nil && !errors.Is(err, io.EOF) && !errors.Is(err, cancelreader.ErrCanceled) {
			t.program.Send(acquiredInput{lease: lease, msg: err})
		}
	}()
}

func interactiveInput(event uv.Event) tea.Msg {
	switch e := event.(type) {
	case uv.KeyPressEvent:
		return tea.KeyPressMsg(e)
	case uv.KeyReleaseEvent:
		return tea.KeyReleaseMsg(e)
	case uv.PasteEvent:
		return tea.PasteMsg(e)
	case uv.MouseClickEvent:
		return tea.MouseClickMsg(e)
	case uv.MouseMotionEvent:
		return tea.MouseMotionMsg(e)
	case uv.MouseReleaseEvent:
		return tea.MouseReleaseMsg(e)
	case uv.MouseWheelEvent:
		return tea.MouseWheelMsg(e)
	case uv.FocusEvent:
		return tea.FocusMsg(e)
	case uv.BlurEvent:
		return tea.BlurMsg(e)
	}
	return nil
}

func (t *readerTerminal) acquireInput() error {
	t.inputMu.Lock()
	defer t.inputMu.Unlock()
	var err error
	t.source, err = cancelreader.NewReader(t.input)
	return err
}

func (t *readerTerminal) resumeInput() error {
	t.reviewTail = t.reviewInput.ReturnToWork()
	if err := t.acquireInput(); err != nil {
		return err
	}
	t.startInput()
	return nil
}

func (t *readerTerminal) resumeParkedInput(escaped bool) error {
	t.inputMu.Lock()
	if escaped {
		t.reviewInput.EscapeHandled()
	}
	_, err := t.reviewInput.Park(t.ctx, t.input, nil)
	t.inputMu.Unlock()
	if err != nil {
		return err
	}
	return t.resumeInput()
}

// Acquisition and release are serialized by the owning event loop. Cancel
// first, then wait for any physical read to leave the poller before closing it.
func (m *model) releaseInput() error {
	t := m.inputTTY
	source := t.source
	if source == nil {
		return nil
	}
	if t.stopInput != nil {
		t.stopInput()
		t.stopInput = nil
	}
	m.cancelPointer()
	source.Cancel()
	t.inputMu.Lock()
	defer t.inputMu.Unlock()
	t.source = nil
	t.lease++
	return source.Close()
}

func (t *readerTerminal) restore() error {
	if err := t.program.RestoreTerminal(); err != nil {
		return err
	}
	return t.resumeInput()
}

// RunManaged opens the chat directly, without a browser compositor.
func RunManaged(ctx context.Context, client *fleetclient.Client, row fleetclient.Session, prior *terminalclient.ReviewInput, handoff bool, input, output *os.File) (api.LiveTarget, error) {
	return runDirect(ctx, client, input, output, prior, handoff, func(m *model) {
		reader := m.readerForSession(&fleetclient.Row{Session: row})
		m.tenant = reader
		if handoff {
			m.navSequence++
			request := &readerOpen{reader: reader, operation: m.status.begin()}
			m.navOpening = &paneOpening{destination: paneManagedOpening{request}, sequence: m.navSequence, operation: request.operation}
		}
	})
}

func RunNativeLaunch(ctx context.Context, client *fleetclient.Client, target api.LiveTarget, clone bool, peer fleetclient.Peer, prior *terminalclient.ReviewInput, input, output *os.File) (api.LiveTarget, error) {
	return runDirect(ctx, client, input, output, prior, false, func(m *model) {
		if i := m.peerIndex(peer.Machine); i >= 0 {
			m.peers[i] = peer
		}
		v := &visitLaunch{target: target}
		if clone {
			seed, refusal := m.launchSeed(target, false, nil)
			if refusal != "" {
				v.status = refusal
			} else {
				v.seed = &seed
			}
		}
		m.launchVisit = v
	})
}

func runDirect(ctx context.Context, client *fleetclient.Client, input, output *os.File, prior *terminalclient.ReviewInput, handoff bool, setup func(*model)) (api.LiveTarget, error) {
	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGHUP)
	defer cancel()
	tty := &readerTerminal{ctx: ctx, input: input, output: output, reviewInput: prior}
	if err := tty.acquireInput(); err != nil {
		if handoff {
			_, resetErr := io.WriteString(output, ansi.ResetModeFocusEvent)
			err = errors.Join(err, resetErr)
		}
		return api.LiveTarget{}, err
	}
	m := &model{ctx: ctx, client: client, standalone: true, inputTTY: tty, cursor: -1, ground: terminalGround(output), zone: viewerZone()}
	m.width, m.height, _ = term.GetSize(int(output.Fd()))
	m.initRoster()
	setup(m)
	m.recapFocus = startDesktopReviewFocus(ctx, client)
	m.navOutput = &paneOutput{File: output}
	err := m.runReaderProgram()
	m.recapFocus.close()
	cancel()
	tty.done.Wait()
	m.closeReaders()
	var noticeErr error
	if m.directNotice != "" {
		_, noticeErr = fmt.Fprintln(output, m.directNotice)
	}
	err = errors.Join(err, tty.err, m.releaseInput(), noticeErr)
	if err != nil && (handoff || m.navOutput.preserveFocus.Load()) {
		_, resetErr := io.WriteString(output, ansi.ResetModeFocusEvent)
		err = errors.Join(err, resetErr)
	}
	if err == nil {
		return m.directNext, m.rail.err
	}
	return m.directNext, errors.Join(err, m.rail.err)
}
