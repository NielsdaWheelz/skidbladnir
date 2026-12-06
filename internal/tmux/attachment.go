package tmux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/creack/pty"
)

const (
	attachmentConfigurationMarker = "SKIDBLADNIR_TERMINAL_CONFIGURATION_UNSUPPORTED"
	attachmentReadyLimit          = 5 * time.Second
	attachmentReadyPollInterval   = 25 * time.Millisecond
	attachmentExitLimit           = 2 * time.Second
)

var (
	ErrAttachmentIdentityMismatch         = errors.New("tmux attachment identity changed")
	ErrAttachmentCleanupFailed            = errors.New("tmux attachment startup cleanup failed")
	ErrAttachmentConfigurationUnsupported = errors.New("tmux terminal configuration is unsupported")
)

type attachmentSpec struct {
	Direct          bool
	Workspace       Client
	WorkspaceTarget PaneTarget
	Shell           PaneTarget
	Columns, Rows   int
}

type Attachment struct {
	lifetime      context.Context
	client        Client
	spec          attachmentSpec
	pty           *os.File
	command       *exec.Cmd
	processDone   chan struct{}
	startupOutput bytes.Buffer
	clientTTY     string
	display       directDisplay

	ptyMutex  sync.Mutex
	ptyClosed bool
}

// AttachDirect renders the original tmux session, with input confined to the admitted pane.
func (client Client) AttachDirect(lifetime, startup context.Context, target PaneTarget, cols, rows int) (*Attachment, error) {
	return client.startAttachment(lifetime, startup, attachmentSpec{Direct: true, Workspace: client, WorkspaceTarget: target, Shell: target, Columns: cols, Rows: rows})
}

func (client Client) startAttachment(lifetimeCtx, startupCtx context.Context, spec attachmentSpec) (*Attachment, error) {
	if err := startupCtx.Err(); err != nil {
		return nil, err
	}
	if err := lifetimeCtx.Err(); err != nil {
		return nil, err
	}
	attachment := &Attachment{lifetime: lifetimeCtx, client: client, spec: spec, processDone: make(chan struct{})}
	// Resolve the current pane and attach in the same tmux queue. A resize
	// arriving after navigation cannot attach to a newly selected pane.
	target := spec.Shell
	options := "#{&&:#{==:#{window-size},latest},#{&&:#{==:#{destroy-unattached},off},#{==:#{detach-on-destroy},on}}}"
	args := []string{"-E", "-t", spec.Shell.SessionID}
	if spec.Direct {
		if !target.originalProcess() {
			return nil, ErrAttachmentIdentityMismatch
		}
		// This client only renders. Bytes from the remote keyboard are sent
		// to the exact pane below, outside tmux's current-client key table.
		args = append([]string{"-f", "read-only"}, args...)
	}
	attach := commandText("if-shell", "-F", "-t", spec.Shell.SessionID, options,
		commandText("attach-session", args...), commandText("display-message", "-p", "-l", attachmentConfigurationMarker))
	// Tmux renders through the terminal descriptor inherited as stdin. Ordinary
	// command stdout carries only the closed startup failure marker, not the screen.
	command := client.commandWithStderr(lifetimeCtx, &attachment.startupOutput, nil, "-T", "RGB", "if-shell", "-F", "-t", spec.Shell.SessionID,
		target.condition(), attach, commandText("display-message", "-p", "-l", identityMismatchMarker))
	command.Env = append(command.Env, "TERM=xterm-256color")
	terminalPTY, err := pty.StartWithSize(command, &pty.Winsize{Cols: uint16(spec.Columns), Rows: uint16(spec.Rows)})
	if err != nil {
		return nil, fmt.Errorf("start tmux terminal client: %w", err)
	}
	attachment.pty = terminalPTY
	attachment.command = command
	go func() {
		_ = command.Wait() // justify-ignore-error: readiness observes the exact client and startup marker; completion only needs the owned child reaped.
		close(attachment.processDone)
	}()
	if err := attachment.awaitAttached(startupCtx); err != nil {
		if cleanupErr := attachment.Close(); cleanupErr != nil {
			return nil, errors.Join(err, ErrAttachmentCleanupFailed, cleanupErr)
		}
		return nil, err
	}
	return attachment, nil
}

func (attachment *Attachment) Read(contents []byte) (int, error) {
	if attachment.spec.Direct {
		return attachment.display.read(attachment.pty, contents)
	}
	return attachment.pty.Read(contents)
}
func (attachment *Attachment) Write(contents []byte) (int, error) {
	if attachment.spec.Direct {
		ctx, cancel := context.WithTimeout(attachment.lifetime, 5*time.Second)
		defer cancel()
		target := attachment.spec.Shell
		written := 0
		// Literal hexadecimal keys preserve all bytes across tmux versions.
		// A chunk stays below tmux's command-message size limit after encoding.
		for chunk := range slices.Chunk(contents, 2048) {
			var keys strings.Builder
			keys.WriteString(commandText("send-keys", "-H", "-t", target.PaneID))
			for _, key := range chunk {
				fmt.Fprintf(&keys, " %02x", key)
			}
			if err := attachment.client.write(ctx, target, keys.String()); err != nil {
				return written, err
			}
			written += len(chunk)
		}
		return written, nil
	}
	return attachment.pty.Write(contents)
}

func (attachment *Attachment) Resize(columns, rows int) error {
	// The descriptor must not race close and be reused for an unrelated file.
	attachment.ptyMutex.Lock()
	defer attachment.ptyMutex.Unlock()
	if attachment.ptyClosed {
		return errors.New("terminal attachment is closed")
	}
	return pty.Setsize(attachment.pty, &pty.Winsize{Cols: uint16(columns), Rows: uint16(rows)})
}

// AttachedClients counts people attached to this workspace, including direct
// tmux clients and viewers of any owned pane. Its internal anchors count zero.
func (attachment *Attachment) AttachedClients(ctx context.Context) (int, error) {
	target := attachment.spec.WorkspaceTarget
	if attachment.spec.Direct {
		if !target.originalProcess() {
			return 0, ErrAttachmentIdentityMismatch
		}
		count, err := attachment.client.Output(ctx, "check-direct-pane", "if-shell", "-F", "-t", target.SessionID, target.condition(),
			commandText("display-message", "-p", "-t", target.SessionID, "#{session_attached}"),
			commandText("display-message", "-p", "-l", identityMismatchMarker))
		if err != nil || count == identityMismatchMarker {
			return 0, ErrAttachmentIdentityMismatch
		}
		return strconv.Atoi(count)
	}
	owners, err := attachment.spec.Workspace.readRawPanes(ctx, target.Server, attachment)
	if err != nil {
		return 0, err
	}
	total, admitted := 0, false
	for _, owner := range owners[target.SessionID] {
		total += owner.Viewers
		if owner.PaneID == target.PaneID && owner.Generation == attachment.spec.Shell.Generation {
			admitted = true
			total += owner.workspaceClients
		}
	}
	if !admitted {
		return 0, ErrAttachmentIdentityMismatch
	}
	return total, nil
}

// attachedTTY returns an empty tty until the owned native client exists.
func (attachment *Attachment) attachedTTY(ctx context.Context) (string, error) {
	output, err := attachment.client.Output(ctx, "read-terminal-client", "list-clients", "-F",
		"#{client_pid}|#{client_tty}|#{"+ServerEpochOption+"}|#{pid}|#{start_time}|#{session_id}")
	if err != nil {
		return "", err
	}
	pid := strconv.Itoa(attachment.command.Process.Pid)
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Split(line, "|")
		if fields[0] != pid {
			continue
		}
		if len(fields) != 6 || fields[1] == "" {
			return "", errors.New("tmux terminal client observation is invalid")
		}
		server := ServerIdentity{Epoch: fields[2], PID: fields[3], StartTime: fields[4]}
		if server != attachment.spec.Shell.Server || fields[5] != attachment.spec.Shell.SessionID {
			return "", ErrAttachmentIdentityMismatch
		}
		return fields[1], nil
	}
	return "", nil
}

func (attachment *Attachment) awaitAttached(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, attachmentReadyLimit)
	defer cancel()
	// justify-polling: the spawned tmux client exposes no attach notification;
	// read its identity every 25ms for at most 5s without consuming screen bytes.
	ticker := time.NewTicker(attachmentReadyPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-attachment.processDone:
			return attachment.exitBeforeReadyError()
		default:
		}
		tty, err := attachment.attachedTTY(ctx)
		if err != nil {
			select {
			case <-attachment.processDone:
				return attachment.exitBeforeReadyError()
			default:
				return err
			}
		}
		if tty != "" {
			attachment.clientTTY = tty
			return nil
		}
		select {
		case <-attachment.processDone:
			return attachment.exitBeforeReadyError()
		case <-ctx.Done():
			return fmt.Errorf("tmux attachment readiness ended: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func (attachment *Attachment) exitBeforeReadyError() error {
	switch strings.TrimSpace(attachment.startupOutput.String()) {
	case identityMismatchMarker:
		return ErrAttachmentIdentityMismatch
	case attachmentConfigurationMarker:
		return ErrAttachmentConfigurationUnsupported
	default:
		return errors.New("tmux client exited before attachment")
	}
}

// Close releases the pty, then reaps the owned client. Startup closes on failure;
// a successful caller owns the attachment and closes it once.
func (attachment *Attachment) Close() error {
	attachment.ptyMutex.Lock()
	attachment.ptyClosed = true
	ptyErr := attachment.pty.Close()
	attachment.ptyMutex.Unlock()

	select {
	case <-attachment.processDone:
		return ptyErr
	case <-time.After(attachmentExitLimit):
	}
	if err := attachment.command.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return errors.Join(ptyErr, fmt.Errorf("stop owned tmux terminal client: %w", err))
	}
	select {
	case <-attachment.processDone:
		return ptyErr
	case <-time.After(attachmentExitLimit):
		return errors.Join(ptyErr, errors.New("owned tmux terminal client did not exit"))
	}
}
