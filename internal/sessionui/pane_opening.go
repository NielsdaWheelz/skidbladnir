package sessionui

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalclient"
	"github.com/charmbracelet/x/ansi"
)

type paneDestination interface {
	paneDestination()
	name() string
}

type paneNativeOpening struct{ visit *visit }
type paneManagedOpening struct{ request *readerOpen }

func (paneNativeOpening) paneDestination()  {}
func (paneManagedOpening) paneDestination() {}
func (o paneNativeOpening) name() string    { return o.visit.name }
func (o paneManagedOpening) name() string   { return o.request.reader.name }

type paneOpening struct {
	destination paneDestination
	tab         navPointer
	source      compositor.NavEvent
	sequence    uint64
	operation   statusOperation
	ignored     bool
	revoked     bool
	refusal     string
	ready       *compositor.NavEvent
	readerActor api.PeerForeground
	readerGrant *navManaged
	start       func() tea.Cmd
	input       context.CancelFunc
}

func (m *model) beginPaneOpening(destination paneDestination) bool {
	if m.nav == nil {
		return false
	}
	m.navSequence++
	open := &paneOpening{destination: destination, sequence: m.navSequence}
	if reader, managed := destination.(paneManagedOpening); managed {
		open.readerActor, open.operation = reader.request.reader.tabWriter, reader.request.operation
	} else {
		open.operation = m.status.begin()
	}
	if tab, yes := m.navActivation.(navPointer); yes && tab.target.kind == pointerTab {
		open.tab = tab
	}
	if route := m.navRoute; route != nil {
		open.source = route.origin
		if v := m.nativeVisit(); v != nil {
			v.returnTo = nil
		}
	}
	m.navOpening = open
	m.endPaneRoute(compositor.NavYield)
	return true
}

func (m *model) schedulePaneOpening(start func() tea.Cmd) tea.Cmd {
	if o := m.navOpening; o != nil && o.source.Anchor.Visit != "" {
		o.start = start
		return nil
	}
	return start()
}

func (m *model) retirePaneSource(event compositor.NavEvent) tea.Cmd {
	o := m.navOpening
	if o == nil || !o.source.SameWire(event) || event.Anchor != o.source.Anchor || o.start == nil {
		return nil
	}
	start := o.start
	o.start = nil
	if !o.revoked {
		return start()
	}
	defer m.finishPaneOpening(o)
	if v := m.nativeVisit(); v != nil && v.id == event.Anchor.Visit {
		err := m.rail.client.Table(v.id)
		command := m.readRail(nil)
		if err != nil && m.nativeVisit() == v {
			o.refusal = "could not retire " + v.subject()
		}
		return command
	}
	return nil
}

func (m *model) failPaneNative(v *visit) {
	o := m.navOpening
	if o == nil || o.destination != (paneNativeOpening{v}) {
		return
	}
	v.ignoredPaneInput = o.ignored
	m.finishPaneOpening(o)
}

func (m *model) failPaneReader(open *readerOpen, message string) {
	if o := m.navOpening; o != nil && o.destination == (paneManagedOpening{open}) {
		o.revoked, o.refusal = true, message
		if o.start == nil {
			m.finishPaneOpening(o)
			m.hideReader()
			if m.standalone && o.refusal != "" {
				m.rail.err = errors.New(o.refusal)
			}
		}
	} else if message != "" {
		m.status.finish(open.operation, statusFailure{message})
	}
}

func (m *model) paneTabCurrent(o *paneOpening) bool {
	return o.tab.target.tab == 0 || m.exactPaneTab(o.tab)
}

func (m *model) exactPaneTab(target navPointer) bool {
	t := target.target
	return m.rail.tabs[t.tab-1] == t.browser && m.rail.tabRevision[t.tab-1] == target.revision
}

func (m *model) finishPaneOpening(o *paneOpening) {
	m.navOpening = nil
	if o.input != nil {
		o.input()
		o.input = nil
		if err := m.inputTTY.resumeParkedInput(false); err != nil {
			m.inputTTY.err, m.rail.err = err, err
		}
	}
	if o.ready != nil {
		m.replyPane(*o.ready, compositor.NavYield)
	}
	var result statusResult
	if o.ignored {
		o.refusal = strings.TrimPrefix(o.refusal+" · early input ignored", " · ")
	}
	if o.refusal != "" {
		result = statusFailure{o.refusal}
	}
	m.status.finish(o.operation, result)
}

func (m *model) revokePaneOpening() {
	o := m.navOpening
	if o == nil || m.admitPaneOpening() {
		return
	}
	o.revoked = true
	if o.start != nil {
		return
	}
	switch destination := o.destination.(type) {
	case paneManagedOpening:
		m.failPaneReader(destination.request, "opening canceled · window lost focus")
	}
}

func (m *model) readyPaneNative(event compositor.NavEvent) {
	o := m.navOpening
	if o == nil {
		m.replyPane(event, compositor.NavYield)
		return
	}
	destination, ok := o.destination.(paneNativeOpening)
	if !ok || destination.visit.id != event.Anchor.Visit {
		m.replyPane(event, compositor.NavYield)
		return
	}
	v := destination.visit
	if m.rail.moving {
		if o.ready == nil {
			o.ready = &event
		} else {
			m.replyPane(event, compositor.NavYield)
		}
		return
	}
	state := m.rail.state
	if m.rail.err != nil || m.nativeVisit() != v || state.Visit != v.id || !state.Live ||
		!state.Focused || !state.StageKeys || o.revoked || !m.paneTabCurrent(o) {
		if m.nativeVisit() == v {
			if !m.paneTabCurrent(o) {
				o.refusal = "the selected tab changed"
				v.restoreNotice = o.refusal
			}
			m.failPaneNative(v)
		}
		m.replyPane(event, compositor.NavYield)
		return
	}
	m.finishPaneOpening(o)
	m.replyPane(event, compositor.NavResume)
}

func (o *paneOpening) readerChanged(p *passageView) bool {
	return o.readerActor != (api.PeerForeground{}) && p.latest.Target != nil && p.latest.Target.Foreground != o.readerActor
}

func (m *model) paneReaderReady(o *paneOpening) bool {
	d, managed := o.destination.(paneManagedOpening)
	p := m.chat()
	if !managed || p == nil || d.request.reader != p || o.revoked ||
		!p.fitsStage() || p.window.Conversation == nil || p.ctx.Err() != nil || !m.paneTabCurrent(o) {
		return false
	}
	if o.input != nil {
		if p.live == nil || p.latest.Target == nil {
			return false
		}
		binding, exact := p.live.Binding.(api.ManagedBinding)
		if !exact || p.latest.Epoch != binding.Epoch || p.latest.Target.Thread != binding.Conversation ||
			p.latest.Target.Account != binding.Account.Scope() {
			return false
		}
	}
	return (o.readerActor == (api.PeerForeground{}) || p.latest.Target != nil && !o.readerChanged(p)) &&
		(o.readerGrant == nil || m.samePaneReader(*o.readerGrant))
}

func (m *model) holdOpeningInput(o *paneOpening) tea.Cmd {
	if err := m.releaseInput(); err != nil {
		m.inputTTY.err = err
		return tea.Quit
	}
	ctx, cancel := context.WithCancel(m.ctx)
	o.input = cancel
	return m.awaitLaunchFrame(ctx, openingKeys{open: o, paint: o.sequence})
}

type openingKeys struct {
	open  *paneOpening
	paint uint64
	input terminalclient.ParkedInput
	err   error
}

func (m *model) awaitLaunchFrame(ctx context.Context, result openingKeys) tea.Cmd {
	tty, output := m.inputTTY, m.navOutput
	id := result.paint
	wait := &launchPaint{id: id, done: make(chan struct{})}
	output.launchPaint.Store(wait)
	return func() tea.Msg {
		select {
		case <-ctx.Done():
			output.launchPaint.CompareAndSwap(wait, nil)
			return nil
		case <-wait.done:
		}
		if output.failed.Load() == id {
			result.err = io.ErrShortWrite
			return result
		}
		tty.inputMu.Lock()
		defer tty.inputMu.Unlock()
		if ctx.Err() != nil {
			return nil
		}
		result.input, result.err = tty.reviewInput.Park(ctx, tty.input, nil)
		return result
	}
}

func (m *model) acceptOpeningInput(keys openingKeys) tea.Cmd {
	o := keys.open
	if m.navOpening != o || o.input == nil {
		return nil
	}
	if keys.err != nil {
		m.inputTTY.err = keys.err
		return tea.Quit
	}
	if keys.input.Blurred && m.standalone {
		m.rail.err = terminalclient.ErrOpeningRevoked
		return tea.Quit
	}
	if keys.input.Blurred || !m.paneReaderReady(o) {
		m.failPaneReader(o.destination.(paneManagedOpening).request, "opening canceled · input changed")
		return nil
	}
	if err := m.inputTTY.resumeInput(); err != nil {
		m.inputTTY.err = err
		return tea.Quit
	}
	o.ignored = o.ignored || keys.input.Ignored
	o.input()
	o.input = nil
	m.admitPaneOpening()
	return nil
}

func (m *model) admitPaneOpening() bool {
	o := m.navOpening
	if o == nil {
		return true
	}
	if o.input != nil {
		return false
	}
	if m.navOutput != nil && m.paneReaderReady(o) && m.navOutput.written.Load() == o.sequence {
		m.finishPaneOpening(o)
		return true
	}
	return false
}

func (m *model) paneForeground() statusForeground {
	o := m.navOpening
	if o == nil {
		return nil
	}
	if m.paneReaderReady(o) {
		if o.ignored {
			return statusWorking{"early input ignored"}
		}
		return nil
	}
	message := "opening " + o.destination.name() + " · input paused"
	if o.ignored {
		message += " · early input ignored"
	}
	return statusWorking{message}
}

const paneFrameTitle = "skid-private-pane-frame:"

// Bubble Tea schedules its writes separately from Update and View. A private
// title record marks the exact ready frame in that write. Strip the record from
// the terminal bytes, then admit keys only once the write has succeeded.
type paneOutput struct {
	*os.File
	written       atomic.Uint64
	failed        atomic.Uint64
	statusFrame   atomic.Uint64
	preserveFocus atomic.Bool
	launchPaint   atomic.Pointer[launchPaint]
}

type launchPaint struct {
	id   uint64
	done chan struct{}
}

func (output *paneOutput) Write(data []byte) (int, error) {
	length := len(data)
	if output.preserveFocus.Load() && bytes.Contains(data, []byte(ansi.ResetModeFocusEvent)) {
		// Keep focus-out observable while another reader takes over the tty.
		data = bytes.ReplaceAll(data, []byte(ansi.ResetModeFocusEvent), nil)
	}
	head, frame, marked := bytes.Cut(data, []byte("\x1b]2;"+paneFrameTitle))
	if !marked {
		reset := []byte(ansi.SetWindowTitle(""))
		visible := data
		if bytes.Contains(data, reset) {
			visible = bytes.ReplaceAll(data, reset, nil)
		}
		n, err := output.File.Write(visible)
		if err == nil && n == len(visible) {
			return length, nil
		}
		if err == nil {
			err = io.ErrShortWrite
		}
		return 0, err
	}
	sequence, tail, complete := bytes.Cut(frame, []byte("\x07"))
	if !complete {
		return 0, io.ErrShortWrite
	}
	ioData := append(bytes.Clone(head), tail...)
	n, err := output.File.Write(ioData)
	notice := len(sequence) > 0 && sequence[0] == 'n'
	if notice {
		sequence = sequence[1:]
	}
	id, parseErr := strconv.ParseUint(string(sequence), 10, 64)
	if err == nil && n != len(ioData) {
		err = io.ErrShortWrite
	}
	if parseErr == nil && notice {
		if err == nil {
			output.statusFrame.Store(id)
		}
	} else if parseErr == nil {
		if err == nil {
			output.written.Store(id)
		} else {
			output.failed.Store(id)
		}
		if wait := output.launchPaint.Load(); wait != nil && wait.id == id && output.launchPaint.CompareAndSwap(wait, nil) {
			close(wait.done)
		}
	}
	if err != nil {
		return 0, err
	}
	return length, nil
}

func (m *model) panePaint(view tea.View) tea.View {
	if o := m.navOpening; o != nil && m.paneReaderReady(o) {
		if o.readerGrant == nil {
			binding := m.currentPaneBinding().(navManaged)
			o.readerGrant = &binding
		}
		view.WindowTitle = paneFrameTitle + strconv.FormatUint(o.sequence, 10)
	} else if m.bar != nil || m.status.painted.use || m.status.painted.id.operation != 0 || m.status.question.yes != "" {
		view.WindowTitle = paneFrameTitle + "n" + strconv.FormatUint(m.status.version, 10)
	}
	return view
}
