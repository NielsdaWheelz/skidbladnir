// Package listeners observes TCP listeners belonging to one admitted terminal shell.
package listeners

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

type socket struct {
	address  string
	port     int
	identity string
}

// The process table contains numeric relationships only. Inspect sockets only
// for descendants of the pinned shell; never list ports for the whole host.
func scan(ctx context.Context, root int, generation string) ([]api.TerminalListener, error) {
	before, err := process.Observe(process.PID(root))
	if err != nil {
		return nil, err
	}
	data, err := exec.CommandContext(ctx, "ps", "-A", "-o", "pid=,ppid=,pgid=").Output()
	if err != nil {
		return nil, err
	}
	children := map[int][]int{}
	groups := map[int]int{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			return nil, fmt.Errorf("incomplete process table")
		}
		pid, a := strconv.Atoi(fields[0])
		parent, b := strconv.Atoi(fields[1])
		group, c := strconv.Atoi(fields[2])
		if a != nil || b != nil || c != nil {
			return nil, fmt.Errorf("invalid process table")
		}
		children[parent] = append(children[parent], pid)
		groups[group]++
	}
	var rows []api.TerminalListener
	type node struct{ pid, parent int }
	queue := []node{{root, 0}}
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		current := queue[0]
		queue = queue[1:]
		info, err := process.Observe(process.PID(current.pid))
		if err != nil || current.parent != 0 && int(info.ParentPID) != current.parent {
			continue
		}
		for _, child := range children[current.pid] {
			queue = append(queue, node{child, current.pid})
		}
		// The shell itself is the terminal. It can never be a stop target.
		if current.pid == root {
			continue
		}
		sockets, socketErr := processSockets(current.pid)
		if len(sockets) == 0 {
			continue
		}
		after, err := process.Observe(info.PID)
		if err != nil || after != info {
			continue
		}
		for _, s := range sockets {
			ip := net.ParseIP(s.address)
			if ip == nil || !(ip.IsLoopback() || ip.IsUnspecified()) {
				continue
			}
			var refusal string
			switch {
			case socketErr != nil:
				refusal = "process has unverified sockets"
			case len(sockets) != 1:
				refusal = "process owns multiple listening sockets"
			case len(children[current.pid]) != 0:
				refusal = "process has child processes"
			case groups[int(info.ProcessGroup)] != 1:
				refusal = "shared process group"
			case info.SessionID == info.PID:
				refusal = "process owns a session"
			}
			key := fmt.Sprintf("%s\x00%d\x00%s\x00%d\x00%s\x00%s\x00%s\x00%d\x00%s", generation, root, before.StartIdentity, current.pid, info.StartIdentity, info.Executable, s.address, s.port, s.identity)
			rows = append(rows, api.TerminalListener{Port: s.port, PID: current.pid, Address: s.address, Command: info.ExecutableBase(), Identity: fmt.Sprintf("%x", sha256.Sum256([]byte(key))), Refusal: refusal})
		}
	}
	after, err := process.Observe(process.PID(root))
	if err != nil || after.PID != before.PID || after.StartIdentity != before.StartIdentity || after.Executable != before.Executable {
		return nil, fmt.Errorf("shell changed")
	}
	slices.SortFunc(rows, func(a, b api.TerminalListener) int {
		return cmp.Or(cmp.Compare(a.Port, b.Port), cmp.Compare(a.PID, b.PID), cmp.Compare(a.Address, b.Address))
	})
	return rows, nil
}

func Read(ctx context.Context, root int, generation string, selection string, current func() bool) api.TerminalListeners {
	rows, err := scan(ctx, root, generation)
	if err != nil || !current() {
		return api.TerminalListeners{Outcome: api.TerminalListenerRefused, Refusal: "shell or listener inventory unavailable"}
	}
	if selection == "" {
		return api.TerminalListeners{Outcome: api.TerminalListenersListed, Rows: rows}
	}
	const stale = "listener changed · refresh and select again"
	for _, row := range rows {
		if row.Identity != selection {
			continue
		}
		if row.Refusal != "" {
			return api.TerminalListeners{Outcome: api.TerminalListenerRefused, Refusal: row.Refusal}
		}
		// Hold a kernel process identity across the final scan. Signalling that
		// identity cannot dispatch to a replacement which acquired its PID.
		refusal := terminate(row.PID, func() bool {
			latest, err := scan(ctx, root, generation)
			return err == nil && slices.Contains(latest, row) && current() && ctx.Err() == nil
		})
		if refusal != "" {
			return api.TerminalListeners{Outcome: api.TerminalListenerRefused, Refusal: refusal}
		}
		return api.TerminalListeners{Outcome: api.TerminalStopRequested}
	}
	return api.TerminalListeners{Outcome: api.TerminalListenerRefused, Refusal: stale}
}
