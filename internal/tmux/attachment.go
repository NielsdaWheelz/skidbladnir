package tmux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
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

type AttachmentSpec struct {
	SourceID string
	Columns  int
	Rows     int
	Server   ServerIdentity
}

type Attachment struct {
	client        Client
	spec          AttachmentSpec
	pty           *os.File
	command       *exec.Cmd
	processDone   chan struct{}
	startupOutput bytes.Buffer
	clientTTY     string

	ptyMutex  sync.Mutex
	ptyClosed bool
}

func (client Client) StartAttachment(lifetimeCtx, startupCtx context.Context, spec AttachmentSpec) (*Attachment, error) {
	if err := startupCtx.Err(); err != nil {
		return nil, err
	}
	if err := lifetimeCtx.Err(); err != nil {
		return nil, err
	}
	attachment := &Attachment{client: client, spec: spec, processDone: make(chan struct{})}
	// The client attaches only while the token's lifetime holds and the session
	// keeps the options an owned client needs; otherwise it prints a refusal marker.
	options := "#{&&:#{==:#{window-size},latest},#{&&:#{==:#{destroy-unattached},off},#{==:#{detach-on-destroy},on}}}"
	attach := commandText("if-shell", "-F", "-t", spec.SourceID, options,
		commandText("attach-session", "-E", "-t", spec.SourceID), commandText("display-message", "-p", "-l", attachmentConfigurationMarker))
	// Tmux renders through the terminal descriptor inherited as stdin. Ordinary
	// command stdout carries only the closed startup failure marker, not the screen.
	command := client.commandWithStderr(lifetimeCtx, &attachment.startupOutput, nil, "-T", "RGB", "if-shell", "-F", "-t", spec.SourceID,
		andFormatConditions(sessionLifetimeConditions(spec.SourceID, spec.Server)), attach, commandText("display-message", "-p", "-l", identityMismatchMarker))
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
	return attachment.pty.Read(contents)
}
func (attachment *Attachment) Write(contents []byte) (int, error) {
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

// AttachedClients samples the same client and session lifetime that startup admitted.
func (attachment *Attachment) AttachedClients(ctx context.Context) (int, error) {
	count, tty, err := attachment.observeClient(ctx)
	if err != nil {
		return 0, err
	}
	if tty != attachment.clientTTY {
		return 0, ErrAttachmentIdentityMismatch
	}
	return count, nil
}

// observeClient returns an empty tty while the owned client is absent.
func (attachment *Attachment) observeClient(ctx context.Context) (count int, tty string, err error) {
	output, err := attachment.client.Output(ctx, "read-terminal-client", "list-clients", "-F",
		"#{client_pid}|#{client_tty}|#{"+ServerEpochOption+"}|#{pid}|#{start_time}|#{session_id}|#{session_attached}")
	if err != nil {
		return 0, "", err
	}
	pid := strconv.Itoa(attachment.command.Process.Pid)
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Split(line, "|")
		if fields[0] != pid {
			continue
		}
		if len(fields) != 7 || fields[1] == "" {
			return 0, "", errors.New("tmux terminal client observation is invalid")
		}
		server := ServerIdentity{Epoch: fields[2], PID: fields[3], StartTime: fields[4]}
		if server != attachment.spec.Server || fields[5] != attachment.spec.SourceID {
			return 0, "", ErrAttachmentIdentityMismatch
		}
		count, err := strconv.Atoi(fields[6])
		if err != nil || count < 1 {
			return 0, "", errors.New("tmux attached client count is invalid")
		}
		return count, fields[1], nil
	}
	return 0, "", nil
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
		_, tty, err := attachment.observeClient(ctx)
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
