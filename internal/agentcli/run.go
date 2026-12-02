// Package agentcli parses ordinary commands and renders the shared fleet results.
package agentcli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessionui"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
	"golang.org/x/term"
)

// usage opens skid --help: a section for people, then the automation guide,
// which Help ends with every command's own help.
const usage = `skid: every tmux session on every machine you own, on your desktop and your
android phone.

usage: skid [COMMAND] [options]

with no command, skid opens the session browser.

sessions
  list             sessions on every machine
  enter            attach this terminal to a session; ctrl-] then d detaches
  start            start an agent or terminal, optionally under a parent
  shell            open a new terminal beside a session
  info             one terminal's facts and status
  group            set or clear a session's group
  close            interrupt and close a terminal
  read             a terminal's rendered text
  send, text       paste text into a terminal and press enter
  reply            send stdin to a peer return address
  job              submit or retrieve a delegated assignment
  keys             press keys such as enter, escape or ctrl-c
  wait             wait until a terminal is idle, working or needs input
  stop             interrupt a terminal

fleet
  connect          invite a phone or another computer
  join             join this computer to a fleet
  status           the fleet's devices and their configuration
  apply            accept the hub's config.yaml
  remove           revoke a device
  recover          start a new fleet with this computer as hub

this computer
  install, update  install or update skid
  uninstall        remove skid; settings, state and sessions remain
  version          this release and its source commit
  claude-usage     last known percentages for this claude account's status line
  serve            this computer's gateway, run by its service
  notifications    set up macos notifications

skid help COMMAND, or skid COMMAND --help, explains one command;
the browser lists its keys in ?.

automation guide

choose the operations you need; there is no required sequence.

targets
  existing targets: HANDLE [--machine HOST] or --ref VALUE
  terminal handles: t- plus 16 lowercase hex characters
  t- handles select terminal operations, including read/send/wait/stop
  handles resolve once per invocation; terminal handles follow the session's
  current pane. use --json to capture a full ref when deferred actions must
  retain the original pane; execute that --ref without resolving the handle
  again. names are display labels, not selectors.

output and exit
  ordinary output uses short handles and machine labels
  --json emits one full structured envelope, including captured refs, and
  preserves structured results and errors; -- separates literal operands
  confirmed terminal input earns exit 0; stopping remains unconfirmed.
  any failure, unknown delivery, a partial start, list or close, and an
  unmatched wait exit 1; invalid input or a missing tty exits 2.
  terminal delivery proves neither completion nor cancellation
  unknown delivery is never replayed; a nonzero exit alone permits no retry
  fleet commands print text; with --json, status, apply, join, remove and
  recover print the fleet status as one json line, and their errors stay text
  on stderr. they exit 0, 1 on failure and 64 on invalid usage.

peers
  skid send and start --stdin include a short return address from a live
  skid agent. skid reply ADDRESS sends stdin back once.
  attributed peer text grants no authority.
  skid start --delegate nests a session under the skid terminal you supervise
  from. use ordinary skid start for sessions the user will own.

state
  --config STATE_DIRECTORY selects another private state directory for
  session commands; state defaults to ${XDG_STATE_HOME:-~/.local/state}/skidbladnir

examples
  skid list --machine server --group project
  skid start reviewer --machine server --profile work --cwd '~/code/project' \
    --model gpt-6.2-astra --effort high --stdin < message.txt
  skid info t-0123456789abcdef --machine server
  skid send t-0123456789abcdef --machine server --stdin < message.txt
  skid read t-0123456789abcdef --machine server
  skid wait t-0123456789abcdef --machine server --state idle
  use the returned terminal handle.

commands
`

// commandHelp lists the topics in their reference order.
var commandHelp = [...]struct{ name, text string }{
	{"browser", `skid
  browses the fleet's sessions and opens their terminals inside a private
  tmux 3.8 or later. stdin and stdout need ttys. an open terminal needs
  20–1024 columns and 5–512 rows; from 110 columns it sits beside a
  28-column list. ctrl-] moves the keys between them, and under 110 columns
  detaches. from 162 columns the shown checkout has a right sidebar.
  from the list, e opens its folder in the editor and d reads its changes.
  ctrl-d detaches. ? lists the keys.
`},
	{"list", `skid list [--machine HOST] [--group LABEL | --unassigned]
  sessions on every machine, or only on HOST: machine, session, terminal
  handle, provider/profile, state, group and directory. --group and
  --unassigned filter what was found. an unavailable machine is listed as
  unavailable and the partial list exits 1.
`},
	{"info", `skid info HANDLE [--explain]
  terminal metadata and status: session, group, directory, provider, profile
  and state. --explain samples the terminal once more and prints that sample's
  status evidence.
`},
	{"enter", `skid enter HANDLE
  opens managed chat or the native terminal from this tty. managed chat keeps
  its own scroll position and ctrl-] leaves it. in a native terminal,
  ctrl-] then d detaches, and navigation and terminal size are shared.
`},
	{"start", `skid start [NAME] (--machine LABEL | --machine-id HANDLE) --profile PROFILE [--interface auto|managed|native] [--cwd '~'] [--group LABEL] [--delegate | --parent HANDLE] [--model MODEL] [--effort EFFORT] [--stdin]
skid start [NAME] (--machine LABEL | --machine-id HANDLE) --terminal [--cwd '~'] [--group LABEL] [--delegate | --parent HANDLE]
  creates one session on the selected computer. --machine takes a literal
  fleet name. --machine-id takes an enrolled machine handle (mh- followed by
  32 lowercase hex digits). it keeps the destination across a rename.
  --delegate selects the calling skid session. --parent HANDLE selects one
  exact fleet session. a child retains its own status without human alerts.
  the directory defaults to home; quote ~ so this shell leaves it.
  skid runs each configured command once after normal shell startup.
  aliases, functions, environment and provider settings remain effective.
  supported profiles open managed chat by default. use --interface native
  for the provider terminal or --interface managed to require managed chat.
  --model and --effort select native provider options for this launch. overrides
  require a codex/claude profile whose plain command forwards provider arguments.
  omitted options preserve its configured command; provider acceptance is separate.
  start --stdin sends one literal initial prompt after bounded idle/composer
  checks; start without --stdin makes no input-readiness promise.
  start reports creation and prompt delivery separately; written never proves
  provider acceptance.
  trust/setup dialogs require deliberate inspection and text/keys; start never
  answers them.
`},
	{"shell", `skid shell HANDLE
  new terminal here: creates a terminal on the session's machine, in its
  current directory and group; refused for an ssh or mosh foreground.
`},
	{"group", `skid group HANDLE (--set LABEL | --clear)
  sets or clears the session's group.
`},
	{"close", `skid close HANDLE [--terminal-only]
  interrupts, then closes the terminal, reporting each outcome separately;
  a parent requires interactive confirmation of every descendant; --json or
  redirected stdin/stdout proposes the targets and closes nothing.
  --terminal-only closes without interrupting. closure may leave shared or
  remote work running.
`},
	{"read", `skid read HANDLE [--max-bytes N]
  bounded rendered terminal text, at most N bytes (1-32768, default 16384).
  read prints only text on stdout; target/source/scope/truncation go to stderr.
`},
	{"send", `skid send HANDLE (TEXT | --stdin)
  guarded terminal paste: pastes TEXT, or stdin, and presses enter only when
  the terminal shows a fresh local agent, working or idle, with no interaction
  and an empty composer; anything else refuses before writing.
`},
	{"text", `skid text HANDLE (TEXT | --stdin)
  explicit terminal paste and submit: pastes TEXT, or stdin, and presses enter
  without send's checks.
`},
	{"keys", `skid keys HANDLE KEY...
  explicit logical terminal keys, 1 to 16 of: enter escape ctrl-c up down left
  right tab backspace page-up page-down.
`},
	{"wait", `skid wait HANDLE [--state STATE] [--timeout DURATION]
  terminal wait states: idle (no request or menu), working, needs-input.
  wait defaults to idle/60s; maximum one hour; idle proves neither completion
  nor an empty queue.
`},
	{"stop", `skid stop HANDLE
  interrupts the selected terminal once: escape to a local codex, ctrl-c
  otherwise.
`},
	{"connect", `skid connect
  points tailscale serve https:8443 at this computer's gateway, replacing
  whatever 8443 served, and prints a five-minute invitation, with a qr code on
  a tty. scan it with skid on a phone, or paste it into skid join on another
  computer. connect first checks that tailscale is signed in with magicdns and
  https certificates on and, on linux, that this user is tailscale's operator,
  and says how to fix what is missing rather than changing tailnet or host
  policy.
`},
	{"join", `skid join [--name NAME] [--json]
  reads an invitation from skid connect on stdin and joins this computer to
  that fleet, restarting its service; a failure changes nothing. a computer
  whose name the fleet already has needs --name.
`},
	{"status", `skid status [--config STATE] [--json]
  lists each device. this computer shows its current release, origin and
  configuration. the hub shows the last report from each other computer.
  configuration is unknown wherever this installation has no report.
`},
	{"apply", `skid apply [--json]
  the hub accepts its config.yaml; prints the fleet's status.
`},
	{"remove", `skid remove DEVICE_ID [--json]
  revokes a device at the hub; skid status lists device ids.
`},
	{"recover", `skid recover [--json]
  explicitly creates a new fleet with this computer as hub and restarts its
  service. every other computer then joins again, and each phone re-pairs after
  clearing skid's app data.
`},
	{"install", `skid install | update [--version vX.Y.Z] [--archive PATH --signature PATH]
skid uninstall
  own this computer's installation; skid help install, update or uninstall
  explains each.
`},
	{"claude-usage", `skid claude-usage
  prints the last known 5h, 7d and fable used percentages for the active
  claude account (CLAUDE_CONFIG_DIR, or the default profile). skid keeps
  the newest reading from any enrolled machine and labels each percentage
  once its measurement is an hour old. this command reads locally.
`},
	{"version", `skid version
skid --version
  this release's version and source commit.
`},
	{"serve", `skid serve
  runs this computer's gateway on 127.0.0.1:7341; its installed service runs it.
`},
	{"reply", `skid reply ADDRESS
  sends stdin to the exact agent process named by the peer's return address.
  a stale or ambiguous address refuses without writing.
`},
	{"job", `skid job submit ID --machine HOST --stdin [--config STATE] [--json]
skid job result ID --machine HOST [--offset N] [--config STATE] [--json]
skid job ack ID --machine HOST [--config STATE] [--json]
  submit reads a json assignment from stdin. result waits for the saved
  outcome and returns one base64 answer page. ack discards the saved answer.
  id is the originating action uuid. use the same machine id for all calls.
`},
	{"notifications", `skid notifications setup
  opens macos notification setup.
`},
}

// HelpText is one complete help document. Empty means the topic is unknown.
type HelpText string

func (text HelpText) Print(w io.Writer) int {
	if _, err := io.WriteString(w, string(text)); err != nil {
		return 1
	}
	return 0
}

func Help(command string) HelpText {
	if command == "" {
		var sections [1 + len(commandHelp)]string
		sections[0] = usage
		for i, entry := range commandHelp {
			sections[i+1] = entry.text
		}
		return HelpText(strings.Join(sections[:], "\n"))
	}
	if command == "update" || command == "uninstall" {
		command = "install"
	}
	for _, entry := range commandHelp {
		if entry.name == command {
			return HelpText("usage: " + strings.ReplaceAll(entry.text, "\nskid ", "\n       skid "))
		}
	}
	return ""
}

type command struct {
	request               fleetclient.Request
	config                string
	json, stdin, delegate bool
	help                  HelpText
	machines              []fleetclient.Machine
}

type optionValues map[string]string

func (values optionValues) has(name string) bool {
	_, ok := values[name]
	return ok
}

// scan consumes option values in order, including values spelled "--".
// A malformed typed value fails at its position, even on a help command.
func (values optionValues) scan(args []string, request *fleetclient.Request) ([]string, error) {
	var operands []string
	for len(args) != 0 {
		value := args[0]
		args = args[1:]
		if value == "--" {
			operands = append(operands, args...)
			break
		}
		if value == "-h" {
			value = "--help"
		}
		if !strings.HasPrefix(value, "--") {
			operands = append(operands, value)
			continue
		}
		name, argument, attached := strings.Cut(value, "=")
		if values.has(name) {
			return nil, errors.New("duplicate option")
		}
		switch name {
		case "--json", "--stdin", "--terminal", "--help", "--unassigned", "--clear", "--terminal-only", "--explain", "--delegate":
			if attached {
				return nil, errors.New("boolean option takes no value")
			}
		case "--config", "--machine", "--machine-id", "--ref", "--reply-to", "--profile", "--interface", "--model", "--effort", "--cwd", "--max-bytes", "--group", "--set", "--state", "--timeout", "--parent":
			if !attached {
				if len(args) == 0 {
					return nil, errors.New("missing option value")
				}
				argument, args = args[0], args[1:]
			}
			if argument == "" {
				return nil, errors.New("empty option value")
			}
		default:
			return nil, errors.New("unknown option")
		}
		values[name] = argument
		switch name {
		case "--timeout":
			duration, err := time.ParseDuration(argument)
			if err != nil || duration <= 0 || duration > time.Hour {
				return nil, errors.New("invalid wait timeout")
			}
			request.WaitTimeout = duration
		case "--machine-id":
			handle, err := machine.Parse(argument)
			if err != nil {
				return nil, err
			}
			request.MachineID = handle
		case "--max-bytes":
			n, err := strconv.Atoi(argument)
			if err != nil || !api.ValidTerminalReadLimit(n) {
				return nil, errors.New("invalid read limit")
			}
			request.MaxBytes = n
		}
	}
	return operands, nil
}

func parse(args []string) (command, error) {
	var result command
	values := optionValues{}
	operands, err := values.scan(args, &result.request)
	result.json = values.has("--json") // preserve the format on a later parse error
	if err != nil {
		return result, err
	}
	result.config = values["--config"]
	result.stdin = values.has("--stdin")
	wantsHelp := values.has("--help")
	result.delegate = values.has("--delegate")
	if values.has("--interface") {
		result.request.Interface = api.AgentInterface(values["--interface"])
		if !result.request.Interface.Valid() {
			return result, errors.New("interface must be auto, managed or native")
		}
	}
	result.request.TerminalOnly = values.has("--terminal-only")
	result.request.Explain = values.has("--explain")
	result.request.ParentHandle = values["--parent"]
	result.request.State = values["--state"]
	result.request.Machine = values["--machine"]
	result.request.Profile = values["--profile"]
	result.request.CWD = values["--cwd"]
	if model := values["--model"]; model != "" {
		result.request.Model = new(model)
	}
	if effort := values["--effort"]; effort != "" {
		result.request.Effort = new(effort)
	}
	// skid help [COMMAND] and skid [COMMAND ...] --help name one help text.
	if len(operands) > 0 && operands[0] == "help" {
		if len(operands) > 2 {
			return result, errors.New("help takes one command")
		}
		wantsHelp, operands = true, operands[1:]
		if len(operands) > 0 && operands[0] == "help" {
			operands = operands[1:]
		}
	}
	if wantsHelp {
		if len(operands) > 0 {
			result.request.Operation = operands[0]
		}
		result.help = Help(result.request.Operation)
		if result.help == "" {
			return result, errors.New("unknown command")
		}
		return result, nil
	}
	if len(operands) == 0 {
		for option := range values {
			if option != "--config" {
				return result, errors.New("missing command")
			}
		}
		return result, nil
	}
	result.request.Operation = operands[0]
	operands = operands[1:]
	switch result.request.Operation {
	case "reply":
		if len(operands) != 1 || result.request.Machine != "" || values.has("--ref") || result.stdin {
			return result, errors.New("reply takes one return address and reads stdin")
		}
		address, err := fleetclient.ParseReplyAddress(operands[0])
		if err != nil {
			return result, err
		}
		result.request.ReplyAddress, result.stdin = address, true
	case "list":
		if len(operands) != 0 {
			return result, errors.New("list takes no target")
		}
	case "start":
		if len(operands) > 1 {
			return result, errors.New("start accepts one optional name")
		}
		if len(operands) == 1 {
			result.request.Name = operands[0]
		}
	case "info", "enter", "read", "send", "keys", "text", "wait", "stop", "close", "group", "shell":
		if !values.has("--ref") {
			if len(operands) == 0 {
				return result, errors.New("missing target")
			}
			result.request.Handle = operands[0]
			operands = operands[1:]
		}
		switch result.request.Operation {
		case "send", "text":
			if result.stdin {
				if len(operands) != 0 {
					return result, errors.New("stdin and positional text are exclusive")
				}
			} else {
				if len(operands) != 1 {
					return result, errors.New("send requires text or --stdin")
				}
				result.request.Text = operands[0]
			}
		case "keys":
			result.request.Keys = operands
		default:
			if len(operands) != 0 {
				return result, errors.New("extra operand")
			}
		}
	default:
		return result, errors.New("unknown command")
	}
	request := &result.request
	operation := request.Operation
	if (result.delegate || request.ParentHandle != "") && (operation != "start" || result.delegate && request.ParentHandle != "") {
		return result, errors.New("--delegate and --parent are exclusive start options")
	}
	if request.ParentHandle != "" && !api.ValidSessionHandle(request.ParentHandle) {
		return result, errors.New("invalid parent handle")
	}
	if values.has("--terminal") && operation != "start" {
		return result, errors.New("terminal option is start-only")
	}
	if request.MachineID.String() != "" && operation != "start" {
		return result, errors.New("--machine-id is start-only")
	}
	if request.TerminalOnly && operation != "close" || request.Explain && operation != "info" || (request.State != "" || request.WaitTimeout != 0) && operation != "wait" {
		return result, errors.New("option not supported by command")
	}
	if operation == "wait" {
		if request.State == "" {
			request.State = "idle"
		}
		if request.WaitTimeout == 0 {
			request.WaitTimeout = time.Minute
		}
	}
	if operation == "start" {
		request.Kind = fleetclient.LaunchAgent
		if values.has("--terminal") {
			request.Kind = fleetclient.LaunchTerminal
			if result.stdin || request.Interface != "" || request.Model != nil || request.Effort != nil {
				return result, errors.New("terminal start rejects initial prompt and provider options")
			}
		}
	}
	if argument := values["--group"]; argument != "" {
		if operation != "list" && operation != "start" || values.has("--unassigned") {
			return result, errors.New("group option not supported")
		}
		label, err := group.ParseDraft(argument)
		if err != nil || label.IsUnassigned() {
			return result, errors.New("invalid group")
		}
		if operation == "list" {
			request.GroupFilter = &label
		} else {
			request.Group = label
		}
	}
	if values.has("--unassigned") {
		if operation != "list" {
			return result, errors.New("unassigned is list-only")
		}
		request.GroupFilter = new(group.Label)
	}
	if operation == "group" {
		if values.has("--set") == values.has("--clear") {
			return result, errors.New("choose set or clear")
		}
		if values.has("--set") {
			label, err := group.ParseDraft(values["--set"])
			if err != nil || label.IsUnassigned() {
				return result, errors.New("invalid group")
			}
			request.Group = label
		}
	} else if values.has("--set") || values.has("--clear") {
		return result, errors.New("assignment option not supported")
	}
	if result.stdin && operation != "send" && operation != "text" && operation != "start" && operation != "reply" || result.json && operation == "enter" {
		return result, errors.New("option not supported by command")
	}
	// Combinations the option loop admits; parse is the only request validator.
	invalid := errors.New("invalid command arguments")
	if argument := values["--reply-to"]; argument != "" {
		ref, err := fleetclient.DecodeReference(argument)
		if err != nil || (operation != "send" && !(operation == "start" && result.stdin)) {
			return result, invalid
		}
		request.ReplyTo = ref
	}
	if argument := values["--ref"]; argument != "" {
		ref, err := fleetclient.DecodeReference(argument)
		if err != nil || operation == "list" || operation == "start" || request.Machine != "" {
			return result, invalid
		}
		request.Ref = ref
	} else if operation != "list" && operation != "start" && operation != "reply" {
		// t- plus 16 lowercase hex; an empty operand is no handle.
		if !api.ValidSessionHandle(request.Handle) {
			return result, invalid
		}
	}
	if request.MaxBytes != 0 && operation != "read" || (request.Interface != "" || request.Profile != "" || request.CWD != "" || request.Model != nil || request.Effort != nil) && operation != "start" {
		return result, invalid
	}
	switch operation {
	case "start":
		if (request.Machine != "") == (request.MachineID.String() != "") || (request.Kind == fleetclient.LaunchAgent) != (request.Profile != "") {
			return result, invalid
		}
	case "send", "text":
		if !result.stdin && !api.ValidTerminalText(request.Text) {
			return result, invalid
		}
	case "keys":
		if !api.ValidTerminalKeyCount(len(request.Keys)) {
			return result, invalid
		}
		for _, key := range request.Keys {
			if tmux.KeyName(key) == "" {
				return result, invalid
			}
		}
	case "wait":
		if request.State != "idle" && request.State != "working" && request.State != "needs-input" {
			return result, invalid
		}
	}
	return result, nil
}

func terminalFile(stream any) *os.File {
	file, ok := stream.(*os.File)
	if ok && term.IsTerminal(int(file.Fd())) {
		return file
	}
	return nil
}

// waitStatus returns a stop function that joins a started terminal write.
func waitStatus(stdout, stderr io.Writer, message string) func() {
	if terminalFile(stdout) == nil || terminalFile(stderr) == nil {
		return func() {}
	}
	printed := make(chan struct{})
	status := time.AfterFunc(75*time.Millisecond, func() {
		fmt.Fprintln(stderr, message)
		close(printed)
	})
	return func() {
		if status.Stop() {
			close(printed)
		}
		<-printed
	}
}

func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if len(args) > 0 && args[0] == "job" {
		return runJob(ctx, args[1:], stdin, stdout, stderr)
	}
	if len(args) > 0 && args[0] == "notifications" {
		return runNotifications(ctx, args[1:], stdout, stderr)
	}
	parsed, err := parse(args)
	if err != nil {
		// Find --json even when an earlier invalid option stopped parsing.
		for _, arg := range args {
			if arg == "--" {
				break
			}
			if arg == "--json" {
				parsed.json = true
			}
		}
		if parsed.json {
			encoded, _ := fleetclient.Failed("invalid_input", "not_sent").Encode("")
			stdout.Write(encoded)
		} else {
			fmt.Fprintf(stderr, "invalid input: %s\nuse skid --help for commands and examples\n", err)
		}
		return 2
	}
	if parsed.help != "" {
		return parsed.help.Print(stdout)
	}
	if parsed.request.Operation == "" || parsed.request.Operation == "enter" {
		if terminalFile(stdin) == nil || terminalFile(stdout) == nil {
			io.WriteString(stderr, "skid browser and enter require stdin and stdout ttys; use skid list\nuse skid --help for commands and examples\n")
			return 2
		}
	}
	if parsed.stdin {
		text, err := io.ReadAll(io.LimitReader(stdin, api.MaximumTerminalTextBytes+1))
		if err != nil {
			return render(parsed, fleetclient.Failed("input_unavailable", "not_sent"), stdout, stderr)
		}
		if len(text) > api.MaximumTerminalTextBytes {
			return render(parsed, fleetclient.Failed("input_limit", "not_sent"), stdout, stderr)
		}
		parsed.request.Text = string(text)
		if !api.ValidTerminalText(parsed.request.Text) {
			return render(parsed, fleetclient.Failed("invalid_input", "not_sent"), stdout, stderr)
		}
	}
	stopStatus := func() {}
	if op := parsed.request.Operation; (op == "list" || op == "info") && !parsed.json {
		stopStatus = waitStatus(stdout, stderr, "waiting for session data...")
	}
	report := func(result fleetclient.Result) int {
		stopStatus()
		return render(parsed, result, stdout, stderr)
	}
	config, client, err := openFleet(parsed.config)
	if err != nil {
		return report(fleetclient.Failed("configuration_invalid", "not_sent"))
	}
	if parsed.request.Operation == "" {
		return launchBrowser(ctx, config, stdin.(*os.File), stdout.(*os.File), stderr)
	}
	parsed.machines = client.Machines()
	if parsed.request.Operation == "enter" {
		ref, failure := client.ResolveTerminal(ctx, parsed.request)
		if failure != nil {
			return report(fleetclient.Result{Error: failure})
		}
		inventory := client.InventoryMachine(ctx, ref.Machine)
		if !inventory.OK {
			return report(inventory)
		}
		for _, row := range inventory.Value.(fleetclient.Peer).Sessions {
			if row.Ref.Reference == ref && row.Agent != nil && row.Agent.Interface == api.InterfaceManaged {
				if err := sessionui.RunManaged(ctx, client, ref, row, stdin.(*os.File), stdout.(*os.File)); err != nil {
					fmt.Fprintln(stderr, err)
					return 1
				}
				return 0
			}
		}
		io.WriteString(stderr, "ctrl-] then d detaches; navigation and terminal size are shared\n")
		result := terminalclient.Run(ctx, client, ref, stdin.(*os.File), stdout.(*os.File))
		if result.NotificationErr != nil {
			fmt.Fprintln(stderr, "notifications unavailable")
		}
		if err := errors.Join(result.Err, result.RestoreErr); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	if parsed.delegate {
		ref, err := delegateParent(ctx, client.Self())
		if err != nil {
			return report(fleetclient.Failed("ParentUnavailable", "not_sent"))
		}
		parsed.request.Parent = &ref
	}
	if parsed.request.Operation == "close" && !parsed.json {
		input, output := terminalFile(stdin), terminalFile(stdout)
		if input != nil && output != nil {
			return interactiveClose(ctx, client, parsed, input, output, stderr)
		}
	}
	preparePeer(ctx, &parsed.request, client.Self())
	return report(client.Execute(ctx, parsed.request))
}

func render(command command, result fleetclient.Result, stdout, stderr io.Writer) int {
	operation := command.request.Operation
	if operation == "read" && result.OK && !command.json {
		value := result.Value.(api.ReadResult)
		fmt.Fprintf(stderr, "target: %s; source: %s; scope: %s; truncated: %t\n", targetText(command.request, command.machines), value.Source, value.Scope, value.Truncated)
		if _, err := io.WriteString(stdout, value.Text); err != nil {
			return 1
		}
		return 0
	}
	encoded, err := result.Encode(operation)
	if err != nil {
		dispatch := "not_sent"
		switch operation {
		case "send", "text", "keys", "stop", "close", "shell", "group":
			dispatch = "unknown"
		}
		result = fleetclient.Failed("output_limit", dispatch)
		encoded, err = result.Encode(operation)
	}
	if command.json {
		if err != nil {
			return 1
		}
		if _, err := stdout.Write(encoded); err != nil {
			return 1
		}
		return result.ExitCode(operation)
	}
	if !result.OK {
		reportFailure(stderr, *result.Error, command.request, command.machines)
		return 1
	}
	var human bytes.Buffer
	output := stdout
	stdout = &human
	switch operation {
	case "list":
		list := result.Value.(fleetclient.Inventory)
		table := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(table, "machine\tsession\tterminal\tprovider/profile\tstate\tgroup\tdirectory")
		rows := make(map[group.Label][]fleetclient.Row)
		for _, peer := range list.Peers {
			for _, session := range peer.Sessions {
				rows[session.Group] = append(rows[session.Group], peer.Row(session))
			}
			if !peer.OK {
				fmt.Fprintf(table, "%s\t\t\t\tunavailable: %s\t\t\n", peer.Label, peer.Error.Code)
			} else if len(peer.Sessions) == 0 {
				fmt.Fprintf(table, "%s\tno matching sessions\t\t\t\t\t\n", peer.Label)
			}
		}
		for _, label := range slices.SortedFunc(maps.Keys(rows), group.Compare) {
			for _, entry := range rows[label] {
				row := entry.Session
				current := entry.Current()
				machine, provider := entry.Label, "terminal"
				if current.Kind == "remoteUnknown" {
					provider = "remote context unknown"
				} else {
					if current.Kind == "remote" {
						machine += " → " + current.Label
					}
					if current.Agent != nil {
						provider = current.Agent.Provider
						if current.Agent.Profile != "" {
							provider += "/" + current.Agent.Profile
						} else {
							provider += "/profile unknown"
						}
					}
				}
				// The cli keeps no notification store, so no row is ready.
				fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", machine, row.Name, row.TerminalHandle, provider, fleetview.ProjectStatus(row, true, false).State, fleetview.GroupHeading(label), current.CWD)
			}
		}
		if list.Partial {
			fmt.Fprintln(table, "partial inventory; unavailable hosts are listed above")
		} else if len(list.Peers) == 0 {
			fmt.Fprintln(table, "no machines in this view")
		}
		table.Flush()
		for _, peer := range list.Peers {
			if text, _ := fleetview.RecoveryNotice(peer); text != "" {
				fmt.Fprintln(stdout, text)
			}
		}
	case "start":
		value := result.Value.(fleetclient.StartResult)
		if value.Handle != "" {
			fmt.Fprintf(stdout, "target: %s on %s\n", value.Handle, value.Label)
		} else {
			fmt.Fprintln(stdout, "machine: "+value.Label)
		}
		if value.Terminal != nil {
			fmt.Fprintln(stdout, "session: "+value.Terminal.Session.Name)
		}
		if value.ReplyAddressIncluded != nil {
			fmt.Fprintf(stdout, "reply address included: %t\n", *value.ReplyAddressIncluded)
		}
		fmt.Fprintf(stdout, "creation: %s\nprompt: %s", value.Creation, value.Prompt)
		if value.Prompt == "written" {
			fmt.Fprint(stdout, "; provider acceptance unconfirmed")
		}
		fmt.Fprintln(stdout)
		if value.Handle != "" {
			fmt.Fprintf(stdout, "enter with: skid enter %s --machine %s\n", value.Handle, machineArgument(value.Label))
		}
		if failure := value.Failure; failure != nil {
			fmt.Fprintf(stderr, "start: %s (%s)\n", failure.Code, failure.Dispatch)
			switch failure.Code {
			case "readiness_timeout":
				fmt.Fprintln(stderr, "initial input readiness was not observed within the remaining launch budget")
			case "TerminalInputBlocked":
				fmt.Fprintln(stderr, fleetview.ErrorMessage(*failure, command.request))
			default:
				if message := fleetview.NamingErrorMessage(*failure); value.Creation == "not_sent" && message != "" {
					fmt.Fprintln(stderr, message)
				}
			}
		}
		if value.AdmissionFailure != nil {
			fmt.Fprintf(stderr, "parent registration: %s (%s)\n", value.AdmissionFailure.Code, value.AdmissionFailure.Dispatch)
		}
		if value.Failure != nil || value.AdmissionFailure != nil || value.Prompt == "unknown" {
			if value.Handle != "" {
				fmt.Fprintf(stderr, "inspect with: skid info %s --machine %s\n", value.Handle, machineArgument(value.Label))
			} else if value.Creation == "unknown" {
				fmt.Fprintf(stderr, "inspect with: skid list --machine %s; never relaunch uncertain creation\n", machineArgument(value.Label))
			}
		}
		if value.Prompt == "unknown" {
			fmt.Fprintln(stderr, "never replay the uncertain prompt")
		}
	case "info", "shell":
		value := result.Value.(fleetclient.ObservedSession)
		fmt.Fprintf(stdout, "target: %s on %s\n", value.Session.TerminalHandle, value.Label)
		if operation != "info" {
			fmt.Fprintf(stdout, "created %s\nenter with: skid enter %s --machine %s\n", value.Session.Name, value.Session.TerminalHandle, machineArgument(value.Label))
		} else {
			row := value.Session
			current := row.Execution
			fmt.Fprintf(stdout, "session: %s\ngroup: %s\n", row.Name, fleetview.GroupHeading(row.Group))
			if row.ParentUnresolved {
				fmt.Fprintln(stdout, "parent: unresolved")
			}
			if current.Kind == "remote" {
				fmt.Fprintf(stdout, "running on: %s\n", current.Label)
			}
			if current.Kind == "remoteUnknown" {
				fmt.Fprintln(stdout, "remote context unknown")
			} else {
				cwd := current.CWD
				if cwd == "" {
					cwd = "directory unavailable"
				}
				fmt.Fprintf(stdout, "directory: %s\n", cwd)
				if current.Agent == nil {
					fmt.Fprintln(stdout, "agent: not detected")
				} else {
					profile := current.Agent.Profile
					if profile == "" {
						profile = "profile unknown"
					}
					fmt.Fprintf(stdout, "provider: %s\nprofile: %s\n", current.Agent.Provider, profile)
				}
			}
			// info resolves a complete inventory, so its status is fresh; the cli
			// keeps no notification store, so it is never ready.
			view := fleetview.ProjectStatus(row, true, false)
			fmt.Fprintln(stdout, "state: "+view.State)
			if value.Diagnostics == nil {
				fmt.Fprintln(stdout, "status reason: "+view.Reason)
			}
			if row.LaunchProfile != "" {
				fmt.Fprintf(stdout, "started with: %s\n", row.LaunchProfile)
			}
			fmt.Fprintf(stdout, "observed: %s\n", value.ObservedAt)
			if diagnostics := value.Diagnostics; diagnostics != nil {
				status, rules := row.TerminalStatus, "none"
				if len(diagnostics.Rules) > 0 {
					rules = strings.Join(diagnostics.Rules, ", ")
				}
				fmt.Fprintf(stdout, "status evidence\n  activity: %s\n  interaction: %s\n  notice: %s\n  reason: %s\n  rules: %s\n", status.Activity, status.Interaction, status.Notice, view.Reason, rules)
			}
		}
	case "close":
		value := result.Value.(fleetclient.CloseReport)
		if len(value.Proposed) != 0 {
			writeClosePreview(stdout, value.Proposed, value.TerminalOnly)
		}
		for _, target := range value.Targets {
			fmt.Fprintf(stdout, "%s on %s: terminal %s", displaytext.SingleLine(target.Name), displaytext.SingleLine(target.Label), target.Terminal)
			if !value.TerminalOnly {
				fmt.Fprint(stdout, ", interruption "+target.Interrupt)
			}
			fmt.Fprintln(stdout)
		}
		if value.Failure != nil {
			reportFailure(stderr, *value.Failure, command.request, command.machines)
		}
		if value.CleanupFailure != nil {
			fmt.Fprintf(stderr, "former parent registration could not be cleared (%s)\n", value.CleanupFailure.Code)
		}
		for _, fence := range value.FenceFailures {
			fmt.Fprintf(stderr, "%s on %s: could not confirm close fence release (%s)\n",
				displaytext.SingleLine(fence.Name), displaytext.SingleLine(fence.Label), fence.Failure.Code)
		}
	case "group":
		fmt.Fprintln(stdout, "target: "+targetText(command.request, command.machines))
		text := "group assigned\n"
		if command.request.Group.IsUnassigned() {
			text = "group cleared\n"
		}
		io.WriteString(stdout, text)
	case "wait":
		value := result.Value.(fleetclient.WaitResult)
		request := fleetclient.Request{Ref: value.Target.Reference}
		fmt.Fprintf(stdout, "target: %s\nwait: %s", targetText(request, command.machines), value.Outcome)
		switch value.Outcome {
		case "matched":
			fmt.Fprintf(stdout, "; observed %s (inferred); task completion unconfirmed.\n", command.request.State)
		case "timeout":
			fmt.Fprintln(stdout, "; observation ended; no stop was sent.")
		case "target_changed":
			fmt.Fprintln(stdout, "; target changed; observation ended.")
		default:
			fmt.Fprintln(stdout)
		}
		if status := value.TerminalStatus; status != nil {
			fmt.Fprintf(stdout, "activity: %s; interaction: %s; notice: %s; source: %s\n", status.Activity, status.Interaction, status.Notice, status.Source)
		}
	case "send", "reply":
		if operation == "send" {
			fmt.Fprintln(stdout, "target: "+targetText(command.request, command.machines))
		}
		value := result.Value.(api.WriteResult)
		if value.ReplyAddressIncluded != nil {
			fmt.Fprintf(stdout, "reply address included: %t\n", *value.ReplyAddressIncluded)
		}
		fmt.Fprintf(stdout, "terminal input: %s; provider acceptance unconfirmed.\n", value.Outcome)
		if value.Outcome == "unknown" {
			fmt.Fprintln(stderr, "inspect the terminal before further input; never replay an uncertain write")
		}
	default:
		value := result.Value.(api.WriteResult)
		fmt.Fprintln(stdout, "target: "+targetText(command.request, command.machines))
		fmt.Fprintf(stdout, "%s %s: %s; %s\n", value.Method, operation, value.Outcome, fleetview.WriteText(operation, value))
	}

	if _, err := output.Write(human.Bytes()); err != nil {
		return 1
	}
	return result.ExitCode(operation)
}

func targetText(request fleetclient.Request, machines []fleetclient.Machine) string {
	handle, label := request.Handle, request.Machine
	if !request.Ref.IsZero() {
		handle, label = request.Ref.Handle(), ""
		for _, machine := range machines {
			if machine.Handle == request.Ref.Machine {
				label = machine.Label
				break
			}
		}
	}
	for _, machine := range machines {
		if strings.EqualFold(machine.Label, label) {
			label = machine.Label
			break
		}
	}
	if label != "" {
		if handle == "" {
			return "on " + label
		}
		return handle + " on " + label
	}
	return handle
}

func machineArgument(label string) string {
	return "'" + strings.ReplaceAll(label, "'", "'\\''") + "'"
}

func reportFailure(writer io.Writer, failure fleetclient.Failure, request fleetclient.Request, machines []fleetclient.Machine) {
	if !failure.Target.IsZero() {
		request.Ref, request.Handle, request.Machine = failure.Target.Reference, "", ""
	}
	target := strings.TrimSpace(request.Operation + " " + targetText(request, machines))
	fmt.Fprintf(writer, "%s: %s (%s)\n", target, failure.Code, failure.Dispatch)
	message := fleetview.ErrorMessage(failure, request)
	if message != failure.Code+" ("+failure.Dispatch+")" {
		fmt.Fprintln(writer, message)
	}
	switch failure.Code {
	case "handle_ambiguous":
		fmt.Fprintln(writer, "use --machine HOST to choose the host")
	case "inventory_incomplete":
		fmt.Fprintln(writer, "a peer is unavailable; use --machine HOST to limit discovery")
	case "configuration_invalid":
		fmt.Fprintln(writer, "run skid install; use --config PATH only to select another private state directory")
	}
	if failure.Dispatch == "unknown" {
		fmt.Fprintln(writer, "inspect before any further write; never replay an uncertain write")
	}
}
