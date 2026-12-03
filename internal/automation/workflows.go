// Workflows supervises the optional, bundled TypeScript engine. The channel
// is a private inherited socket. Authored modules keep their real stdout.
package automation

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

var ErrWorkflowsOff = errors.New("workflows are off on this machine")
var ErrWorkflowRejected = errors.New("workflow engine reported a failure")

type AgentStep func(context.Context, string, json.RawMessage) (any, error)
type WorkflowSettings struct {
	WebhooksDisabled bool `json:"webhooksDisabled,omitempty"`
	Enabled          bool
	Projects         map[string]Scope
}
type Workflows struct {
	root, bin    string
	step         AgentStep
	mu           sync.Mutex
	engine       *engine
	closing      bool
	startFailure error
	lastExit     time.Time
	changed      chan struct{}
}

func NewWorkflows(root, bin string, step AgentStep) *Workflows {
	return &Workflows{root: filepath.Join(root, "workflows"), bin: bin, step: step, changed: make(chan struct{}, 1)}
}
func (w *Workflows) DefinitionsDir() string {
	return filepath.Join(w.root, "definitions")
}
func (w *Workflows) Settings() (WorkflowSettings, error) {
	var c WorkflowSettings
	data, err := privatefile.ReadAll(filepath.Join(w.root, "settings.json"))
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &c)
	}
	return c, err
}
func (w *Workflows) Installed() bool {
	if !filepath.IsAbs(w.bin) {
		return false
	}
	for _, name := range []string{"skid-workflow-node", "skid-workflow.mjs"} {
		info, err := os.Stat(filepath.Join(w.bin, name))
		if err != nil || !info.Mode().IsRegular() || name == "skid-workflow-node" && info.Mode()&0111 == 0 {
			return false
		}
	}
	return true
}
func (w *Workflows) writeSettings(c WorkflowSettings) error {
	if err := os.MkdirAll(w.root, 0700); err != nil {
		return err
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(filepath.Join(w.root, "settings.json"), b)
}

func (c *WorkflowSettings) selectProject(scope Scope) {
	if c.Projects == nil {
		c.Projects = make(map[string]Scope)
	}
	c.Projects[scope.CWD] = scope
}

func (w *Workflows) SetProjectDefaults(scope Scope) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	c, err := w.Settings()
	if err != nil {
		return err
	}
	if !c.Enabled {
		return ErrWorkflowsOff
	}
	c.selectProject(scope)
	return w.writeSettings(c)
}

func (w *Workflows) Enable(ctx context.Context, enabled bool, defaults Scope) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closing {
		return context.Canceled
	}
	if enabled && !w.Installed() {
		return errors.New("the installed release lacks its workflow engine")
	}
	c, err := w.Settings()
	if err != nil {
		return err
	}
	if c.Enabled != enabled {
		w.startFailure = nil
		w.lastExit = time.Time{}
		c.Enabled = enabled
		if _, known := c.Projects[defaults.CWD]; enabled && !known {
			c.selectProject(defaults)
		}
		if err = w.writeSettings(c); err != nil {
			return err
		}
		select {
		case w.changed <- struct{}{}:
		default:
		}
	}
	if !enabled {
		if w.engine != nil {
			stop, cancel := context.WithTimeout(ctx, time.Second)
			_, _ = w.engine.call(stop, "enable", map[string]any{"enabled": false})
			cancel()
			w.engine.close()
			w.engine = nil
		}
		return nil
	}
	_, err = w.open(ctx)
	return err
}

// open holds w.mu and only completes once the native loader and run store admit work.
func (w *Workflows) open(ctx context.Context) (*engine, error) {
	if w.closing {
		return nil, context.Canceled
	}
	if w.engine != nil {
		select {
		case <-w.engine.exited:
			w.engine = nil
			now := time.Now()
			if !w.lastExit.IsZero() && now.Sub(w.lastExit) < time.Minute {
				w.startFailure = errors.New("workflow engine exited repeatedly; pause workflows and repair the definition")
			}
			w.lastExit = now
		default:
			return w.engine, nil
		}
	}
	if w.startFailure != nil {
		return nil, w.startFailure
	}
	c, err := w.Settings()
	if err != nil {
		return nil, err
	}
	if !c.Enabled {
		return nil, ErrWorkflowsOff
	}
	if !w.Installed() {
		return nil, errors.New("the installed release lacks its workflow engine")
	}
	entry, err := startEngine(w.root, w.bin, w.step)
	if err != nil {
		return nil, err
	}
	start, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err = entry.call(start, "enable", map[string]bool{"enabled": true}); err != nil {
		entry.close()
		if ctx.Err() == nil {
			// A bad definition at startup is still present after a restart. A
			// deliberate off/on after repair gives it another load attempt.
			w.startFailure = err
		}
		return nil, err
	}
	w.engine = entry
	return entry, nil
}

func (w *Workflows) Call(ctx context.Context, op string, args any) (json.RawMessage, error) {
	w.mu.Lock()
	e, err := w.open(ctx)
	w.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return e.call(ctx, op, args)
}

type WorkflowOutputQuery struct {
	Archive string `json:"archive"`
	Action  string `json:"action"`
	Digest  string `json:"digest"`
	Root    string `json:"root"`
	Item    string `json:"item"`
}

// A link can read the accepted native result without enabling authored workflows here.
func (w *Workflows) AgentOutput(ctx context.Context, args WorkflowOutputQuery) (json.RawMessage, error) {
	w.mu.Lock()
	engine := w.engine
	w.mu.Unlock()
	if engine != nil {
		return engine.call(ctx, "agent-output", args)
	}
	cmd := exec.CommandContext(ctx, filepath.Join(w.bin, "skid-workflow-node"),
		filepath.Join(w.bin, "skid-workflow.mjs"), "--agent-output",
		args.Archive, args.Action, args.Root, args.Item, args.Digest)
	return cmd.Output()
}

// Transcripts never wait for an authored module to load. A healthy engine
// supplies its menu; a slow or failed engine can always be disabled independently.
func (w *Workflows) Snapshot(ctx context.Context) (json.RawMessage, error) {
	if !w.mu.TryLock() {
		return nil, errors.New("workflow engine is changing state")
	}
	e := w.engine
	w.mu.Unlock()
	if e == nil {
		return nil, errors.New("workflow engine is unavailable")
	}
	read, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	return e.call(read, "snapshot", nil)
}

func (w *Workflows) Receipt(ctx context.Context, operation, action, run string) (bool, string) {
	if !w.Installed() {
		return false, ""
	}
	read, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(read, filepath.Join(w.bin, "skid-workflow-node"), filepath.Join(w.bin, "skid-workflow.mjs"), "--receipt", w.root, operation, action, run)
	out, err := cmd.Output()
	var proof struct {
		Confirmed bool
		Run       string
	}
	if err != nil || json.Unmarshal(out, &proof) != nil || operation == "start" && proof.Run == "" {
		return false, ""
	}
	return proof.Confirmed, proof.Run
}

// Supervise recovers enabled durable runs after a restart or an engine exit.
// A disabled machine waits only for a setting change or gateway shutdown.
func (w *Workflows) Supervise(ctx context.Context, report func(error)) {
	defer w.Close()
	for ctx.Err() == nil {
		start, cancel := context.WithTimeout(ctx, 30*time.Second)
		w.mu.Lock()
		e, err := w.open(start)
		failed := w.startFailure != nil
		w.mu.Unlock()
		cancel()
		var exited <-chan struct{}
		var retry <-chan time.Time
		if e != nil {
			exited = e.exited
		} else if err != nil && !errors.Is(err, ErrWorkflowsOff) {
			report(err)
			if !failed {
				retry = time.After(5 * time.Second)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-w.changed:
		case <-retry:
		case <-exited:
			select {
			case <-ctx.Done():
				return
			case <-w.changed:
			case <-time.After(time.Second):
			}
		}
	}
}
func (w *Workflows) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closing = true
	if w.engine != nil {
		w.engine.close()
		w.engine = nil
	}
}

type frame struct {
	ID     string          `json:"id,omitempty"`
	Op     string          `json:"op,omitempty"`
	Agent  string          `json:"agent,omitempty"`
	Reply  string          `json:"reply,omitempty"`
	Cancel string          `json:"cancel,omitempty"`
	Input  json.RawMessage `json:"input,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
	Args   any             `json:"args,omitempty"`
}
type engine struct {
	socket  net.Conn
	step    AgentStep
	mu      sync.Mutex
	writer  chan struct{}
	waiting map[string]chan frame
	steps   map[string]context.CancelFunc
	exited  chan struct{}
	cancel  context.CancelFunc
	process *os.Process
}

func startEngine(root, bin string, step AgentStep) (*engine, error) {
	syscall.ForkLock.RLock()
	fd, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(fd[0])
		syscall.CloseOnExec(fd[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, err
	}
	parent, child := os.NewFile(uintptr(fd[0]), "workflow-client"), os.NewFile(uintptr(fd[1]), "workflow-engine")
	defer parent.Close()
	defer child.Close()
	conn, err := net.FileConn(parent)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(filepath.Join(bin, "skid-workflow-node"), filepath.Join(bin, "skid-workflow.mjs"), root)
	cmd.Dir = root
	cmd.ExtraFiles = []*os.File{child}
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		conn.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	e := &engine{socket: conn, writer: make(chan struct{}, 1), step: step, waiting: map[string]chan frame{}, steps: map[string]context.CancelFunc{}, exited: make(chan struct{}), cancel: cancel, process: cmd.Process}
	go func() {
		scanner := bufio.NewScanner(conn)
		scanner.Buffer(make([]byte, 4096), 4*api.ReviewResponseLimit)
		for scanner.Scan() {
			var f frame
			if json.Unmarshal(scanner.Bytes(), &f) != nil {
				break
			}
			e.read(ctx, f)
		}
		e.cancel()
		conn.Close()
		_ = cmd.Wait()
		close(e.exited)
	}()
	return e, nil
}
func (e *engine) read(ctx context.Context, f frame) {
	e.mu.Lock()
	switch {
	case f.ID != "":
		reply := e.waiting[f.ID]
		delete(e.waiting, f.ID)
		e.mu.Unlock()
		if reply != nil {
			reply <- f
		}
	case f.Cancel != "":
		stop := e.steps[f.Cancel]
		e.mu.Unlock()
		if stop != nil {
			stop()
		}
	case api.ValidUUID(f.Agent) && (f.Op == "start" || f.Op == "result" || f.Op == "interrupt" || f.Op == "forge.issues.list" || f.Op == "forge.pullRequests.list"):
		if e.steps[f.Agent] != nil {
			e.mu.Unlock()
			return
		}
		stepCtx, cancel := context.WithCancel(ctx)
		e.steps[f.Agent] = cancel
		e.mu.Unlock()
		go func() {
			defer cancel()
			value, err := e.step(stepCtx, f.Op, f.Input)
			out := frame{Reply: f.Agent}
			if err == nil {
				out.Result, err = json.Marshal(value)
			}
			if err != nil {
				out.Error = err.Error()
			}
			_ = e.send(stepCtx, out)
			e.mu.Lock()
			delete(e.steps, f.Agent)
			e.mu.Unlock()
		}()
	default:
		e.mu.Unlock()
	}
}
func (e *engine) send(ctx context.Context, f frame) error {
	select {
	case e.writer <- struct{}{}:
		defer func() { <-e.writer }()
	case <-ctx.Done():
		return ctx.Err()
	case <-e.exited:
		return io.ErrUnexpectedEOF
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline := time.Now().Add(5 * time.Second)
	if until, ok := ctx.Deadline(); ok && until.Before(deadline) {
		deadline = until
	}
	if err := e.socket.SetWriteDeadline(deadline); err != nil {
		return err
	}
	err := json.NewEncoder(e.socket).Encode(f)
	if err != nil {
		// A deadline may leave a partial frame. The next command belongs on a
		// new connection. Never complete or replay the interrupted write here.
		e.socket.Close()
	}
	return err
}
func (e *engine) call(ctx context.Context, op string, args any) (json.RawMessage, error) {
	id := api.NewUUID()
	in := make(chan frame, 1)
	e.mu.Lock()
	e.waiting[id] = in
	e.mu.Unlock()
	defer func() { e.mu.Lock(); delete(e.waiting, id); e.mu.Unlock() }()
	if err := e.send(ctx, frame{ID: id, Op: op, Args: args}); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-e.exited:
		return nil, io.ErrUnexpectedEOF
	case reply := <-in:
		if reply.Error != "" {
			return nil, fmt.Errorf("%w: %s", ErrWorkflowRejected, reply.Error)
		}
		return reply.Result, nil
	}
}
func (e *engine) close() {
	e.cancel()
	e.socket.Close()
	select {
	case <-e.exited:
	case <-time.After(5 * time.Second):
		// A trusted definition can block its Node event loop. The child belongs
		// only to this gateway. Its durable checkpoints survive replacement.
		_ = e.process.Kill()
		<-e.exited
	}
}
