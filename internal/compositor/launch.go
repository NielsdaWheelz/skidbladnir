package compositor

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminal"
)

const (
	RailColumns  = 28
	SplitColumns = 110
	SideColumns  = 32
	WideColumns  = 162
	FooterRows   = 2
)

//go:embed compositor.conf
var compositorConfig string

var version = regexp.MustCompile(`[0-9]+\.[0-9]+`)

func terminalConfig() string {
	return strings.NewReplacer(
		"RAIL_COLUMNS", strconv.Itoa(RailColumns), "SPLIT_COLUMNS", strconv.Itoa(SplitColumns),
		"SIDE_COLUMNS", strconv.Itoa(SideColumns), "WIDE_COLUMNS", strconv.Itoa(WideColumns),
		"MINIMUM_ROWS", strconv.Itoa(terminal.MinimumRows), "MINIMUM_COLUMNS", strconv.Itoa(terminal.MinimumColumns),
		"FOOTER_ROWS", strconv.Itoa(FooterRows),
		"TAB_THRESHOLD", strconv.Itoa(FooterRows+terminal.MinimumRows+1),
	).Replace(compositorConfig)
}

// BrowserTransfer is private to the two successive local browser processes.
type BrowserTransfer struct {
	Executable string
	Resume     json.RawMessage
}

func (c *Client) Resume() []byte {
	data, _ := os.ReadFile(filepath.Join(c.directory, "resume"))
	return data
}

func (c *Client) Relaunch(executable string, resume []byte) error {
	data, err := json.Marshal(BrowserTransfer{executable, resume})
	if err != nil {
		return err
	}
	return privatefile.WriteFile(filepath.Join(c.directory, "relaunch"), data)
}

// Launch runs the browser as pane %0 of a new private tmux attached to this
// terminal and returns the browser's exit status.
func Launch(ctx context.Context, tmux, command, config string, input, output *os.File, next *BrowserTransfer) (status int, result error) {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGHUP)
	defer stop()

	probe, probeErr := tmuxCommand(ctx, tmux, "-V").Output()
	if err := ctx.Err(); err != nil {
		return 1, err
	}
	report := strings.TrimSpace(string(probe))
	majorText, minorText, _ := strings.Cut(version.FindString(report), ".")
	major, majorErr := strconv.Atoi(majorText)
	minor, minorErr := strconv.Atoi(minorText)
	if probeErr != nil || majorErr != nil || minorErr != nil {
		return 1, fmt.Errorf("needs tmux 3.8 or later; %s -V printed %q; skid list and enter work without it", tmux, report)
	}
	if major < 3 || major == 3 && minor < 8 {
		return 1, fmt.Errorf("needs tmux 3.8 or later; %s is %d.%d; skid list and enter work without it", tmux, major, minor)
	}

	directory, err := os.MkdirTemp("", "skid-rail-")
	if err != nil {
		return 1, fmt.Errorf("private directory unavailable: %w", err)
	}
	remove := true
	defer func() {
		for remove {
			err := os.RemoveAll(directory)
			// After shutdown only in-flight handoffs can add an entry after traversal.
			if errors.Is(err, os.ErrExist) {
				continue
			}
			if err != nil {
				status = 1
				result = fmt.Errorf("remove private directory: %w", err)
			}
			return
		}
	}()
	if next != nil {
		if len(next.Resume) != 0 {
			if err := WriteHandoff(filepath.Join(directory, "resume"), next.Resume); err != nil {
				return 1, err
			}
		}
		*next = BrowserTransfer{}
	}
	socket := filepath.Join(directory, "tmux")
	conf := filepath.Join(directory, "conf")
	if err := os.WriteFile(conf, []byte(terminalConfig()), 0o600); err != nil {
		return 1, fmt.Errorf("private directory unavailable: %w", err)
	}

	args := []string{"-u", "-S", socket, "-T", "RGB", "-f", conf, "new-session", "-s", "skid", "--"}
	args = append(args, paneCommand(command, "rail", config, "--compositor", directory, "--tmux", tmux)...)
	attach := tmuxCommand(ctx, tmux, args...)
	attach.Env = append(attach.Env, "SKID_VIEWER_CLIPBOARD="+ViewerClipboard())

	// A normal tmux shutdown restores the outer TTY before its client exits.
	attach.Cancel = func() error { return attach.Process.Signal(syscall.SIGTERM) }
	attach.WaitDelay = 250 * time.Millisecond
	var stderr bytes.Buffer
	attach.Stdin, attach.Stdout, attach.Stderr = input, output, &stderr
	err = attach.Run()

	cleanup, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	// The private server also exits by itself when its attached client goes away.
	if err := tmuxCommand(cleanup, tmux, "-N", "-S", socket, "kill-server").Run(); err != nil {
		// Tmux can exit before the kill and leave the pathname without a listener.
		connection, dialErr := (&net.Dialer{}).DialContext(cleanup, "unix", socket)
		if dialErr == nil {
			_ = connection.Close()
		}
		if !errors.Is(dialErr, os.ErrNotExist) && !errors.Is(dialErr, syscall.ECONNREFUSED) {
			remove = false // keep an address at which the server can still be stopped
			return 1, fmt.Errorf("stop private tmux at %s: %w", socket, err)
		}
	}
	if canceled := ctx.Err(); canceled != nil {
		return 1, canceled
	}
	if err == nil {
		if next != nil {
			if raw, readErr := os.ReadFile(filepath.Join(directory, "relaunch")); readErr == nil {
				if decodeErr := json.Unmarshal(raw, next); decodeErr != nil || !filepath.IsAbs(next.Executable) {
					return 1, errors.New("browser relaunch receipt invalid")
				}
			}
		}
		return 0, nil
	}
	if startup, readErr := os.ReadFile(filepath.Join(directory, "startup-error")); readErr == nil {
		return 1, errors.New(string(startup))
	}
	if line := displaytext.SingleLine(strings.TrimSpace(stderr.String())); line != "" {
		return 1, fmt.Errorf("tmux: %s", line)
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	return 1, fmt.Errorf("tmux: %w", err)
}

func tmuxCommand(ctx context.Context, tmux string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, tmux, args...)
	cmd.WaitDelay = 100 * time.Millisecond
	cmd.Env = []string{}
	for _, value := range os.Environ() {
		if !strings.HasPrefix(value, "TMUX=") && !strings.HasPrefix(value, "TMUX_PANE=") &&
			!strings.HasPrefix(value, "SKID_VIEWER_CLIPBOARD=") {
			cmd.Env = append(cmd.Env, value)
		}
	}
	return cmd
}

func paneCommand(command, mode, config string, flags ...string) []string {
	args := []string{command, mode}
	if config != "" {
		args = append(args, "--config", config)
	}
	return escapeSemicolons(append(args, flags...))
}

// Tmux ends a command at an argument's trailing semicolon even in the
// direct-argv form. After a backslash it keeps the semicolon and drops only
// that backslash, so the escape is exact for every argument.
func escapeSemicolons(args []string) []string {
	for i, arg := range args {
		if strings.HasSuffix(arg, ";") {
			args[i] = strings.TrimSuffix(arg, ";") + `\;`
		}
	}
	return args
}

// ViewerClipboard identifies a clipboard receiver in the viewing process.
// Call before the compositor introduces its own tmux environment.
func ViewerClipboard() string {
	program, term := os.Getenv("TERM_PROGRAM"), os.Getenv("TERM")
	remote := os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != ""
	if runtime.GOOS == "darwin" && !remote && os.Getenv("TMUX") == "" &&
		(program != "" && program != "tmux") {
		return "pasteboard"
	}
	if program == "ghostty" || term == "xterm-ghostty" {
		return "osc52"
	}
	return "unavailable"
}
