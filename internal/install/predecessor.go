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
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

type cutoverGeneration uint8

const (
	cutoverCurrent cutoverGeneration = iota
	cutoverLegacy
	cutoverManagedThree
	cutoverStoppedManagedThree
	cutoverManagedFour
	cutoverManagedFourLegacy
)

func (g cutoverGeneration) predecessor() bool {
	return g == cutoverLegacy || g.managedThree() || g == cutoverManagedFourLegacy
}
func (g cutoverGeneration) orchestration() bool {
	return g.managedThree() || g == cutoverManagedFour || g == cutoverManagedFourLegacy
}
func (g cutoverGeneration) managedThree() bool {
	return g == cutoverManagedThree || g == cutoverStoppedManagedThree
}
func (g cutoverGeneration) withPredecessor() cutoverGeneration {
	switch g {
	case cutoverCurrent:
		return cutoverLegacy
	case cutoverManagedFour:
		return cutoverManagedFourLegacy
	default:
		return g
	}
}

func (i *installer) crossesManagedOrchestration(ctx context.Context, installed releaseManifest) (cutoverGeneration, error) {
	if installed.Version == "" {
		witness, err := i.retainedHostWitness()
		if err != nil || witness == "" || strings.HasSuffix(witness, "\n"+api.ManagedSessionProtocol) {
			return cutoverCurrent, err
		}
		// A pre-protocol witness cannot distinguish /3 from older releases.
		// Use the stronger old census unless the current authority is proved.
		if _, err := fleet.ReadLocal(i.dirs.State); err == nil {
			return cutoverManagedFour, nil
		}
		if _, err := fleet.ReadPredecessorAuthority(i.dirs.State, filepath.Join(i.dirs.Config, "machine-handle")); err != nil {
			return cutoverCurrent, &ActionRequired{fmt.Errorf("verify the retained predecessor authority: %w", err)}
		}
		return cutoverLegacy, nil
	}
	if installed.predecessor() {
		return cutoverLegacy, nil
	}
	worker := filepath.Join(i.dirs.Data, "current", "managed", "bin", "skid-managed-worker")
	protocol, err := runtimeProtocol(ctx, worker, "--session-protocol")
	if err != nil {
		return cutoverCurrent, &ActionRequired{fmt.Errorf("verify the installed managed worker generation: %w", err)}
	}
	switch protocol {
	case api.ManagedSessionProtocol + "\n":
		return cutoverCurrent, nil
	case "managed-session/4\n":
		return cutoverManagedFour, nil
	case "managed-session/3\n":
		handle := filepath.Join(i.dirs.Config, "machine-handle")
		if _, err := fleet.ReadPredecessorAuthority(i.dirs.State, handle); err != nil {
			if installed.retainedBasePane() {
				published, readErr := fleet.ReadRecoveryAuthority(i.dirs.State, handle)
				if readErr == nil && published.Fenced && !published.Upgrade {
					backup := filepath.Join(i.dirs.State, "lifecycle-before-"+published.Local.LifecycleGeneration)
					return cutoverCurrent, verifyStoppedManagedArchive(i.dirs.State, backup)
				}
			}
			return cutoverCurrent, &ActionRequired{fmt.Errorf("verify the predecessor /3 authority: %w", err)}
		}
		if installed.retainedBasePane() {
			return cutoverStoppedManagedThree, nil
		}
		return cutoverManagedThree, nil
	default:
		return cutoverCurrent, &ActionRequired{errors.New("verify the installed managed worker generation before replacing it")}
	}
}

func checkManagedOrchestrationCutover(state string) error {
	if err := review.New(state, "", "").CheckManagedOrchestrationCutover(); err != nil {
		return &ActionRequired{err}
	}
	return checkPredecessorDelegations(state)
}

func checkPredecessorDelegations(state string) error {
	dir := filepath.Join(state, "agent-delegations")
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || !api.ValidUUID(id) {
			continue
		}
		raw, err := privatefile.Read(filepath.Join(dir, entry.Name()), api.PromptResponseLimit)
		if err != nil {
			return err
		}
		var task api.AgentDelegation
		if json.Unmarshal(raw, &task) != nil || task.ID != id {
			return &ActionRequired{fmt.Errorf("verify the original managed task record %s", id)}
		}
		if task.TaskRef != nil {
			continue
		}
		// A terminal-looking task can still own an unacknowledged result.
		if task.Seal != nil {
			return &ActionRequired{fmt.Errorf("settle managed task %s and its return with the original release", id)}
		}
		switch task.State {
		case "failed", "stopped", "disposed":
			continue
		case "delivered":
			continue
		}
		return &ActionRequired{fmt.Errorf("settle managed task %s and its return with the original release", id)}
	}
	return nil
}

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

type predecessorWorkerHistory struct {
	IDs, Journals []string
}

func checkPredecessorWorkers(ctx context.Context, state string, preservedSockets map[string]bool, generation cutoverGeneration, stoppedJournals map[string]string) (history predecessorWorkerHistory, err error) {
	dir := managedworker.ResultDirectory(state)
	files, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return history, err
	}
	for _, file := range files {
		name := file.Name()
		id, ext := strings.CutSuffix(name, ".result")
		if ext && api.ValidUUID(id) {
			// The old ack commits its tombstone before unlinking the answer.
			return history, fmt.Errorf("predecessor job %s still has a saved result; verify the result and complete its acknowledgement", id)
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
				return history, err
			}
			if json.Unmarshal(data, &receipt) != nil || receipt.ID != base || !api.ValidSHA256(receipt.Digest) {
				return history, fmt.Errorf("predecessor job %s has an unreadable receipt", base)
			}
			if !receipt.Acked || !receipt.State.Terminal() {
				return history, fmt.Errorf("predecessor job %s needs its original result and acknowledgement", base)
			}
		} else if key, ok := strings.CutPrefix(base, "managed-"); ok {
			if _, err := managedworker.SocketKey(state, filepath.Join(managedworker.SocketDirectory(state), key)); err == nil {
				ids, err := checkPredecessorEditor(path, state, generation, stoppedJournals[name])
				if err != nil {
					return history, err
				}
				history.IDs = append(history.IDs, ids...)
				if stoppedJournals[name] == "" && len(ids) != 0 {
					history.Journals = append(history.Journals, filepath.Join(filepath.Base(dir), name))
				}
			}
		}
	}

	return history, checkPredecessorWorkerSockets(ctx, state, preservedSockets)
}

// A worker can drain its queue after the gateway or pane disappears.
// An empty connection sends no worker request.
func checkPredecessorWorkerSockets(ctx context.Context, state string, preservedSockets map[string]bool) error {
	sockets := managedworker.SocketDirectory(state)
	files, err := os.ReadDir(sockets)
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

func checkPredecessorEditor(path, state string, generation cutoverGeneration, stoppedThread string) ([]string, error) {
	var journal struct {
		Thread string
		Editor *struct {
			Pending       *struct{ ID string }
			UnknownAction string
		}
		Entries map[string]struct {
			Thread             string
			State              string
			Reason             string
			ActionID           string `json:"action_id"`
			Epoch              string
			Digest             string
			RequestDigest      string          `json:"request_digest"`
			NativeID           string          `json:"native_id"`
			InteractionID      string          `json:"interaction_id"`
			QuestionFileCount  int             `json:"question_file_count"`
			QuestionImageBytes int             `json:"question_image_bytes"`
			QuestionSource     json.RawMessage `json:"question_source"`
			QuestionNames      []string        `json:"question_names"`
			Home               string          `json:"home"`
			Root               string          `json:"actual_root"`
			AcceptedItem       string          `json:"accepted_item"`
		}
	}
	data, err := privatefile.ReadAll(path)
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(data, &journal) != nil || journal.Thread == "" || journal.Editor == nil || journal.Entries == nil {
		return nil, fmt.Errorf("predecessor worker journal %s is unreadable", filepath.Base(path))
	}
	if stoppedThread != "" {
		if journal.Thread != stoppedThread {
			return nil, fmt.Errorf("stopped predecessor worker journal %s changed conversation", filepath.Base(path))
		}
		ids := make([]string, 0, len(journal.Entries)+2)
		for id, entry := range journal.Entries {
			if entry.ActionID != "" && entry.ActionID != id {
				return nil, fmt.Errorf("stopped predecessor worker journal %s changed an operation id", filepath.Base(path))
			}
			ids = append(ids, id)
		}
		if p := journal.Editor.Pending; p != nil {
			ids = append(ids, p.ID)
		}
		if journal.Editor.UnknownAction != "" {
			ids = append(ids, journal.Editor.UnknownAction)
		}
		for _, id := range ids {
			if !api.ValidUUID(id) {
				return nil, fmt.Errorf("stopped predecessor worker journal %s has an invalid operation id", filepath.Base(path))
			}
		}
		return ids, nil
	}
	if p := journal.Editor.Pending; p != nil {
		return nil, fmt.Errorf("predecessor editor has pending input %s", p.ID)
	}
	if journal.Editor.UnknownAction != "" {
		return nil, fmt.Errorf("predecessor editor has unresolved input %s", journal.Editor.UnknownAction)
	}
	var archived []string
	for id, entry := range journal.Entries {
		// The original worker reserves the requested thread before checking the
		// editor revision or its current conversation. Both checks can refuse it.
		staleRefusal := entry.Thread != "" && entry.State == "refused" &&
			(entry.Reason == "target_changed" || entry.Reason == "editor_changed")
		if api.ValidUUID(id) && (entry.Thread == journal.Thread || staleRefusal) {
			if generation.managedThree() && (entry.State == "accepted" || entry.State == "steered") &&
				(entry.ActionID != id || !api.ValidUUID(entry.Epoch) || !api.ValidSHA256(entry.Digest) ||
					!api.ValidSHA256(entry.RequestDigest) || entry.AcceptedItem == "") {
				if generation == cutoverStoppedManagedThree && entry.State == "accepted" && entry.ActionID == "" && entry.Epoch == "" && entry.RequestDigest == "" && api.ValidSHA256(entry.Digest) && entry.AcceptedItem != "" {
					// The pre-epoch editor's digest is not the gateway's input digest. The
					// frozen original receipt ties this completed row to its worker.
					claim, _, err := review.New(state, "", "").Input(id, false)
					socket := filepath.Join(managedworker.SocketDirectory(state), strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "managed-"), ".json"))
					r := claim.Receipt
					if err == nil && claim.Socket == socket && claim.Home == entry.Home && claim.Mode == "direct" && !claim.WantResult &&
						r.ActionID == id && r.Epoch == "" && r.State == "accepted" && r.Target.Thread == entry.Thread && r.ActualRoot != "" && r.ActualRoot == entry.Root {
						archived = append(archived, id)
						continue
					}
				}
				return nil, fmt.Errorf("predecessor worker input %s lacks its /3 binding", id)
			}
			if generation.managedThree() && entry.Thread == journal.Thread && entry.ActionID == id &&
				api.ValidUUID(entry.Epoch) && api.ValidSHA256(entry.Digest) && api.ValidSHA256(entry.RequestDigest) {
				switch entry.State {
				case "submitted", "closed":
					// The /3 worker sets these only after the native callback was
					// submitted or closed. File-bearing answers need separate proof.
					if api.ValidUUID(entry.InteractionID) && entry.NativeID != "" && entry.QuestionFileCount == 0 && entry.QuestionImageBytes == 0 &&
						len(entry.QuestionSource) == 0 && len(entry.QuestionNames) == 0 {
						continue
					}
				case "applied":
					claim, _, err := review.New(state, "", "").Input(id, false)
					socket := filepath.Join(managedworker.SocketDirectory(state), strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "managed-"), ".json"))
					r := claim.Receipt
					if err == nil && claim.Mode == "action" && claim.Socket == socket && r.ActionID == id &&
						r.Target.Thread == entry.Thread && r.Epoch == entry.Epoch && r.Digest == entry.RequestDigest &&
						r.NativeID != "" && r.NativeID == entry.NativeID && review.ManagedThreeActionSettled(r) {
						continue
					}
				}
			}
			switch entry.State {
			case "refused", "inserted":
				continue
			case "accepted", "steered":
				if entry.Root != "" {
					continue
				}
			}
		}
		return nil, fmt.Errorf("predecessor worker input %s needs its original disposition", id)
	}
	return archived, nil
}
