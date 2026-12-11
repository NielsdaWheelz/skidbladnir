package tmux

import (
	"bytes"
	"context"
	"fmt"
	"strings"
)

// CodexServers inspects both running servers without starting either of them.
func (client Client) CodexServers(ctx context.Context, requirePinned bool) ([2]string, error) {
	var reports [2]string
	for i, socket := range [...]Client{client, client.rawServer()} {
		report, err := socket.codexServer(ctx, requirePinned)
		if err != nil {
			return reports, err
		}
		reports[i] = report
	}
	return reports, nil
}

func (client Client) codexServer(ctx context.Context, requirePinned bool) (string, error) {
	socket := client.socketName
	if socket == "" {
		socket = "default"
	}
	// One connection addresses a single server lifetime. A missing field
	// differs from a supported pane that has yet to receive a report.
	var out, stderr bytes.Buffer
	cmd := client.commandWithStderr(ctx, &out, &stderr, "display-message", "-p",
		"#{"+ServerEpochOption+"}|#{pid}|#{start_time}|#{version}|#{pane_id}|#{pane_codex_status}",
		";", "list-panes", "-a", "-F", "#{pane_id}")
	if err := cmd.Run(); err != nil {
		if missingServer(err, stderr.String()) {
			return socket + ": server absent", nil
		}
		return "", fmt.Errorf("inspect codex status on %s: %w", socket, err)
	}
	header, rest, _ := strings.Cut(out.String(), "\n")
	fields := strings.Split(header, "|")
	if len(fields) != 6 || !tmuxCommandTokenPattern.MatchString(fields[3]) {
		return "", WorkspaceProtocolInvalid
	}
	server, err := ParseServerIdentity(fields[0], fields[1], fields[2])
	if err != nil {
		return "", err
	}
	panes := make(map[string]bool)
	for _, id := range strings.Fields(rest) {
		if !ValidID(id, '%') {
			return "", WorkspaceProtocolInvalid
		}
		panes[id] = true
	}
	result := fmt.Sprintf("%s: tmux %s (pid %s, start %s, epoch %s), %d panes", socket, fields[3], server.PID, server.StartTime, server.Epoch, len(panes))
	if requirePinned && fields[3] != PinnedVersion {
		return "", fmt.Errorf("%s: outgoing tmux still running", result)
	}
	if fields[4] == "" && len(panes) == 0 {
		return result + ": check codex status on the first pane", nil
	}
	if !panes[fields[4]] {
		return "", WorkspaceSourceChanged
	}
	status := ParseCodexPaneStatus(fields[3], fields[5])
	switch {
	case status.Diagnostic == invalidCodexReport:
		return "", fmt.Errorf("%s: %s", result, status.Diagnostic)
	case fields[5] == "":
		return result + ": " + status.Diagnostic + "; drain and retire the empty server in the tmux quiet window", nil
	default:
		return result + ": codex status field supported", nil
	}
}
