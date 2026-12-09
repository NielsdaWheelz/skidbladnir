package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// RetirementInventory only observes. In particular, it neither adopts an
// unstamped server nor asks a provider to stop. Call it before pausing clients.
type RetirementEntry struct {
	Server                                                           tmux.ServerIdentity
	NativeProcess                                                    process.Observation
	PaneID, Profile, Provider, Account, Thread, Epoch, State, Reason string
	Executable, DetachedSocket                                       string
	Detached, Managed, Compatible, Native, ForegroundUnknown         bool
	NativeCloseOwned                                                 bool
	writer                                                           agentWriter
	autoWindow                                                       string
}

func (manager *Manager) RetirementInventory(ctx context.Context) ([]RetirementEntry, error) {
	return manager.retirementInventory(ctx, false)
}

// PredecessorRetirementInventory inspects a live-preserving installer upgrade.
// Offline adoption must recheck a surviving unresolved native effect.
func (manager *Manager) PredecessorRetirementInventory(ctx context.Context) ([]RetirementEntry, error) {
	return manager.retirementInventory(ctx, true)
}

func (manager *Manager) retirementInventory(ctx context.Context, preservePredecessor bool) ([]RetirementEntry, error) {
	server, present, err := manager.tmux.InspectServer(ctx)
	if err != nil {
		return nil, err
	}
	boot, err := process.BootIdentity()
	if err != nil {
		return nil, err
	}
	var panes []tmux.PaneProcess
	if present {
		panes, err = manager.tmux.ReadPaneProcesses(ctx, server.Identity)
		if err != nil {
			return nil, err
		}
	}
	var entries []RetirementEntry
	seenPanes, seenSockets := map[string]bool{}, map[string]bool{}
	settings := manager.settings.Load()
	for _, pane := range panes {
		if seenPanes[pane.PaneID] {
			continue
		}
		seenPanes[pane.PaneID] = true
		row := RetirementEntry{Server: server.Identity, PaneID: pane.PaneID, State: "blocked"}
		agent, fg, err := observeAgent(process.PID(pane.PID), settings.profiles, true)
		switch {
		case err != nil || fg == nil:
			row.ForegroundUnknown = true
			row.Reason = "the foreground process could not be verified"
		case agent == nil:
			if process.InteractiveRootShell(process.PID(pane.PID), *fg, settings.shellPath) {
				continue
			}
			// A predecessor gateway can leave a native writer in an ordinary shell.
			_, row.Native = agentruntime.Classify(*fg)
			row.Reason = "finish foreground work in this terminal"
		case agent.WorkerSocket == "":
			row.Native = true
			after, err := process.ObserveForeground(process.PID(pane.PID))
			if err != nil || after != *fg {
				row.ForegroundUnknown, row.Reason = true, "the native foreground changed during retirement inspection"
				break
			}
			row.NativeProcess = after
			row.Profile, row.Provider = string(agent.Profile), agent.Provider.String()
			row.Reason = "close the native agent when its work is settled"
			// Only the pane root cannot be replaced by an unrelated shell job.
			if row.NativeCloseOwned = after.PID == process.PID(pane.PID); row.NativeCloseOwned && agent.Provider == agentruntime.ProviderCodex {
				args, err := process.ObserveForegroundArguments(process.PID(pane.PID), after)
				row.NativeCloseOwned = err == nil && len(args) > 1 && args[1] == "--no-daemon"
			}
		default:
			row.Profile, row.Provider = string(agent.Profile), agent.Provider.String()
			row.Managed = true
			socket := agent.WorkerSocket
			if _, err = managedworker.SocketKey(filepath.Dir(manager.recovery.path), socket); err != nil {
				row.Reason = "the worker socket does not belong to this host"
				break
			}
			seenSockets[socket] = true
			profile, found := settings.byKey[agent.Profile]
			if !found {
				row.Reason = "the worker profile cannot be attributed"
				break
			}
			row.Account, err = agentruntime.AccountScope(profile)
			env, envErr := process.ObserveForegroundEnvironment(process.PID(pane.PID), *fg)
			id := env["SKID_LAUNCH_ID"]
			marker, markerErr := privatefile.Read(manager.workerLockPath(socket), 37)
			if err != nil || envErr != nil || !api.ValidUUID(id) || markerErr != nil || string(marker) != id+"\n" {
				row.Reason = "this worker requires manual exit after its outstanding work is settled"
				break
			}
			if err = managedworker.CheckSessionProtocol(ctx, socket); err != nil {
				row.Reason = "this worker cannot verify conditional retirement; settle it in its original release"
				break
			}
			row.Compatible, row.Executable = true, fg.Executable
			status, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "session-retire-status"})
			row.Thread, row.Epoch = status.Thread, status.Epoch
			if err != nil || !api.ValidAgentThread(row.Thread) || !api.ValidUUID(row.Epoch) {
				row.Reason = "the worker could not confirm the thread and retirement capability"
				break
			}
			row.writer = agentWriter{Conversation: api.AgentConversation{Provider: row.Provider, Account: row.Account, Thread: row.Thread}, LaunchID: id, Boot: boot, Socket: socket, PID: fg.PID, Start: fg.StartIdentity,
				Target: &api.Target{TmuxID: pane.SessionID, IdentityToken: server.Identity.SessionToken(pane.SessionID), PaneID: pane.PaneID}}
			after, err := process.ObserveForeground(process.PID(pane.PID))
			if err != nil || after != *fg {
				row.Reason = "the foreground changed during retirement inspection"
				break
			}
			if status.State == "ready" {
				row.State = "ready"
			} else {
				row.Reason = status.Reason
				if row.Reason == "" {
					row.Reason = "the native worker could not verify a settled session"
				}
			}
		}
		entries = append(entries, row)
	}
	if present {
		last, err := manager.tmux.ReadPaneProcesses(ctx, server.Identity)
		if err != nil || !slices.EqualFunc(panes, last, tmux.PaneProcess.SamePlacement) {
			return nil, errors.New("the terminal workspace changed during retirement inspection")
		}
	}
	// A native daemon can retain its generation lease after its pane disappears.
	// Never authorize a workspace shutdown from the absence of a tmux row.
	writers, err := manager.savedWriters()
	if err != nil {
		return nil, err
	}
	retainedBirths := map[string]bool{}
	for _, saved := range writers {
		saved, err = manager.readWriter(saved.Conversation)
		if err != nil {
			return nil, err
		}
		if seenSockets[saved.Socket] || manager.previousWriterExited(saved, boot) {
			continue
		}
		row := RetirementEntry{Provider: saved.Conversation.Provider, Account: saved.Conversation.Account, Thread: saved.Conversation.Thread, State: "blocked", Managed: true, Reason: "the previous worker or native daemon has no verified exit", writer: saved}
		if saved.Target != nil {
			row.PaneID = saved.Target.PaneID
		}
		if saved.NativeGeneration != "" {
			if preservePredecessor {
				binding, ok := manager.retainedLegacyCodexPane(ctx, boot, saved)
				if ok && binding.Server == strings.TrimSuffix(server.Identity.SessionToken("$0"), ".0") && slices.ContainsFunc(entries, func(row RetirementEntry) bool {
					return row.Native && !row.ForegroundUnknown && row.PaneID == binding.Pane && row.NativeProcess.PID == saved.PID && row.NativeProcess.StartIdentity == saved.Start
				}) {
					retainedBirths[saved.LaunchID] = true
					continue
				}
			}
			// A saved native claim still needs its same live foreground and generation.
			target, err := manager.rawGenerationTarget(ctx, saved.NativeGeneration)
			found := err == nil && target != nil && saved.Target != nil && *target == *saved.Target && slices.ContainsFunc(entries, func(e RetirementEntry) bool {
				return e.PaneID == target.PaneID && e.NativeProcess.PID == saved.PID && e.NativeProcess.StartIdentity == saved.Start
			})
			if found {
				continue
			}
			row.Reason = "the saved native writer could not be bound to its terminal"
		} else if saved.Target != nil && saved.Target.ConversationID == saved.Conversation.Thread && saved.PID > 0 {
			live, err := manager.detachedWriter(ctx, saved, saved.LaunchID)
			if err == nil {
				p, err := process.Observe(live.PID)
				if err == nil && p.StartIdentity == saved.Start && p.Executable != "" {
					row.Detached, row.Compatible, row.Executable = true, true, p.Executable
					row.DetachedSocket = live.Socket
					row.State, row.Reason = "preserved", "the managed conversation runs independently of the terminal service"
				}
			}
		}
		entries = append(entries, row)
	}
	// Fresh births have no conversation writer until the provider identifies its
	// thread. A stopped gateway alone cannot settle that prior dispatch.
	dir := filepath.Dir(manager.birthPath(""))
	files, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, file := range files {
		if filepath.Ext(file.Name()) != ".json" {
			continue
		}
		id := strings.TrimSuffix(file.Name(), ".json")
		if retainedBirths[id] {
			continue
		}
		b, err := manager.readBirth(id)
		if err != nil {
			return nil, err
		}
		if b.Receipt.State == "claimed" || b.Receipt.State == "unknown" {
			entries = append(entries, RetirementEntry{Managed: true, State: "blocked", Reason: "observe the unresolved launch by its original id " + id})
		}
	}
	return entries, nil
}

type retirementReceipt struct {
	ID     string `json:"id"`
	Thread string `json:"thread"`
	Epoch  string `json:"epoch"`
	State  string `json:"state"`
}

type retirementAttempt struct {
	Receipt    retirementReceipt `json:"receipt"`
	Writer     agentWriter       `json:"writer"`
	AutoWindow string            `json:"autoWindow,omitempty"`
}

func (m *Manager) retirementPath(id string) string {
	return filepath.Join(filepath.Dir(m.recovery.path), "agent-retirements", id+".json")
}

func (m *Manager) readRetirement(id string) (retirementAttempt, error) {
	var a retirementAttempt
	data, err := privatefile.Read(m.retirementPath(id), 1<<16)
	if err != nil {
		return a, err
	}
	if strictjson.Decode(data, &a) != nil || a.Writer.LaunchID != id || !api.ValidUUID(a.Receipt.ID) || !api.ValidUUID(a.Receipt.Epoch) || a.Receipt.Thread != a.Writer.Conversation.Thread {
		return a, errors.New("invalid saved retirement identity")
	}
	switch a.Receipt.State {
	case "pending", "blocked", "retired":
		return a, nil
	}
	return a, errors.New("invalid saved retirement state")
}

func (m *Manager) retirementObservation(a retirementAttempt) (string, error) {
	marker := filepath.Join(managedworker.ResultDirectory(filepath.Dir(m.recovery.path)), "managed-"+filepath.Base(a.Writer.Socket)+".retired.json")
	data, err := privatefile.Read(marker, 4096)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var r retirementReceipt
	if strictjson.Decode(data, &r) != nil || !api.ValidUUID(r.ID) || !api.ValidUUID(r.Epoch) || !api.ValidAgentThread(r.Thread) || (r.State != "retired" && r.State != "draining" && r.State != "blocked" && r.State != "unknown") {
		return "", errors.New("invalid native retirement receipt")
	}
	if r.ID != a.Receipt.ID {
		if r.State == "draining" || r.State == "unknown" {
			return "", errors.New("another native retirement is unresolved")
		}
		return "", nil
	}
	if r.Thread != a.Receipt.Thread || r.Epoch != a.Receipt.Epoch {
		return "", errors.New("native retirement receipt changed target")
	}
	return r.State, nil
}

// The installer can retire only a ready peer whose exact kernel birth and
// provider epoch were independently committed with replayable settings.
func (r *RuntimeRestart) recoverableWriter(ctx context.Context, row RetirementEntry) (ManagedRecoveryWriter, error) {
	if row.State != "ready" || !row.Managed || row.PaneID == "" || r.lookup == nil {
		return ManagedRecoveryWriter{}, fmt.Errorf("settle the foreground in pane %s before restarting: %s", row.PaneID, row.Reason)
	}
	w, err := r.lookup(ctx, row.writer.Conversation, row.Epoch)
	if err != nil {
		return ManagedRecoveryWriter{}, err
	}
	h := row.writer
	if w.Conversation != h.Conversation || w.Binding.Conversation != row.Thread || w.Binding.Account.Scope() != row.Account || w.Binding.Epoch != row.Epoch ||
		!api.ValidUUID(w.NativeThread) || w.Generation != h.LaunchID || !strings.EqualFold(w.Boot, h.Boot) || w.PID != h.PID || w.Start != h.Start {
		return ManagedRecoveryWriter{}, errors.New("the committed recovery writer differs from the retiring peer")
	}
	return w, nil
}

// retireWorker runs with the external checkpoint writer held and all gateway
// effects fenced. An unknown native attempt is observed. A lost dispatch may
// rejoin only its original worker using that worker's durable idempotent id.
func (manager *Manager) retireWorker(ctx context.Context, row RetirementEntry) error {
	attempt, err := manager.prepareRetirement(row)
	if err != nil {
		return err
	}
	return manager.driveRetirement(ctx, attempt)
}

// Persist the worker's idempotent request before its enclosing operation can dispatch.
func (manager *Manager) prepareRetirement(row RetirementEntry) (retirementAttempt, error) {
	w := row.writer
	attempt, err := manager.readRetirement(w.LaunchID)
	if err == nil && attempt.Receipt.State != "blocked" {
		if attempt.Receipt.Thread != row.Thread || attempt.Receipt.Epoch != row.Epoch || !attempt.targets(w) {
			return retirementAttempt{}, errors.New("the prior retirement has a different target")
		}
		return attempt, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return retirementAttempt{}, err
	}
	id := localLaunchID("retire", w.LaunchID+"\x00"+row.Epoch+"\x00"+attempt.Receipt.ID)
	attempt = retirementAttempt{Writer: w, AutoWindow: row.autoWindow, Receipt: retirementReceipt{ID: id, Thread: row.Thread, Epoch: row.Epoch, State: "pending"}}
	return attempt, manager.saveRetirement(attempt)
}

func (a retirementAttempt) targets(w agentWriter) bool {
	return a.Writer.Conversation == w.Conversation && a.Writer.LaunchID == w.LaunchID && a.Writer.Boot == w.Boot &&
		a.Writer.PID == w.PID && a.Writer.Start == w.Start && a.Writer.Socket == w.Socket
}

func (manager *Manager) saveRetirement(attempt retirementAttempt) error {
	b, err := json.Marshal(attempt)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(manager.retirementPath(attempt.Writer.LaunchID), b)
}

var errRetireRefused = errors.New("the native provider refused retirement")

func (manager *Manager) driveRetirement(ctx context.Context, attempt retirementAttempt) error {
	return manager.applyRetirement(ctx, attempt, false, manager.saveRetirement)
}

func (manager *Manager) applyRetirement(ctx context.Context, attempt retirementAttempt, interactive bool, persist func(retirementAttempt) error) error {
	w := attempt.Writer
	if attempt.Receipt.State == "blocked" {
		return errRetireRefused
	}
	observation, err := manager.retirementObservation(attempt)
	if err != nil {
		return err
	}
	if observation == "unknown" {
		return errors.New("the native retirement outcome is unknown")
	}
	if observation == "" && attempt.Receipt.State == "pending" {
		// The worker pins the first native effect for this id before its first
		// native call. A duplicate reads that record without signaling again.
		// Only the original live generation may rejoin this conditional request.
		data, err := privatefile.Read(manager.workerLockPath(w.Socket), 37)
		if err != nil || string(data) != w.LaunchID+"\n" {
			return errors.New("original retirement generation changed")
		}
		// The exact worker checks thread, epoch, authority and pending work
		// in the same operation that journals before contacting the provider.
		event, err := managedworker.CallWriter(ctx, w.Socket, w.PID, w.Start, managedworker.Request{Op: "session-retire", SessionProtocol: api.ManagedSessionProtocol, ID: attempt.Receipt.ID, Thread: attempt.Receipt.Thread, Epoch: attempt.Receipt.Epoch, Interactive: interactive})
		if err == nil && event.State == "blocked" && (event.ID == "" && event.Reason != "" && event.Reason != "target_changed" && event.Reason != "draining" ||
			event.ID == attempt.Receipt.ID && event.Thread == attempt.Receipt.Thread && event.Epoch == attempt.Receipt.Epoch) {
			attempt.Receipt.State = "blocked"
			if err := persist(attempt); err != nil {
				return err
			}
			return fmt.Errorf("%w: %s", errRetireRefused, event.Reason)
		}
	}
	poll, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	tick := time.NewTicker(30 * time.Millisecond)
	defer tick.Stop()
	for {
		state, err := manager.retirementObservation(attempt)
		if err == nil {
			switch state {
			case "retired":
				if manager.previousWriterExited(w, w.Boot) {
					attempt.Receipt.State = "retired"
					return persist(attempt)
				}
			case "blocked":
				attempt.Receipt.State = "blocked"
				if err := persist(attempt); err != nil {
					return err
				}
				return errRetireRefused
			case "unknown":
				return errors.New("the native retirement outcome is unknown")
			}
		}
		select {
		case <-poll.Done():
			return fmt.Errorf("retirement is unresolved; observe operation %s", attempt.Receipt.ID)
		case <-tick.C:
		}
	}
}

// Retire rechecks every live target before issuing the first effect, then
// verifies the exact server and pane graph again with only idle shells left.
func (restart *RuntimeRestart) Retire(ctx context.Context) error {
	if restart.lock == nil {
		return errors.New("the checkpoint writer is required")
	}
	if restart.pending {
		return nil
	}
	manager := restart.manager
	entries, err := manager.RetirementInventory(ctx)
	if err != nil {
		return err
	}
	entries = slices.DeleteFunc(entries, func(row RetirementEntry) bool { return row.Detached && row.Compatible })
	for _, row := range entries {
		w, err := restart.recoverableWriter(ctx, row)
		if err != nil {
			return err
		}
		if w != restart.writers[row.PaneID] {
			return errors.New("a retirement target changed after admission")
		}
	}
	if len(entries) != len(restart.writers) {
		return errors.New("a planned retirement target disappeared")
	}
	settled := map[string]retirementAttempt{}
	auto, err := manager.tmux.AutomaticWindowNames(ctx, restart.observed.Identity)
	if err != nil {
		return err
	}
	if failure := manager.writeCheckpoint(restart.recipe); failure != nil {
		return errors.New("the validated workspace checkpoint could not be saved")
	}
	for _, row := range entries {
		for _, window := range restart.recipe.Windows {
			if window.ActivePaneKey == row.PaneID && auto[window.Key] {
				row.autoWindow = window.Key
				break
			}
		}
		w, err := restart.recoverableWriter(ctx, row)
		if err != nil {
			return err
		}
		if w != restart.writers[row.PaneID] {
			return errors.New("a retirement target changed before dispatch")
		}
		if err = manager.retireWorker(ctx, row); err != nil {
			return err
		}
		attempt, e := manager.readRetirement(w.Generation)
		if e != nil || !attempt.targets(row.writer) {
			return errors.New("the retired writer lacks its exact receipt")
		}
		state, e := manager.retirementObservation(attempt)
		if e != nil || state != "retired" || !manager.previousWriterExited(row.writer, w.Boot) {
			return errors.New("the writer exit could not be verified")
		}
		settled[row.PaneID] = attempt
	}
	remaining, err := manager.RetirementInventory(ctx)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(remaining, func(row RetirementEntry) bool { return !row.Detached || !row.Compatible }) {
		return errors.New("new or unresolved foreground work remains after retirement")
	}
	ids := make([]string, 0, len(restart.recipe.Sessions))
	for _, s := range restart.recipe.Sessions {
		ids = append(ids, s.Key)
	}
	fresh, fail := manager.captureCheckpoint(ctx, restart.observed.Identity, ids)
	if fail != nil || fresh.Source != restart.recipe.Source {
		return errors.New("the terminal source changed during conditional retirement")
	}
	if len(settled) != len(restart.writers) || !manager.sameRetiredWorkspace(ctx, restart.recipe, fresh, settled) {
		return errors.New("the terminal workspace changed during conditional retirement")
	}
	return nil
}
