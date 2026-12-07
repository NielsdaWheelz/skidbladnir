package tmux

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

//go:embed raw_pane.conf
var rawPaneConfig []byte

// The outer namespace and the host's private tmux socket directory identify the raw server.
// It never appears in the user's workspace's list of sessions.
func (client Client) rawServer() Client {
	key := sha256.Sum256([]byte(client.socketName))
	return Client{path: client.path, socketName: fmt.Sprintf("skid-raw-%x", key[:8])}
}

// ProjectTerminalHost supplies the same binary, shell and socket namespace to
// a checkout worker launching a project action on this managed terminal server.
func (client Client) ProjectTerminalHost(server ServerIdentity) map[string]string {
	exe, _ := os.Executable()
	return map[string]string{"tmux": client.path, "namespace": client.socketName, "raw": client.rawServer().socketName, "helper": exe, "shell": client.shellPath,
		"guard": andFormatConditions(serverLifetimeConditions(server))}
}

// RawTerminalCommand is used only for a new shell explicitly created through Skid.
func (client Client) RawTerminalCommand(directory, generation, launch string, holdInput bool) ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	args := []string{"--", exe, "terminal-own", client.path, client.rawServer().socketName, generation,
		base64.RawURLEncoding.EncodeToString([]byte(directory)), base64.RawURLEncoding.EncodeToString([]byte(client.shellPath)), base64.RawURLEncoding.EncodeToString([]byte(launch))}
	if holdInput {
		args = append(args, "hold-input")
	}
	return args, nil
}

// OwnRawTerminal becomes the permanent tmux client in the outer pane. The shell
// executes the normal login startup with its outer workspace's TMUX and TMUX_PANE.
func OwnRawTerminal(args []string) error {
	holdInput := len(args) == 7 && args[6] == "hold-input"
	if (len(args) != 5 && len(args) != 6 && !holdInput) || !filepath.IsAbs(args[0]) || !socketNamePattern.MatchString(args[1]) || !api.ValidUUID(args[2]) {
		return errors.New("invalid owned terminal invocation")
	}
	outer, pane := os.Getenv("TMUX"), os.Getenv("TMUX_PANE")
	at := strings.LastIndexByte(outer, ',')
	if at <= 0 || !ValidID(pane, '%') {
		return errors.New("owned terminal requires an outer pane")
	}
	first := strings.LastIndexByte(outer[:at], ',')
	if first <= 0 || !filepath.IsAbs(outer[:first]) {
		return errors.New("invalid outer terminal socket")
	}
	// This exact pane and PID must still be the foreground anchor before a new
	// shell is born. An invocation typed by hand inside an existing pane cannot adopt it.
	outerClient, err := New(args[0], "")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	value, err := outerClient.Output(ctx, "check-outer-pane", "-S", outer[:first], "display-message", "-p", "-t", pane, "#{pane_id}|#{pane_pid}|#{pane_tty}|#{history_limit}")
	parts := strings.Split(value, "|")
	if err != nil || len(parts) != 4 || parts[0] != pane || parts[1] != strconv.Itoa(os.Getpid()) || !strings.HasPrefix(parts[2], "/dev/") {
		return errors.New("outer terminal changed before shell launch")
	}
	history, err := strconv.ParseUint(parts[3], 10, 31)
	if err != nil || strconv.FormatUint(history, 10) != parts[3] {
		return errors.New("invalid outer terminal history limit")
	}
	cwd, err := base64.RawURLEncoding.DecodeString(args[3])
	if err != nil || !filepath.IsAbs(string(cwd)) {
		return errors.New("invalid terminal directory")
	}
	directory := filepath.Dir(outer[:first])
	config := filepath.Join(directory, args[1]+".conf")
	if err := privatefile.WriteFile(config, rawPaneConfig); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	// tmux transfers this launcher's values through its native client protocol.
	// A shared server can also supply old globals. The shell takes only names
	// present at this birth. Values never enter arguments or a temporary file.
	environment := tmuxEnvironment()
	names := []string{"TMUX", "TMUX_PANE", "SHELL"}
	for _, entry := range environment {
		name, _, _ := strings.Cut(entry, "=")
		names = append(names, name)
	}
	allowed := base64.RawURLEncoding.EncodeToString([]byte(strings.Join(names, "\x00")))
	launch := ""
	if len(args) >= 6 {
		launch = args[5]
	}
	argv := []string{args[0], "-u", "-S", filepath.Join(directory, args[1]), "-f", config,
		"set-option", "-g", "history-limit", parts[3], ";", "new-session", "-s", args[2],
		"-e", "SKID_RAW_ANCHOR=" + parts[2], "-e", "SKID_RAW_PANE=" + pane, "-c", formatLiteral(string(cwd)), "--",
		"/usr/bin/env", "TMUX=" + outer, "TMUX_PANE=" + pane, exe, "terminal-exec", args[3], launch, args[4], allowed,
		";", "set-option", "-t", "=" + args[2] + ":", "history-limit", parts[3]}
	if holdInput {
		argv = append(argv, ";", "select-pane", "-d", "-t", "="+args[2]+":")
	}
	return syscall.Exec(args[0], argv, environment)
}

// RawOwner links a workspace pane's root process to the identical inner tmux
// client. A new shell gets a new session name even if tmux reuses its outer pane ID.
type RawOwner struct {
	api.RawPane
	OuterPID, ShellPID      int
	Title                   string // title set by the application in the inner pane
	Viewers                 int    // attached clients other than the permanent anchor
	workspaceClients        int
	InnerPane, InnerSession string
	InnerServer             ServerIdentity
}

// readRawAnchors observes the private server's anchors. During a presence
// check, the same snapshot must also contain the admitted viewer at its tty.
func (client Client) readRawAnchors(ctx context.Context, viewer *Attachment) (map[int]RawOwner, error) {
	filter := "#{==:#{client_tty},#{SKID_RAW_ANCHOR}}"
	viewerPID := ""
	if viewer != nil {
		viewerPID = strconv.Itoa(viewer.command.Process.Pid)
		filter = "#{||:" + filter + ",#{==:#{client_pid}," + viewerPID + "}}"
	}
	fields := inventoryFields("client_pid", "SKID_RAW_PANE", "session_id", "session_name", "pane_id", "pane_pid", "pane_current_path", "pane_current_command", "session_windows", "window_panes", "session_attached", "client_tty", "SKID_RAW_ANCHOR", "pane_title")
	server, data, err := client.rawServer().batch(ctx, commandText("list-clients", "-f", filter, "-F", fields))
	if err != nil {
		return nil, err
	}
	anchors := map[int]RawOwner{}
	seenViewer := false
	for len(data) > 0 {
		f, rest, err := parseInventoryFields(data, 14, "owned_terminal")
		if err != nil {
			return nil, err
		}
		data = rest
		if viewer != nil && f[0] == viewerPID {
			seenViewer = server == viewer.spec.Shell.Server && f[2] == viewer.spec.Shell.SessionID && f[3] == viewer.spec.Shell.Generation && f[4] == viewer.spec.Shell.PaneID && f[11] == viewer.clientTTY
		}
		if f[11] != f[12] {
			continue
		}
		anchorPID, anchorErr := strconv.Atoi(f[0])
		shellPID, shellErr := strconv.Atoi(f[5])
		clients, clientsErr := strconv.Atoi(f[10])
		if anchorErr != nil || shellErr != nil || clientsErr != nil || clients < 1 || anchorPID <= 0 || shellPID <= 0 || !ValidID(f[1], '%') || !ValidID(f[2], '$') || !api.ValidUUID(f[3]) || !ValidID(f[4], '%') || f[8] != "1" || f[9] != "1" {
			continue
		}
		anchors[anchorPID] = RawOwner{
			RawPane:  api.RawPane{PaneID: f[1], Generation: f[3], CWD: f[6], Command: f[7]},
			OuterPID: anchorPID, ShellPID: shellPID, InnerSession: f[2], InnerPane: f[4], InnerServer: server,
			Viewers: clients - 1, Title: f[13],
		}
	}
	if viewer != nil && !seenViewer {
		return nil, ErrAttachmentIdentityMismatch
	}
	return anchors, nil
}

// ReadRawPanes locates the anchor in both running servers. Session links can put
// one physical pane in more than one outer session, so results are keyed by session.
func (client Client) ReadRawPanes(ctx context.Context, outer ServerIdentity) (map[string][]RawOwner, error) {
	return client.readRawPanes(ctx, outer, nil)
}

func (client Client) readRawPanes(ctx context.Context, outer ServerIdentity, viewer *Attachment) (map[string][]RawOwner, error) {
	anchors, err := client.readRawAnchors(ctx, viewer)
	if err != nil || len(anchors) == 0 {
		return nil, err
	}
	panes, attached, err := client.readOuterPaneProcesses(ctx, outer)
	if err != nil {
		return nil, err
	}
	result := map[string][]RawOwner{}
	for _, p := range panes {
		owner, ok := anchors[p.PID]
		if !ok || owner.PaneID != p.PaneID {
			continue
		}
		owner.WindowID, owner.WindowIndex, owner.PaneIndex = p.WindowID, p.WindowIndex, p.PaneIndex
		owner.workspaceClients = attached[p.SessionID]
		result[p.SessionID] = append(result[p.SessionID], owner)
	}
	return result, nil
}

func (owner RawOwner) shellTarget() PaneTarget {
	return PaneTarget{Server: owner.InnerServer, SessionID: owner.InnerSession, PaneID: owner.InnerPane, Generation: owner.Generation}
}

func (client Client) AttachRawPane(lifetime, startup context.Context, workspace PaneTarget, owner RawOwner, cols, rows int) (*Attachment, error) {
	return client.rawServer().startAttachment(lifetime, startup, attachmentSpec{
		Workspace: client, WorkspaceTarget: workspace,
		Shell: owner.shellTarget(), Columns: cols, Rows: rows,
	})
}

// RunShellCommand uses the new shell's inner PTY and tmux generation guard.
func (client Client) RunShellCommand(ctx context.Context, owner RawOwner, command string, revalidate func() error) error {
	return client.PasteRawTerminal(ctx, owner, command, "", revalidate)
}

func (client Client) PasteRawTerminal(ctx context.Context, owner RawOwner, command, stamp string, revalidate func() error) error {
	target := owner.shellTarget()
	target.ScreenStamp = stamp
	target.Directory = owner.CWD
	return client.rawServer().Paste(ctx, target, command, revalidate)
}

// PasteAssignment sends only to the admitted stock process. Its pane runs
// through exec, so a terminated agent leaves no login shell to receive input.
func (client Client) PasteAssignment(ctx context.Context, owner RawOwner, pid int, brief string, verify func() error) error {
	if owner.ShellPID != pid {
		return ErrTargetChanged
	}
	target := owner.shellTarget()
	target.ProcessID = pid
	target.InputHeld = true
	raw := client.rawServer()
	return raw.withPasteBuffer(ctx, target, brief, func(paste string) error {
		if err := verify(); err != nil {
			return err
		}
		return raw.write(ctx, target, commandText("select-pane", "-e", "-t", target.PaneID)+" ; "+paste+" ; "+commandText("send-keys", "-t", target.PaneID, "Enter"))
	})
}

// RawGenerationPresent also finds a session whose outer anchor has detached.
func (client Client) RawGenerationPresent(ctx context.Context, generation string) (bool, error) {
	filter := "#{==:#{session_name}," + formatLiteral(generation) + "}"
	_, data, err := client.rawServer().batch(ctx, commandText("list-sessions", "-f", filter, "-F", "#{session_id}"))
	return len(data) != 0, err
}

// Terminate the exact process while it still owns the guarded pane. Killing
// the tmux pane alone can leave stock agy running after its terminal vanishes.
func (client Client) RetireAssignment(ctx context.Context, owner RawOwner, pid int, inputHeld, force bool) error {
	if owner.ShellPID != pid {
		return ErrTargetChanged
	}
	target := owner.shellTarget()
	target.ProcessID, target.InputHeld = pid, inputHeld
	signal := "TERM"
	if force {
		signal = "KILL"
	}
	return client.rawServer().write(ctx, target, commandText("run-shell", "kill -"+signal+" "+strconv.Itoa(pid)))
}

func (client Client) RawKeys(ctx context.Context, owner RawOwner, keys []string) error {
	return client.rawServer().Keys(ctx, owner.shellTarget(), keys)
}

// CaptureRawPane reads the real shell history or the real alternate screen.
func (client Client) CaptureRawPane(ctx context.Context, owner RawOwner, maxBytes int) (Capture, error) {
	return client.rawServer().CapturePane(ctx, owner.shellTarget(), maxBytes)
}

// A redraw on an attached client can erase real trailing spaces. Read the
// owning PTY's grid under its lifetime/generation guard, never the redraw.
func (client Client) CaptureShellGrid(ctx context.Context, owner RawOwner) (api.TerminalGrid, error) {
	target := owner.shellTarget()
	var out bytes.Buffer
	cmd := client.rawServer().command(ctx, &out, "if-shell", "-F", "-t", target.SessionID, target.condition(), commandText("capture-pane", "-pFTN", "-t", target.PaneID), commandText("display-message", "-p", "-l", identityMismatchMarker))
	if err := cmd.Run(); err != nil {
		return api.TerminalGrid{}, ErrUnavailable
	}
	output := strings.TrimSuffix(out.String(), "\n")
	if output == identityMismatchMarker {
		return api.TerminalGrid{}, ErrTargetChanged
	}
	grid := api.TerminalGrid{Generation: owner.Generation}
	for row := range strings.SplitSeq(output, "\n") {
		flags, words, ok := strings.Cut(row, " ")
		if !ok {
			return api.TerminalGrid{}, ErrUnavailable
		}
		grid.Rows = append(grid.Rows, words)
		grid.Wrapped = append(grid.Wrapped, strings.Contains(flags, "W"))
	}
	return grid, nil
}
