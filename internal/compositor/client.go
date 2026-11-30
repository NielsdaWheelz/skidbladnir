package compositor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

// StageSize gives the pane size for a session entered at this window size.
func StageSize(columns, rows int) (int, int) {
	stage := columns
	if columns >= SplitColumns {
		stage -= RailColumns + 1
	}
	if columns >= WideColumns {
		stage -= SideColumns + 1
	}
	return stage, rows
}

type State struct {
	Columns, Rows int
	Visit         string
	Live          bool
	End           string
	StageKeys     bool
	Returns       int
	Focused       bool
	Side          bool
	ReviewVisit   string
	Reviews       int
	SideClicks    int
	SideClick     [5]int // down x, down y, controls revision, up x, up y
	SideDown      [3]int // x, y, controls revision, or zero when up
}

type Client struct {
	directory string
	tmux      string
	command   string
	config    string
	woken     chan os.Signal
	nextVisit int
}

func Open(directory, tmux, command, config string) (*Client, error) {
	client := &Client{directory: directory, tmux: tmux, command: command, config: config}
	// The rail rereads tmux state. One pending signal covers every change before that read.
	client.woken = make(chan os.Signal, 1)
	signal.Notify(client.woken, syscall.SIGUSR1)
	if _, err := client.run("set-option", "-s", "@skid_ready", "1"); err != nil {
		client.Close()
		return nil, err
	}
	return client, nil
}

func (client *Client) Close() { signal.Stop(client.woken) }

func (client *Client) Woken() <-chan os.Signal { return client.woken }

func (client *Client) State() (State, error) {
	const format = "#{window_width}\t#{window_height}\t#{@skid_returns}\t" +
		"#{@skid_live}\t#{?pane_active,0,1}\t#{@skid_visit}\t#{@skid_end}\t#{@skid_focus}\t" +
		"#{window_panes}\t#{@skid_side_clicks}\t#{@skid_side_click}\t#{@skid_reviews}\t#{@skid_review_visit}\t#{@skid_side_down}"
	output, err := client.run("list-panes", "-t", "%0", "-f", "#{==:#{pane_id},%0}", "-F", format)
	if err != nil {
		return State{}, err
	}
	fields := strings.Split(strings.TrimSuffix(output, "\n"), "\t")
	if len(fields) != 14 {
		return State{}, errors.New("invalid compositor state")
	}
	var state State
	for index, target := range []*int{&state.Columns, &state.Rows, &state.Returns} {
		*target, err = strconv.Atoi(fields[index])
		if err != nil {
			return State{}, errors.New("invalid compositor state")
		}
	}
	if fields[3] != "0" && fields[3] != "1" || fields[4] != "0" && fields[4] != "1" ||
		fields[7] != "0" && fields[7] != "1" {
		return State{}, errors.New("invalid compositor state")
	}
	switch fields[6] {
	case "", "rail", "narrow", "exit":
	default:
		return State{}, errors.New("invalid compositor state")
	}
	if fields[8] != "1" && fields[8] != "2" && fields[8] != "3" {
		return State{}, errors.New("invalid compositor state")
	}
	state.ReviewVisit = fields[12]
	state.Reviews, err = strconv.Atoi(fields[11])
	if err != nil {
		return State{}, errors.New("invalid compositor state")
	}
	state.SideClicks, err = strconv.Atoi(fields[9])
	if err != nil {
		return State{}, errors.New("invalid compositor state")
	}
	// The click is empty until the first one.
	if fields[10] != "" || state.SideClicks != 0 {
		click := strings.Split(fields[10], " ")
		if len(click) != len(state.SideClick) {
			return State{}, errors.New("invalid compositor state")
		}
		for index, text := range click {
			state.SideClick[index], err = strconv.Atoi(text)
			if err != nil {
				return State{}, errors.New("invalid compositor state")
			}
		}
	}
	if down := fields[13]; down != "" && down != "again" {
		parts := strings.Split(down, " ")
		if len(parts) != len(state.SideDown) {
			return State{}, errors.New("invalid compositor state")
		}
		for index, part := range parts {
			state.SideDown[index], err = strconv.Atoi(part)
			if err != nil {
				return State{}, errors.New("invalid compositor state")
			}
		}
	}
	state.Live, state.StageKeys, state.Focused = fields[3] == "1", fields[4] == "1", fields[7] == "1"
	state.Visit, state.End = fields[5], fields[6]
	state.Side = fields[8] == "3"
	return state, nil
}

// Visit returns the proposed id even if the tmux result is uncertain.
func (client *Client) Visit(ref string) (string, error) {
	client.nextVisit++
	visit := strconv.Itoa(client.nextVisit)
	outcome := filepath.Join(client.directory, "outcome-"+visit)
	args := []string{
		"if-shell", "-F", "-t", "%0", "#{==:#{window_panes},1}",
		"split-window -dhE -t %0 ; new-window -dE", "if -F '#{@skid_live}' 'skid-retire rail'",
		";", "skid-select-stage",
		";", "skid-visit-layout",
		";", "respawn-pane", "-k", "-t", "%1", "--",
	}
	args = append(args, paneCommand(client.command, "stage", client.config, "--outcome", outcome, "--ref", ref)...)
	args = append(args, ";", "set-option", "-s", "@skid_visit", visit,
		";", "set-option", "-s", "@skid_live", "1",
		";", "set-option", "-s", "@skid_end", "",
		";", "skid-mark-return",
		";", "skid-layout")
	if _, err := client.run(args...); err != nil {
		// A failed spawn can leave the empty stage selected at its proposed size.
		// Layout reads the recorded visit, so it also preserves a successful spawn.
		_, layoutErr := client.run("skid-layout")
		return visit, errors.Join(err, layoutErr)
	}
	return visit, nil
}

func (client *Client) Keys(visit string, stage bool) error {
	action := "skid-rail-keys"
	if stage {
		action = "skid-stage-keys"
	}
	return client.whileLive(visit, action+" ; skid-layout")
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
	path := filepath.Join(client.directory, "outcome-"+visit)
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
	if (out.Kind != PostReadyDisconnect && out.Kind != StageOther) || out.Summary == "" {
		return StageOutcome{}, errors.Join(errors.New("invalid stage outcome"), removeErr)
	}
	return out, removeErr
}

func (client *Client) Paint(gold, quiet string, dim bool) error {
	border := "default"
	if quiet != "" {
		border = "fg=" + quiet
	}
	args := []string{"set-option", "-w", "pane-border-style", border,
		";", "set-option", "-w", "pane-active-border-style", "fg=" + gold,
		";", "set-option", "-p", "-t", "%0", "pane-active-border-style", border}
	if dim {
		args = append(args, ";", "set-option", "-w", "window-style", "fg="+quiet,
			";", "set-option", "-w", "window-active-style", "fg=terminal")
	}
	_, err := client.run(args...)
	return err
}

// Side paints the frame into the side pane, shown or parked, then publishes its
// controls revision: tmux runs that last command once display-message -I has read
// the whole frame. Every row of the frame begins with a cursor address: a
// parked pane keeps no wrapped row.
func (client *Client) Side(frame string, paint int) error {
	_, err := client.runInput(strings.NewReader(frame),
		"set-option", "-p", "-t", "%2", "scroll-on-clear", "off",
		";", "set-option", "-p", "-t", "%2", "window-style", "fg=terminal",
		";", "display-message", "-I", "-t", "%2",
		";", "set-option", "-s", "@skid_side_paint", strconv.Itoa(paint))
	return err
}

// Review opens a private client overlay. Its PTY never participates in stage sizing.
func (client *Client) Review(ctx context.Context, opening []byte) ([]byte, error) {
	file, err := os.CreateTemp(client.directory, "review-")
	if err != nil {
		return nil, err
	}
	path := file.Name()
	defer os.Remove(path)
	defer os.Remove(path + ".return")
	_, err = file.Write(opening)
	if err = errors.Join(err, file.Close()); err != nil {
		return nil, err
	}
	args := []string{"display-popup", "-E", "-B", "-w", "100%", "-h", "100%", "-e", "SKID_REVIEW_OPEN=" + path, "--"}
	args = append(args, paneCommand(client.command, "review-reader", client.config)...)
	if err := client.control(ctx, args...).Run(); err != nil {
		return nil, fmt.Errorf("reader closed with an error: %w", err)
	}
	result, err := os.ReadFile(path + ".return")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return result, err
}

func (client *Client) run(args ...string) (string, error) {
	return client.runInput(nil, args...)
}

func (client *Client) runInput(input io.Reader, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	command := client.control(ctx, args...)
	command.Stdin = input
	output, err := command.Output()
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
