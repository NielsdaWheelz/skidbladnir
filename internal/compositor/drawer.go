package compositor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ShellDrawer lends an existing Skid stage its own tmux PTY. Tmux renders
// terminal control sequences and encodes input in the application's key mode.
type ShellDrawer struct {
	admitted       bool
	dir, tmux      string
	input          io.WriteCloser
	done           chan struct{}
	dirty          chan struct{}
	closeRequested bool // published when done closes
}

func OpenShellDrawer(ctx context.Context, config, target string, width, height int) (*ShellDrawer, error) {
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		return nil, errors.New("host terminal drawer needs tmux on this computer")
	}
	binary, err := os.Executable()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("/tmp", "skid-drawer-")
	if err != nil {
		return nil, err
	}
	d := &ShellDrawer{dir: dir, tmux: tmux, done: make(chan struct{}), dirty: make(chan struct{}, 1)}
	// EOF on the sole control client also destroys its private server if the
	// reader is killed. The host shell remains owned by its original session.
	args := []string{"-C", "-f", "/dev/null", "-S", filepath.Join(dir, "socket"), "new-session", "-s", "shell", "--"}
	args = append(args, paneCommand(binary, "stage", config, "--outcome", filepath.Join(dir, "outcome"), "--ref", target, "--ready", filepath.Join(dir, "ready"))...)
	args = append(args, ";", "set-option", "-s", "exit-unattached", "on", ";", "set-option", "-g", "destroy-unattached", "on", ";", "set-option", "-g", "status", "off", ";", "set-window-option", "window-size", "manual", ";", "resize-window", "-x", fmt.Sprint(width), "-y", fmt.Sprint(height))
	cmd := tmuxCommand(ctx, tmux, args...)
	output, err := cmd.StdoutPipe()
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	d.input, err = cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	go func() {
		reader := bufio.NewReader(output)
		first := true
		for {
			line, partial, err := reader.ReadLine()
			if first && (bytes.HasPrefix(line, []byte("%output ")) || bytes.HasPrefix(line, []byte("%layout-change ")) || bytes.HasPrefix(line, []byte("%window-add "))) {
				select {
				case d.dirty <- struct{}{}:
				default:
				}
			}
			first = !partial
			if err != nil {
				break
			}
		}
		_ = cmd.Wait()
		outcome, err := readStageOutcome(filepath.Join(dir, "outcome"))
		d.closeRequested = err == nil && outcome.Kind == StageCloseRequested
		close(d.done)
		_ = os.RemoveAll(dir)
	}()
	return d, nil
}

func (d *ShellDrawer) Close() { _ = d.input.Close() }

var ErrCloseRequested = errors.New("the drawer requested session closure")

// Coalesce output bursts. An idle drawer runs no capture commands.
func (d *ShellDrawer) WaitOutput(ctx context.Context) error {
	if !d.admitted {
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for !d.admitted {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-d.done:
				if d.closeRequested {
					return ErrCloseRequested
				}
				return errors.New("selected shell did not connect")
			case <-ticker.C:
			}
			_, err := os.Stat(filepath.Join(d.dir, "ready"))
			d.admitted = err == nil
		}
	} else {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-d.done:
			if d.closeRequested {
				return ErrCloseRequested
			}
			return errors.New("shell disconnected · reopen the host terminal")
		case <-d.dirty:
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(175 * time.Millisecond):
		}
	}
	return nil
}

func (d *ShellDrawer) Resize(width, height int) {
	_, _ = fmt.Fprintf(d.input, "resize-window -x %d -y %d\n", width, height)
}

// Named keys are tmux names produced by the reader. Literal bytes are hex so
// terminal text never becomes a tmux command or an argument to a process.
func (d *ShellDrawer) Key(named, text string) error {
	if named != "" {
		_, err := fmt.Fprintf(d.input, "send-keys -t %%0 %s\n", named)
		return err
	}
	var line strings.Builder
	line.WriteString("send-keys -t %0 -H")
	for _, b := range []byte(text) {
		line.WriteByte(' ')
		var h [2]byte
		hex.Encode(h[:], []byte{b})
		line.Write(h[:])
	}
	line.WriteByte('\n')
	_, err := io.WriteString(d.input, line.String())
	return err
}

func (d *ShellDrawer) Paste(ctx context.Context, text string) error {
	cmd := tmuxCommand(ctx, d.tmux, "-S", filepath.Join(d.dir, "socket"), "load-buffer", "-b", "paste", "-", ";", "paste-buffer", "-p", "-d", "-b", "paste", "-t", "%0")
	cmd.Stdin = bytes.NewBufferString(text)
	return cmd.Run()
}
