package compositor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminal"
)

// Stage is the rectangle tmux will give a visit at the current window size.
type Stage struct{ Left, Top, Width, Height int }

func (s Stage) Fits() bool { return terminal.ValidSize(s.Width, s.Height) }

// ErrStageSmall reports that the stage cannot host a popup.
type ErrStageSmall struct{}

func (ErrStageSmall) Error() string { return "stage is too small" }

type State struct {
	Columns, Rows int
	Stage         Stage
	Visit         string
	Live          bool
	Presented     bool
	End           string
	Notice        string
	StageKeys     bool
	Zoomed        bool
	Returns       int
	Focused       bool
	FocusEvents   uint64
}

type Client struct {
	directory string
	tmux      string
	command   string
	config    string
	woken     chan os.Signal
	nextVisit int
	navEvents chan NavEvent
	stopNav   func()
}

func Open(directory, tmux, command, config string) (*Client, error) {
	client := &Client{directory: directory, tmux: tmux, command: command, config: config}
	// The rail rereads tmux state. One pending signal covers every change before that read.
	client.woken = make(chan os.Signal, 1)
	signal.Notify(client.woken, syscall.SIGUSR1)
	if capture, err := client.run("show-options", "-gv", "mouse-capture"); err != nil || strings.TrimSpace(capture) != "on" {
		client.Close()
		issue := errors.New("skid needs its pane-client tmux build for desktop terminal input")
		_ = WriteHandoff(filepath.Join(directory, "startup-error"), []byte(issue.Error()))
		return nil, issue
	}
	if err := client.listenNavigation(); err != nil {
		client.Close()
		return nil, err
	}
	if _, err := client.run("set-option", "-s", "@skid_ready", "1"); err != nil {
		client.Close()
		return nil, err
	}
	return client, nil
}

func (client *Client) Close() {
	signal.Stop(client.woken)
	if client.stopNav != nil {
		client.stopNav()
	}
}

func (client *Client) Woken() <-chan os.Signal { return client.woken }

func (client *Client) State() (State, error) {
	const format = "#{window_width}\t#{window_height}\t#{@skid_returns}\t" +
		"#{E:@skid_stage_left}\t#{E:@skid_stage_top}\t#{E:@skid_stage_width}\t#{E:@skid_stage_height}\t" +
		"#{@skid_live}\t#{?pane_active,0,1}\t#{@skid_visit}\t#{@skid_end}\t#{@skid_focus}\t#{@skid_presented}\t#{@skid_focus_events}\t#{@skid_notice}\t#{window_zoomed_flag}"
	output, err := client.run("list-panes", "-t", "%0", "-f", "#{==:#{pane_id},%0}", "-F", format)
	if err != nil {
		return State{}, err
	}
	fields := strings.Split(strings.TrimSuffix(output, "\n"), "\t")
	if len(fields) != 16 {
		return State{}, errors.New("invalid compositor state")
	}
	var state State
	for index, target := range []*int{&state.Columns, &state.Rows, &state.Returns,
		&state.Stage.Left, &state.Stage.Top, &state.Stage.Width, &state.Stage.Height} {
		*target, err = strconv.Atoi(fields[index])
		if err != nil {
			return State{}, errors.New("invalid compositor state")
		}
	}
	if fields[7] != "0" && fields[7] != "1" || fields[8] != "0" && fields[8] != "1" ||
		fields[11] != "0" && fields[11] != "1" {
		return State{}, errors.New("invalid compositor state")
	}
	switch fields[10] {
	case "", "rail", "size", "exit":
	default:
		return State{}, errors.New("invalid compositor state")
	}
	state.FocusEvents, err = strconv.ParseUint(fields[13], 10, 64)
	if err != nil {
		return State{}, errors.New("invalid compositor state")
	}
	state.Live, state.StageKeys, state.Focused = fields[7] == "1", fields[8] == "1", fields[11] == "1"
	state.Visit, state.End, state.Notice = fields[9], fields[10], fields[14]
	state.Zoomed = fields[15] == "1"
	state.Presented = state.Visit != "" && fields[12] == state.Visit
	return state, nil
}

// ReserveVisit pins the browser's intended route before the stage can report
// readiness. Only the browser event loop reserves visits.
func (client *Client) ReserveVisit() string {
	client.nextVisit++
	return strconv.Itoa(client.nextVisit)
}

// Visit mounts the given route in the session pane at its final size. The
// caller adopts the visit only when State reports its exact id.
func (client *Client) Visit(visit, ref string, stageKeys, opening bool) error {
	outcome := filepath.Join(client.directory, "outcome-"+visit)
	selectPane := "skid-select-rail"
	if stageKeys {
		selectPane = "skid-select-stage"
	}
	args := []string{
		"if-shell", "-F", "-t", "%0", "#{==:#{window_panes},1}",
		"new-pane -d -B none -E -t %0", "if -F '#{@skid_live}' 'skid-retire rail'",
		";", "if-shell", "-F", "-t", "%0", "#{window_zoomed_flag}", "resize-pane -Z -t %0",
		";", "set-option", "-s", "@skid_presented", "",
		";", "set-option", "-s", "@skid_notice", "",
		";", "skid-place",
		";", selectPane,
		";", "respawn-pane", "-k", "-t", "%1", "--",
	}
	flags := []string{"--outcome", outcome, "--ref", ref, "--visit", visit}
	if opening {
		flags = append(flags, "--opening", "1")
	}
	args = append(args, paneCommand(client.command, "stage", client.config, flags...)...)
	args = append(args, ";", "set-option", "-s", "@skid_visit", visit,
		";", "set-option", "-s", "@skid_live", "1",
		";", "set-option", "-s", "@skid_end", "",
		";", "skid-mark-return", ";", "skid-layout")
	if _, err := client.run(args...); err != nil {
		// A failed spawn can leave the empty stage selected at its proposed size.
		// Layout reads the recorded visit, so it also preserves a successful spawn.
		_, layoutErr := client.run("skid-layout")
		return errors.Join(err, layoutErr)
	}
	return nil
}

// PresentStage records the first output written by this visit. A replaced
// stage cannot acknowledge the stage that followed it.
func PresentStage(outcome string, number int) error {
	client := Client{directory: filepath.Dir(outcome), tmux: "tmux"}
	visit := strconv.Itoa(number)
	return client.whileLive(visit, "set-option -s @skid_presented "+visit+" ; skid-wake")
}

// ParkStage gives the rail the whole display without resizing or stopping the guest.
func (client *Client) ParkStage(visit string) error {
	// A visit with physical stage keys is unzoomed. Use one guarded tmux
	// command sequence; the event loop verifies the observed zoom afterwards.
	err := client.whileLive(visit, "select-pane -t %0 ; resize-pane -Z -t %0")
	var failed *exec.ExitError
	if errors.As(err, &failed) && len(failed.Stderr) != 0 {
		return fmt.Errorf("%w · %s", err, displaytext.SingleLine(string(failed.Stderr)))
	}
	return err
}

func (client *Client) Keys(visit string, stage bool) error {
	action := "select-pane -t %0"
	if stage {
		action = "skid-stage-keys"
	}
	return client.whileLive(visit, action+" ; skid-layout")
}

// ReportStageSize shows or clears the size notice outside the app cells.
func ReportStageSize(outcome string, number int, rejected bool) error {
	client := Client{directory: filepath.Dir(outcome), tmux: "tmux"}
	message := "''"
	if rejected {
		message = "'enlarge to fit the terminal'"
	}
	return client.whileLive(strconv.Itoa(number), "set-option -s @skid_notice "+message+" ; skid-wake")
}

// FocusStage restores physical input without changing the browser's selection.
func (client *Client) FocusStage(visit string) error {
	return client.whileLive(visit, "skid-select-stage ; skid-layout")
}

func (client *Client) Table(visit string) error {
	return client.whileLive(visit, "skid-retire rail ; skid-layout")
}

func (client *Client) whileLive(visit, action string) error {
	condition := "#{&&:#{@skid_live},#{==:#{@skid_visit}," + visit + "}}"
	_, err := client.run("if-shell", "-F", "-t", "%0", condition, action)
	return err
}

const (
	PostReadyDisconnect = "post_ready_disconnect"
	StageDetached       = "detached"
	StageOther          = "other"
)

// StageOutcome keeps independent faults visible when a confirmed close explains a lost stream.
type StageOutcome struct {
	Kind        string   `json:"kind"`
	Summary     string   `json:"summary"`
	Diagnostics []string `json:"diagnostics,omitempty"`
}

// WriteHandoff publishes a complete stage or popup result in the launcher's
// existing directory. A late writer cannot recreate a retired browser.
func WriteHandoff(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".handoff-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (client *Client) Outcome(visit string) (StageOutcome, error) {
	return readStageOutcome(filepath.Join(client.directory, "outcome-"+visit))
}

func readStageOutcome(path string) (StageOutcome, error) {
	data, err := privatefile.Read(path, 4096)
	if errors.Is(err, os.ErrNotExist) {
		return StageOutcome{}, nil
	}
	removeErr := os.Remove(path)
	if err != nil {
		return StageOutcome{}, errors.Join(err, removeErr)
	}
	var out StageOutcome
	if err := json.Unmarshal(data, &out); err != nil {
		return StageOutcome{}, errors.Join(err, removeErr)
	}
	if (out.Kind != PostReadyDisconnect && out.Kind != StageDetached && out.Kind != StageOther) || out.Summary == "" {
		return StageOutcome{}, errors.Join(errors.New("invalid stage outcome"), removeErr)
	}
	return out, removeErr
}

// Paint quiets the session's ink while the browser has the keys. The browser
// quiets its own list, so its pane keeps the terminal's ink.
func (client *Client) Paint(quiet string) error {
	_, err := client.run("set-option", "-w", "window-style", "fg="+quiet,
		";", "set-option", "-w", "window-active-style", "fg=terminal",
		";", "set-option", "-p", "-t", "%0", "window-style", "fg=terminal")
	return err
}

// SetTitle sets the outer window title independently of the pane title used
// by the renderer to acknowledge a frame.
func (client *Client) SetTitle(title string) error {
	_, err := client.run(escapeSemicolons([]string{"set-option", "-s", "@skid_title", displaytext.SingleLine(title)})...)
	return err
}

// CheckoutDiff shows a read-only popup over the stage's rectangle without
// changing the stage's size. tmux expands no formats in -w and -h, so the
// rectangle is read first. A resize between that read and the popup leaves
// it at the old size until esc closes it; the window-resized hook has already
// run. That window is a few milliseconds of a user's drag, so it is accepted.
func (client *Client) CheckoutDiff(ctx context.Context, data []byte) error {
	state, err := client.State()
	if err != nil {
		return err
	}
	s := state.Stage
	if !s.Fits() {
		return ErrStageSmall{}
	}
	file, err := os.CreateTemp(client.directory, "checkout-diff-")
	if err != nil {
		return err
	}
	path := file.Name()
	defer os.Remove(path)
	_, err = file.Write(data)
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	// tmux puts a popup's top row at -y less its height.
	args := []string{"display-popup", "-E", "-B", "-x", strconv.Itoa(s.Left), "-y", strconv.Itoa(s.Top + s.Height),
		"-w", strconv.Itoa(s.Width), "-h", strconv.Itoa(s.Height), "-e", "SKID_CHECKOUT_DIFF=" + path}
	if clipboard := os.Getenv("SKID_VIEWER_CLIPBOARD"); clipboard != "" {
		args = append(args, "-e", "SKID_VIEWER_CLIPBOARD="+clipboard)
	}
	args = append(args, "--")
	args = append(args, paneCommand(client.command, "checkout-diff", "")...)
	err = client.control(ctx, args...).Run()
	// A resize closes the popup before its program exits, and tmux then
	// reports 128+SIGHUP. That close is visible and asks for no failure.
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 128+int(syscall.SIGHUP) {
		return nil
	}
	return err
}

func (client *Client) run(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	output, err := client.control(ctx, args...).Output()
	if err != nil {
		return "", fmt.Errorf("control compositor: %w", err)
	}
	return string(output), nil
}

func (client *Client) control(ctx context.Context, args ...string) *exec.Cmd {
	return tmuxCommand(ctx, client.tmux, append([]string{"-N", "-u", "-S", filepath.Join(client.directory, "tmux")}, args...)...)
}

// StateDirectory is the fleet directory chosen by the browser invocation.
func (client *Client) StateDirectory() string { return client.config }
