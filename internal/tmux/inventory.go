package tmux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

type InventoryCapture struct {
	Server ServerIdentity // the server that produced Rows (B == E); zero when none runs
	Rows   []InventoryRow
}
type InventoryRow struct {
	ID, Name, PaneID         string
	PanePID, AttachedClients int
	Title, CWD, Command      string
	SinglePane, RawAnchor    bool
	// Format holds the raw #{@skid_…} values as tmux format lookup, and so every
	// guard, sees them; it is the sample and is never projected. LocalSession
	// holds the session-local values admitted as [A-Za-z0-9_.-]+ tokens, else "".
	Format, LocalSession SessionMetadata
}
type SessionMetadata struct{ Character, AutoName, Group, Profile, Objective, Family string }

var metadataOptions = [...]string{"@skid_character", AutoNameOption, GroupOption, "@skid_profile", "@skid_objective_b64", FamilyOption}

const FamilyOption = "@skid_family_b64"

// Keep field order in sync with parseRow.
var rowFormat = "S" + inventoryFields("session_id", "session_name", "pane_id", "pane_pid", "session_attached", "pane_title", "pane_current_path", "pane_current_command") +
	inventoryFields(metadataOptions[:]...) + inventoryFields("session_windows", "window_panes") +
	"#{m:* terminal-own *,#{pane_start_command}}|"

// PaneProcess is a session's link to a live pane. Linked windows may yield
// multiple rows for one pane. This observation also covers inactive windows.
type PaneProcess struct {
	Generation             string // verified raw owner; empty on an ordinary outer pane
	WindowID               string
	WindowIndex, PaneIndex int
	SessionID              string
	PaneID                 string
	PID                    int
	CWD, Title             string
}

// A running app can redraw its OSC title without changing process custody.
func (p PaneProcess) SamePlacement(other PaneProcess) bool {
	p.Title, other.Title = "", ""
	return p == other
}

type AgentStartPane struct {
	PaneID, Release string
}

// AgentStartPanes identifies a nonempty agent command in the original pane argv,
// even while the login shell is still starting. Only the pane id and installed
// release name leave tmux. Ordinary terminal-exec panes have an empty argument.
func (client Client) AgentStartPanes(ctx context.Context, expected ServerIdentity) ([]AgentStartPane, error) {
	const arguments = `/skidbladnir[^ ]* terminal-exec [A-Za-z0-9_-]+ [A-Za-z0-9_-]+ [A-Za-z0-9_-]+$`
	const release = `/releases/(v[0-9.]+-[0-9a-f]+)` + arguments
	const source = `#{?#{m/r:` + release + `,#{pane_start_command}},#{s|.*` + release + `|\1|:pane_start_command},#{?#{m/r:/current` + arguments + `,#{pane_start_command}},current,}}`
	const format = `#{pane_id}|` + source
	list := commandText("list-panes", "-a", "-f", `#{m/r:`+arguments+`,#{pane_start_command}}`, "-F", format)
	server, text, err := client.batch(ctx, commandText("if-shell", "-F", "#{server_sessions}", list, ""))
	if err != nil {
		return nil, err
	}
	if server != expected {
		return nil, WorkspaceSourceChanged
	}
	var panes []AgentStartPane
	for _, line := range strings.Fields(string(text)) {
		pane, name, ok := strings.Cut(line, "|")
		if !ok || !ValidID(pane, '%') {
			return nil, WorkspaceProtocolInvalid
		}
		panes = append(panes, AgentStartPane{pane, name})
	}
	return panes, nil
}

// AutomaticWindowNames marks labels tmux recomputes as the foreground
// changes. A restart may expect that single change when a worker stops.
func (client Client) AutomaticWindowNames(ctx context.Context, expected ServerIdentity) (map[string]bool, error) {
	list := commandText("list-windows", "-a", "-F", "#{window_id}|#{automatic-rename}")
	server, transcript, err := client.batch(ctx, commandText("if-shell", "-F", "#{server_sessions}", list, ""))
	if err != nil {
		return nil, err
	}
	if server != expected {
		return nil, WorkspaceSourceChanged
	}
	names := map[string]bool{}
	for line := range strings.SplitSeq(string(transcript), "\n") {
		if line == "" {
			continue
		}
		id, automatic, ok := strings.Cut(line, "|")
		if !ok || !ValidID(id, '@') {
			return nil, WorkspaceProtocolInvalid
		}
		switch automatic {
		case "0", "off":
			names[id] = false
		case "1", "on":
			names[id] = true
		default:
			return nil, WorkspaceProtocolInvalid
		}
	}
	return names, nil
}

func (client Client) ReadPaneProcesses(ctx context.Context, expected ServerIdentity) ([]PaneProcess, error) {
	panes, _, err := client.readOuterPaneProcesses(ctx, expected, "", "")
	if err != nil || len(panes) == 0 {
		return panes, err
	}
	anchors, err := client.readRawAnchors(ctx, "")
	if err != nil {
		return nil, err
	}
	for i, pane := range panes {
		if owner, ok := anchors[pane.PID]; ok && owner.PaneID == pane.PaneID {
			panes[i].PID, panes[i].CWD, panes[i].Generation = owner.ShellPID, owner.CWD, owner.Generation
			panes[i].Title = owner.Title
			if owner.Title == pane.Title {
				panes[i].Title = "" // both panes start with the host name
			}
		}
	}
	return panes, nil
}

// The outer pane PID is the anchor itself. Keep it until ownership has been
// joined; controls and checkout-holder inspection need the shell behind it.
func (client Client) readOuterPaneProcesses(ctx context.Context, expected ServerIdentity, session, pane string) ([]PaneProcess, map[string]int, error) {
	args := []string{"-a"}
	if session != "" {
		args = []string{"-s", "-t", session, "-f", "#{==:#{pane_id}," + formatLiteral(pane) + "}"}
	}
	args = append(args, "-F", inventoryFields("session_id", "pane_id", "pane_pid", "pane_current_path", "window_id", "window_index", "pane_index", "session_attached", "pane_title"))
	list := commandText("list-panes", args...)
	server, transcript, err := client.batch(ctx, commandText("if-shell", "-F", "#{server_sessions}", list, ""))
	if err != nil {
		return nil, nil, err
	}
	if server != expected {
		return nil, nil, WorkspaceSourceChanged
	}
	var panes []PaneProcess
	attached := map[string]int{}
	for len(transcript) != 0 {
		fields, rest, err := parseInventoryFields(transcript, 9, "pane_process")
		if err != nil {
			return nil, nil, err
		}
		if !ValidID(fields[0], '$') || !ValidID(fields[1], '%') {
			return nil, nil, WorkspaceProtocolInvalid
		}
		pid, err := strconv.Atoi(fields[2])
		if err != nil || pid < 0 {
			return nil, nil, WorkspaceProtocolInvalid
		}
		windowIndex, windowErr := strconv.Atoi(fields[5])
		paneIndex, paneErr := strconv.Atoi(fields[6])
		count, countErr := strconv.Atoi(fields[7])
		if countErr != nil || count < 0 || !ValidID(fields[4], '@') || windowErr != nil || paneErr != nil || windowIndex < 0 || paneIndex < 0 {
			return nil, nil, WorkspaceProtocolInvalid
		}
		attached[fields[0]] = count
		panes = append(panes, PaneProcess{SessionID: fields[0], PaneID: fields[1], PID: pid, CWD: fields[3], Title: fields[8], WindowID: fields[4], WindowIndex: windowIndex, PaneIndex: paneIndex})
		transcript = rest
	}
	return panes, attached, nil
}

// ReadCurrentInventory reads every session of whichever server runs, in one
// client (two when an inherited @skid_ definition exists). Server is that
// server, zero with no rows when none runs. Errors: WorkspaceSourceChanged (E,
// or the fallback client's B/E, differs from B; or the read failed while a
// nonzero admitted lifetime no longer runs), WorkspaceProtocolInvalid,
// WorkspaceLimit, ctx and child errors.
func (client Client) ReadCurrentInventory(ctx context.Context, admitted ServerIdentity) (_ InventoryCapture, err error) {
	defer func() {
		if err != nil && admitted != (ServerIdentity{}) {
			err = client.lost(ctx, admitted, err)
		}
	}()
	inherited := inheritedScript()
	server, transcript, err := client.batch(ctx, inherited+" ; "+commandText("if-shell", "-F", "#{server_sessions}", commandText("list-sessions", "-F", rowFormat), "")+" ; "+inherited)
	if err != nil || server == (ServerIdentity{}) {
		return InventoryCapture{Server: server}, err
	}
	var rows []InventoryRow
	seen := make(map[string]bool)
	shadowed := false
	for len(transcript) > 0 {
		// show-options prints the option name first, and a row starts with S.
		if transcript[0] == '@' {
			_, rest, found := bytes.Cut(transcript, []byte{'\n'})
			if !found {
				return InventoryCapture{}, &ProtocolError{Record: "session_metadata", Reason: "framing"}
			}
			shadowed = true
			transcript = rest
			continue
		}
		row, rest, err := parseRow(transcript)
		if err != nil {
			return InventoryCapture{}, err
		}
		if seen[row.ID] {
			return InventoryCapture{}, &ProtocolError{Record: "inventory_row", Field: 1, Reason: "duplicate"}
		}
		seen[row.ID] = true
		transcript = rest
		row.LocalSession = SessionMetadata{Character: token(row.Format.Character), AutoName: token(row.Format.AutoName), Group: token(row.Format.Group), Profile: token(row.Format.Profile), Objective: token(row.Format.Objective), Family: row.Format.Family}
		rows = append(rows, row)
	}
	if !shadowed || len(rows) == 0 {
		return InventoryCapture{Server: server, Rows: rows}, nil
	}
	// An inherited definition makes format values unattributable, so the local
	// options are read exactly, replacing the format-derived LocalSession.
	scripts := make([]string, len(rows))
	for index, row := range rows {
		scripts[index] = sessionScript(row.ID, "")
	}
	fallback, transcript, err := client.batch(ctx, strings.Join(scripts, " ; "))
	if err != nil {
		return InventoryCapture{}, err
	}
	if fallback != server {
		return InventoryCapture{}, WorkspaceSourceChanged
	}
	kept := rows[:0]
	for _, row := range rows {
		metadata, found, rest, err := parseMetadata(transcript, row.ID)
		if err != nil {
			return InventoryCapture{}, err
		}
		transcript = rest
		if !found {
			continue // proven gone on the same server between the two clients
		}
		row.LocalSession = metadata
		kept = append(kept, row)
	}
	if len(transcript) != 0 {
		return InventoryCapture{}, &ProtocolError{Record: "session_metadata", Reason: "unexpected_marker"}
	}
	return InventoryCapture{Server: server, Rows: kept}, nil
}

// ReadInventory is ReadCurrentInventory pinned to the admitted server
// expected: any other server, or none, is WorkspaceSourceChanged.
func (client Client) ReadInventory(ctx context.Context, expected ServerIdentity) (InventoryCapture, error) {
	capture, err := client.ReadCurrentInventory(ctx, expected)
	if err != nil {
		return InventoryCapture{}, err
	}
	if capture.Server != expected {
		return InventoryCapture{}, WorkspaceSourceChanged
	}
	return capture, nil
}

// ReadSession reads session id's row and its exact local options in one client.
// The bracket names the server that produced the row or proved it absent.
// A zero server means the client found no server. A failed read proves neither.
func (client Client) ReadSession(ctx context.Context, id string) (InventoryCapture, error) {
	return client.readSessionTarget(ctx, id, id)
}

// ReadSessionPane reads the exact pane with its containing session metadata,
// without selecting it or changing the user's active window.
func (client Client) ReadSessionPane(ctx context.Context, d RecoveryDestination) (InventoryCapture, error) {
	if !d.Valid() {
		return InventoryCapture{}, WorkspaceProtocolInvalid
	}
	return client.readSessionTarget(ctx, d.Session, d.target())
}

func (client Client) readSessionTarget(ctx context.Context, id, target string) (InventoryCapture, error) {
	server, transcript, err := client.batch(ctx, sessionScript(id, commandText("display-message", "-p", "-t", target, rowFormat)))
	if err != nil {
		return InventoryCapture{}, err
	}
	if server == (ServerIdentity{}) || string(transcript) == "D"+id+"\n" {
		return InventoryCapture{Server: server}, nil
	}
	row, rest, err := parseRow(transcript)
	if err != nil {
		return InventoryCapture{}, err
	}
	metadata, found, rest, err := parseMetadata(rest, id)
	if err != nil {
		return InventoryCapture{}, err
	}
	if !found {
		return InventoryCapture{}, &ProtocolError{Record: "session_metadata", Reason: "inconsistent"}
	}
	if len(rest) != 0 {
		return InventoryCapture{}, &ProtocolError{Record: "session_metadata", Reason: "unexpected_marker"}
	}
	if row.ID != id {
		return InventoryCapture{}, &ProtocolError{Record: "inventory_row", Field: 1, Reason: "inconsistent"}
	}
	row.LocalSession = metadata
	return InventoryCapture{Server: server, Rows: []InventoryRow{row}}, nil
}

// PaneExists observes a globally unique pane ID on the expected server. A
// linked pane can leave a session and return, so session-scoped absence alone
// cannot establish pane exit.
func (client Client) PaneExists(ctx context.Context, expected ServerIdentity, pane string) (bool, error) {
	if !ValidID(pane, '%') {
		return false, ErrTargetChanged
	}
	script := commandText("if-shell", "-F", "-t", pane,
		"#{==:#{pane_id},"+formatLiteral(pane)+"}",
		commandText("display-message", "-p", "-l", "P"+pane),
		commandText("display-message", "-p", "-l", "D"+pane))
	server, transcript, err := client.batch(ctx, script)
	if err != nil {
		return false, err
	}
	if server != expected {
		return false, WorkspaceSourceChanged
	}
	if string(transcript) == "D"+pane+"\n" {
		return false, nil
	}
	if string(transcript) != "P"+pane+"\n" {
		return false, WorkspaceProtocolInvalid
	}
	return true, nil
}

func parseRow(input []byte) (InventoryRow, []byte, error) {
	if len(input) == 0 || input[0] != 'S' {
		return InventoryRow{}, nil, &ProtocolError{Record: "inventory_row", Reason: "unexpected_marker"}
	}
	fields, rest, err := parseInventoryFields(input[1:], 17, "inventory_row")
	if err != nil {
		return InventoryRow{}, nil, err
	}
	pid, pidErr := strconv.Atoi(fields[3])
	attached, attachedErr := strconv.Atoi(fields[4])
	invalidField := 0
	switch {
	case !ValidID(fields[0], '$'):
		invalidField = 1
	case fields[1] == "":
		invalidField = 2
	case !ValidID(fields[2], '%'):
		invalidField = 3
	case pidErr != nil || pid < 0:
		invalidField = 4
	case attachedErr != nil || attached < 0:
		invalidField = 5

	}
	if invalidField != 0 {
		return InventoryRow{}, nil, &ProtocolError{Record: "inventory_row", Field: invalidField, Reason: "invalid_value"}
	}
	return InventoryRow{
		ID: fields[0], Name: fields[1], PaneID: fields[2], PanePID: pid, AttachedClients: attached,
		Title: fields[5], CWD: fields[6], Command: fields[7], SinglePane: fields[14] == "1" && fields[15] == "1",
		RawAnchor: fields[16] == "1",
		Format:    SessionMetadata{Character: fields[8], AutoName: fields[9], Group: fields[10], Profile: fields[11], Objective: fields[12], Family: fields[13]},
	}, rest, nil
}

func token(value string) string {
	if tmuxCommandTokenPattern.MatchString(value) {
		return value
	}
	return ""
}

// sessionScript prints rowCommand's output, then M<id>, the local metadata and
// N, or D<id> when the session is absent.
func sessionScript(id, rowCommand string) string {
	branch := commandText("display-message", "-p", "-l", "M"+id)
	if rowCommand != "" {
		branch = rowCommand + " ; " + branch
	}
	for _, option := range metadataOptions {
		branch += " ; " + commandText("show-options", "-q", "-t", id, option)
	}
	branch += " ; " + commandText("display-message", "-p", "-l", "N")
	return commandText("if-shell", "-F", "-t", id, sessionIDCondition(id), branch, commandText("display-message", "-p", "-l", "D"+id))
}

// parseMetadata reads one sessionScript record. show-options without -A owns
// local metadata; its escaped output stays on one line, and only canonical
// tokens are admitted.
func parseMetadata(input []byte, id string) (SessionMetadata, bool, []byte, error) {
	line, input, found := bytes.Cut(input, []byte{'\n'})
	if !found {
		return SessionMetadata{}, false, nil, &ProtocolError{Record: "session_metadata", Reason: "framing"}
	}
	if string(line) == "D"+id {
		return SessionMetadata{}, false, input, nil
	}
	if string(line) != "M"+id {
		return SessionMetadata{}, false, nil, &ProtocolError{Record: "session_metadata", Reason: "unexpected_marker"}
	}
	options := make(map[string]string)
	for {
		line, input, found = bytes.Cut(input, []byte{'\n'})
		if !found {
			return SessionMetadata{}, false, nil, &ProtocolError{Record: "session_metadata", Reason: "framing"}
		}
		if string(line) == "N" {
			break
		}
		option, value, separated := strings.Cut(string(line), " ")
		field := slices.Index(metadataOptions[:], option) + 1
		if !separated {
			return SessionMetadata{}, false, nil, &ProtocolError{Record: "session_metadata", Field: field, Reason: "framing"}
		}
		if field == 0 {
			return SessionMetadata{}, false, nil, &ProtocolError{Record: "session_metadata", Reason: "invalid_value"}
		}
		if _, duplicate := options[option]; duplicate {
			return SessionMetadata{}, false, nil, &ProtocolError{Record: "session_metadata", Field: field, Reason: "duplicate"}
		}
		if option == FamilyOption {
			// show-options quotes an explicitly stored empty option as two
			// single quotes. Format lookup and an absent option both yield "".
			if value == "''" {
				value = ""
			}
			options[option] = value
		} else {
			options[option] = token(value)
		}
	}
	return SessionMetadata{Character: options["@skid_character"], AutoName: options[AutoNameOption], Group: options[GroupOption], Profile: options["@skid_profile"], Objective: options["@skid_objective_b64"], Family: options[FamilyOption]}, true, input, nil
}

// inheritedScript prints a line for every @skid_ definition that format lookup
// finds before or instead of a session-local value. Format lookup checks
// server, then pane, window and global-window, then session and global-session
// options, so -s and -g -w shadow a session value and -g fills its absence.
func inheritedScript() string {
	commands := make([]string, 0, 3*len(metadataOptions))
	for _, option := range metadataOptions {
		commands = append(commands, commandText("show-options", "-q", "-s", option), commandText("show-options", "-q", "-g", option), commandText("show-options", "-q", "-g", "-w", option))
	}
	return strings.Join(commands, " ; ")
}

// batchOutput keeps the first 8 MiB a batch writes and records overflow.
type batchOutput struct {
	bytes    []byte
	overflow bool
}

func (output *batchOutput) Write(value []byte) (int, error) {
	count := len(value)
	if count > maximumWorkspaceBytes-len(output.bytes) {
		output.overflow = true
		value = value[:maximumWorkspaceBytes-len(output.bytes)]
	}
	output.bytes = append(output.bytes, value...)
	return count, nil
}

// batch runs body in one client between B and E records of the server's
// identity, and returns B and the bytes between. A client talks to one server
// process for its whole life, so B == E proves the body ran on that server and
// no lifetime guard wraps it. No server returns a zero identity.
func (client Client) batch(ctx context.Context, body string) (ServerIdentity, []byte, error) {
	if err := ctx.Err(); err != nil {
		return ServerIdentity{}, nil, err
	}
	identity := inventoryFields(ServerEpochOption, "pid", "start_time")
	if body != "" {
		body += " ; "
	}
	script := commandText("display-message", "-p", "B"+identity) + " ; " + body + commandText("display-message", "-p", "E"+identity) + "\n"
	output := batchOutput{}
	var stderr bytes.Buffer
	command := client.commandWithStderr(ctx, nil, &stderr, "source-file", "-")
	command.Stdin = strings.NewReader(script)
	command.Stdout = &output
	err := command.Run()
	if output.overflow {
		return ServerIdentity{}, nil, errors.Join(WorkspaceLimit, err, ctx.Err())
	}
	if err != nil {
		if missingServer(err, stderr.String()) {
			return ServerIdentity{}, nil, nil
		}
		return ServerIdentity{}, nil, fmt.Errorf("run tmux batch: %w", err)
	}
	server, rest, err := parseIdentityRecord(output.bytes, 'B')
	if err != nil {
		return ServerIdentity{}, nil, err
	}
	// Identity records contain only canonical single-line tokens. The final
	// record can be found from the end without splitting any builtin field.
	if len(rest) == 0 || rest[len(rest)-1] != '\n' {
		return ServerIdentity{}, nil, &ProtocolError{Record: "batch_end", Reason: "framing"}
	}
	endStart := bytes.LastIndexByte(rest[:len(rest)-1], '\n') + 1
	end, tail, err := parseIdentityRecord(rest[endStart:], 'E')
	if err != nil {
		return ServerIdentity{}, nil, err
	}
	if len(tail) != 0 {
		return ServerIdentity{}, nil, &ProtocolError{Record: "batch_end", Reason: "framing"}
	}
	if end != server {
		return ServerIdentity{}, nil, WorkspaceSourceChanged
	}
	return server, rest[:endStart], nil
}

func parseIdentityRecord(input []byte, kind byte) (ServerIdentity, []byte, error) {
	record := "batch_begin"
	if kind == 'E' {
		record = "batch_end"
	}
	if len(input) == 0 || input[0] != kind {
		return ServerIdentity{}, nil, &ProtocolError{Record: record, Reason: "unexpected_marker"}
	}
	fields, rest, err := parseInventoryFields(input[1:], 3, record)
	if err != nil {
		return ServerIdentity{}, nil, err
	}
	server, err := ParseServerIdentity(fields[0], fields[1], fields[2])
	if err != nil {
		return ServerIdentity{}, nil, &ProtocolError{Record: record, Reason: "invalid_value"}
	}
	return server, rest, nil
}

// lost adds source evidence to a failed read of the admitted server expected. A server may
// disappear after connecting: native shutdown can produce either a child error
// or a successful but unfinished transcript. Only a positive observation of
// loss establishes a source change; the provisional failure remains available.
func (client Client) lost(ctx context.Context, expected ServerIdentity, err error) error {
	if errors.Is(err, WorkspaceLimit) || errors.Is(err, WorkspaceSourceChanged) {
		return err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		if !errors.Is(err, ctxErr) {
			return errors.Join(ctxErr, err)
		}
		return err
	}
	observed, present, inspectErr := client.InspectServer(ctx)
	if inspectErr != nil {
		return errors.Join(ctx.Err(), err, inspectErr)
	}
	if !present || observed.Identity != expected {
		return errors.Join(WorkspaceSourceChanged, err)
	}
	return err
}

func inventoryFields(names ...string) string {
	var result strings.Builder
	for _, name := range names {
		switch name {
		case "pane_pid":
			result.WriteString("#{?pane_empty_serial,0,#{q:pane_pid}}|")
		case "pane_current_path":
			result.WriteString("#{?pane_empty_serial,#{q:pane_start_path},#{q:pane_current_path}}|")
		default:
			result.WriteString("#{q:" + name + "}|")
		}
	}
	return result.String()
}

// Decode quoted bytes before recognizing record boundaries. Newlines inside a
// field are data; only an unescaped pipe closes that field.
func parseInventoryFields(input []byte, count int, record string) ([]string, []byte, error) {
	fields := make([]string, 0, count)
	for range count {
		var field strings.Builder
		closed := false
		for len(input) > 0 {
			value := input[0]
			input = input[1:]
			if value == '\\' {
				if len(input) == 0 {
					return nil, nil, &ProtocolError{Record: record, Field: len(fields) + 1, Reason: "framing"}
				}
				field.WriteByte(input[0])
				input = input[1:]
				continue
			}
			if value == '|' {
				closed = true
				break
			}
			field.WriteByte(value)
		}
		if !closed {
			return nil, nil, &ProtocolError{Record: record, Field: len(fields) + 1, Reason: "framing"}
		}
		fields = append(fields, field.String())
	}
	if len(input) == 0 || input[0] != '\n' {
		return nil, nil, &ProtocolError{Record: record, Reason: "framing"}
	}
	return fields, input[1:], nil
}
