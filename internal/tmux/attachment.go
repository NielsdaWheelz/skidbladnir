package tmux

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/terminal"
	"github.com/creack/pty"
)

const (
	attachmentExitLimit     = 2 * time.Second
	maximumControlBytes     = 32 * 1024
	RetainedBasePaneVersion = "3.8-skid1"
)

var (
	ErrAttachmentCleanupFailed     = errors.New("tmux attachment startup cleanup failed")
	ErrAttachmentCapabilityMissing = errors.New("tmux pane attachment capability is unavailable")
	ErrAttachmentSizeUnsupported   = errors.New("tmux cannot fit the selected pane")
)

type Attachment struct {
	workspace           Client
	target              PaneTarget
	private             PaneTarget
	anchored            bool
	generation          string
	clipboardForwarding bool

	pty         *os.File
	controls    *os.File
	control     *bufio.Reader
	command     *exec.Cmd
	processDone chan struct{}

	ptyMutex  sync.Mutex
	ptyClosed bool
}

// AttachPane observes the actual renderer pane, then binds its incarnation
// inside the native server. An owned terminal renders on its private socket.
func (client Client) AttachPane(lifetime, startup context.Context, workspace PaneTarget, owner *RawOwner, columns, rows int, touch bool) (*Attachment, error) {
	renderer, target := client, workspace
	if owner != nil {
		renderer, target = client.rawServer(), owner.shellTarget()
		target.ProcessID = owner.ShellPID
	}
	args, clipboard, spawnSerial, err := renderer.paneAttachArguments(startup, target, touch)
	if err != nil {
		return nil, err
	}
	if err := startup.Err(); err != nil {
		return nil, err
	}
	control, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	command := renderer.commandWithStderr(lifetime, nil, &stderr, "-T", args...)
	command.Stdout = writer
	command.Env = append(command.Env, "TERM=xterm-256color")
	terminalPTY, err := pty.StartWithSize(command, &pty.Winsize{Cols: uint16(columns), Rows: uint16(rows)})
	_ = writer.Close() // The parent must release its writer before waiting for EOF.
	if err != nil {
		_ = control.Close()
		return nil, fmt.Errorf("start tmux pane client: %w", err)
	}
	attachment := &Attachment{
		workspace: client, target: workspace, generation: target.Generation, clipboardForwarding: clipboard,
		pty: terminalPTY, controls: control, control: bufio.NewReaderSize(control, maximumControlBytes),
		command: command, processDone: make(chan struct{}),
	}
	if owner != nil {
		attachment.private = target
		attachment.private.spawnSerial = spawnSerial
		attachment.anchored = owner.OuterPID > 0
	}
	go func() {
		_ = command.Wait() // The private control stream decides readiness; Wait reaps the owned child.
		close(attachment.processDone)
	}()
	ready := make(chan error, 1)
	go func() {
		record, err := attachment.readControl()
		if err == nil {
			if _, ok := record.(terminal.PaneReady); !ok {
				err = errors.New("tmux control stream did not start with Ready")
			}
		}
		ready <- err
	}()
	select {
	case err = <-ready:
		if err == nil && startup.Err() == nil {
			return attachment, nil
		}
	case <-startup.Done():
		err = startup.Err()
	}
	if err == nil {
		err = startup.Err()
	}
	cleanupErr := attachment.Close()
	select {
	case <-attachment.processDone:
		message := strings.TrimSpace(stderr.String())
		switch {
		case message == "pane binding changed":
			err = ErrTargetChanged
		case message == "pane size cannot fit":
			err = ErrAttachmentSizeUnsupported
		case strings.Contains(message, "unknown command: attach-pane"),
			message == "command attach-pane: unknown flag -W",
			message == "pane-client/1 requires a terminal and control pipe",
			message == ErrAttachmentCapabilityMissing.Error():
			err = ErrAttachmentCapabilityMissing
		}
	default:
	}
	if cleanupErr != nil {
		err = errors.Join(err, ErrAttachmentCleanupFailed, cleanupErr)
	}
	return nil, err
}

func (attachment *Attachment) ClipboardForwarding() bool { return attachment.clipboardForwarding }

type paneSpawnInfo struct {
	window, serial, version string
}

// Pair the server's spawn serial with its pane pid before consulting the
// kernel birth. Once sampled, only this serial may authorize the queued act.
func (client Client) paneSpawn(ctx context.Context, target PaneTarget) (paneSpawnInfo, error) {
	fields := inventoryFields("window_id", "pane_id", "pane_pid", "pane_spawn_serial", "session_name", "version")
	server, data, err := client.batch(ctx, commandText("display-message", "-p", "-t", target.PaneID, fields))
	if err != nil {
		return paneSpawnInfo{}, err
	}
	if server != target.Server || len(data) == 0 {
		return paneSpawnInfo{}, ErrTargetChanged
	}
	f, rest, err := parseInventoryFields(data, 6, "pane_attachment")
	if err != nil {
		return paneSpawnInfo{}, err
	}
	pid, pidErr := strconv.Atoi(f[2])
	if len(rest) != 0 || !ValidID(f[0], '@') || f[1] != target.PaneID || pidErr != nil || pid < 1 {
		return paneSpawnInfo{}, ErrTargetChanged
	}
	if target.Generation != "" && f[4] != target.Generation || target.ProcessID != 0 && pid != target.ProcessID || target.spawnSerial != "" && f[3] != target.spawnSerial {
		return paneSpawnInfo{}, ErrTargetChanged
	}
	if !target.originalProcess() {
		return paneSpawnInfo{}, ErrTargetChanged
	}
	if f[3] != "" && !positivePattern.MatchString(f[3]) {
		return paneSpawnInfo{}, WorkspaceProtocolInvalid
	}
	return paneSpawnInfo{window: f[0], serial: f[3], version: f[5]}, nil
}

func (client Client) paneAttachArguments(ctx context.Context, target PaneTarget, touch bool) ([]string, bool, string, error) {
	spawn, err := client.paneSpawn(ctx, target)
	if err != nil {
		return nil, false, "", err
	}
	if spawn.serial == "" {
		return nil, false, "", ErrAttachmentCapabilityMissing
	}
	// Both callers already admit the workspace service and exact renderer.
	// The renderer's version was observed in that pane's guarded server batch.
	// All supported versions use the same guarded pane-client/1 protocol.
	var clipboard bool
	switch spawn.version {
	case PinnedVersion, "3.8-skid3":
		clipboard = !touch
	case RetainedBasePaneVersion:
	default:
		return nil, false, "", ErrAttachmentCapabilityMissing
	}
	binding := target.SessionID + ":" + spawn.window + "." + target.PaneID
	epoch := strings.Join([]string{target.Server.PID, target.Server.StartTime, target.Server.Epoch}, "|")
	features := "RGB"
	if clipboard {
		features = "RGB,clipboard"
	}
	args := []string{features, "attach-pane", "-t", binding, "-s", spawn.serial, "-e", epoch}
	if touch {
		args = append(args, "-T")
	} else if clipboard {
		args = append(args, "-W")
	}
	return args, clipboard, spawn.serial, nil
}

func (attachment *Attachment) readControl() (terminal.PaneControl, error) {
	line, err := attachment.control.ReadSlice('\n')
	if err != nil {
		return nil, err
	}
	control := terminal.ParsePaneControl(line)
	if control == nil {
		return nil, errors.New("invalid tmux pane control")
	}
	return control, nil
}

func (attachment *Attachment) NextControl() (terminal.PaneControl, error) {
	frame, err := attachment.readControl()
	if _, repeated := frame.(terminal.PaneReady); repeated {
		return nil, errors.New("tmux pane sent Ready twice")
	}
	return frame, err
}

func (attachment *Attachment) Read(contents []byte) (int, error) {
	return attachment.pty.Read(contents)
}

func (attachment *Attachment) Write(contents []byte) (int, error) {
	return attachment.pty.Write(contents)
}

func (attachment *Attachment) Resize(columns, rows int) error {
	// Do not use the fd after Close returns it for reuse.
	attachment.ptyMutex.Lock()
	defer attachment.ptyMutex.Unlock()
	if attachment.ptyClosed {
		return io.ErrClosedPipe
	}
	return pty.Setsize(attachment.pty, &pty.Winsize{Cols: uint16(columns), Rows: uint16(rows)})
}

// AttachedClients counts workspace viewers while an anchor still exists and
// private pane viewers otherwise. The native control stream owns binding lifetime.
func (attachment *Attachment) AttachedClients(ctx context.Context) (int, error) {
	target := attachment.target
	if attachment.generation == "" {
		count, err := attachment.workspace.Output(ctx, "read-terminal-presence", "if-shell", "-F", "-t", target.SessionID,
			andFormatConditions(sessionLifetimeConditions(target.SessionID, target.Server)),
			commandText("display-message", "-p", "-t", target.SessionID, "#{session_attached}"), "")
		if err != nil {
			return 0, err
		}
		return strconv.Atoi(count)
	}
	if attachment.anchored {
		owners, err := attachment.workspace.ReadRawPanes(ctx, target.Server)
		if err == nil {
			total, admitted := 0, false
			for _, owner := range owners[target.SessionID] {
				total += owner.Viewers
				if owner.PaneID == target.PaneID && owner.Generation == attachment.generation {
					admitted = true
					total += owner.workspaceClients
				}
			}
			if admitted {
				return total, nil
			}
		}
	}
	private := attachment.private
	list := commandText("list-clients", "-t", private.SessionID, "-f", "#{!=:#{client_tty},#{SKID_RAW_ANCHOR}}", "-F", "#{client_pid}")
	server, data, err := attachment.workspace.rawServer().batch(ctx, commandText("if-shell", "-F", "-t", private.SessionID,
		private.condition(), list, commandText("display-message", "-p", "-l", identityMismatchMarker)))
	if err != nil {
		return 0, err
	}
	if server != private.Server || strings.TrimSpace(string(data)) == identityMismatchMarker {
		return 0, ErrTargetChanged
	}
	clients := strings.Fields(string(data))
	for _, pid := range clients {
		if !positivePattern.MatchString(pid) {
			return 0, WorkspaceProtocolInvalid
		}
	}
	return len(clients), nil
}

func (attachment *Attachment) Close() error {
	controlErr := attachment.controls.Close()
	attachment.ptyMutex.Lock()
	attachment.ptyClosed = true
	ptyErr := attachment.pty.Close()
	attachment.ptyMutex.Unlock()

	select {
	case <-attachment.processDone:
		return errors.Join(ptyErr, controlErr)
	case <-time.After(attachmentExitLimit):
	}
	if err := attachment.command.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return errors.Join(ptyErr, controlErr, fmt.Errorf("stop owned tmux terminal client: %w", err))
	}
	select {
	case <-attachment.processDone:
		return errors.Join(ptyErr, controlErr)
	case <-time.After(attachmentExitLimit):
		return errors.Join(ptyErr, controlErr, errors.New("owned tmux terminal client did not exit"))
	}
}
