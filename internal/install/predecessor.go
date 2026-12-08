package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

// A launch accepted into a tmux pane can still be in shell startup when the
// service exits. Inspect the original argv before trusting its foreground.
func checkPredecessorStarts(ctx context.Context, rows []sessions.RetirementEntry) error {
	client, err := terminalClient()
	if err != nil {
		return err
	}
	server, present, err := client.InspectServer(ctx)
	if err != nil || !present {
		return err
	}
	starts, err := client.AgentStartPanes(ctx, server.Identity)
	if err != nil {
		return err
	}
	for _, start := range starts {
		verified := false
		for _, row := range rows {
			if row.Native && !row.ForegroundUnknown && row.PaneID == start.PaneID && row.Server == server.Identity && row.NativeProcess.PID > 0 {
				live, err := process.Observe(row.NativeProcess.PID)
				verified = err == nil && live == row.NativeProcess
				break
			}
		}
		if !verified {
			return fmt.Errorf("settle the unverified predecessor agent-start pane %s", start.PaneID)
		}
	}
	return nil
}

func checkPredecessorWorkers(ctx context.Context, state string, preservedSockets map[string]bool) error {
	dir := managedworker.ResultDirectory(state)
	files, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, file := range files {
		name := file.Name()
		id, ext := strings.CutSuffix(name, ".result")
		if ext && api.ValidUUID(id) {
			// The old ack commits its tombstone before unlinking the answer.
			return fmt.Errorf("predecessor job %s still has a saved result; verify the result and complete its acknowledgement", id)
		}
		base, ok := strings.CutSuffix(name, ".json")
		if !ok {
			continue
		}
		path := filepath.Join(dir, name)
		if api.ValidUUID(base) {
			var receipt struct {
				ID     string                `json:"job_id"`
				Digest string                `json:"digest"`
				State  api.ReviewResultState `json:"state"`
				Acked  bool                  `json:"acked"`
			}
			data, err := privatefile.Read(path, 8192)
			if err != nil {
				return err
			}
			if json.Unmarshal(data, &receipt) != nil || receipt.ID != base || !api.ValidSHA256(receipt.Digest) {
				return fmt.Errorf("predecessor job %s has an unreadable receipt", base)
			}
			if !receipt.Acked || !receipt.State.Terminal() {
				return fmt.Errorf("predecessor job %s needs its original result and acknowledgement", base)
			}
		} else if key, ok := strings.CutPrefix(base, "managed-"); ok {
			if _, err := managedworker.SocketKey(state, filepath.Join(managedworker.SocketDirectory(state), key)); err == nil {
				if err = checkPredecessorEditor(path); err != nil {
					return err
				}
			}
		}
	}

	// A worker can continue draining its own queue after its gateway or pane
	// disappears. An empty connection sends no worker request.
	sockets := managedworker.SocketDirectory(state)
	files, err = os.ReadDir(sockets)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, file := range files {
		path := filepath.Join(sockets, file.Name())
		if _, err := managedworker.SocketKey(state, path); err != nil {
			continue
		}
		if file.Type()&os.ModeSocket == 0 {
			return fmt.Errorf("predecessor worker endpoint %s is unreadable", file.Name())
		}
		if preservedSockets[path] {
			continue
		}
		dialer := net.Dialer{Timeout: time.Second}
		conn, err := dialer.DialContext(ctx, "unix", path)
		if err == nil {
			return errors.Join(fmt.Errorf("settle and stop the live predecessor worker %s", file.Name()), conn.Close())
		}
		if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
			return fmt.Errorf("inspect predecessor worker %s: %w", file.Name(), err)
		}
	}
	return nil
}

func checkPredecessorEditor(path string) error {
	var journal struct {
		Thread string
		Editor *struct {
			Pending       *struct{ ID string }
			UnknownAction string
		}
		Entries map[string]struct {
			Thread string
			State  string
			Reason string
			Root   string `json:"actual_root"`
		}
	}
	data, err := privatefile.ReadAll(path)
	if err != nil {
		return err
	}
	if json.Unmarshal(data, &journal) != nil || journal.Thread == "" || journal.Editor == nil || journal.Entries == nil {
		return fmt.Errorf("predecessor worker journal %s is unreadable", filepath.Base(path))
	}
	if p := journal.Editor.Pending; p != nil {
		return fmt.Errorf("predecessor editor has pending input %s", p.ID)
	}
	if journal.Editor.UnknownAction != "" {
		return fmt.Errorf("predecessor editor has unresolved input %s", journal.Editor.UnknownAction)
	}
	for id, entry := range journal.Entries {
		// The original worker reserves the requested thread before checking the
		// editor revision or its current conversation. Both checks can refuse it.
		staleRefusal := entry.Thread != "" && entry.State == "refused" &&
			(entry.Reason == "target_changed" || entry.Reason == "editor_changed")
		if api.ValidUUID(id) && (entry.Thread == journal.Thread || staleRefusal) {
			switch entry.State {
			case "refused", "inserted":
				continue
			case "accepted", "steered":
				if entry.Root != "" {
					continue
				}
			}
		}
		return fmt.Errorf("predecessor worker input %s needs its original disposition", id)
	}
	return nil
}
