package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// The writer record is durable before either launch path starts the provider.
// Its socket distinguishes an unconfirmed birth from another process which
// happens to open the same thread. A surviving native daemon keeps the worker's
// generation lock even after its foreground process exits.
type agentWriter struct {
	displayTitle        string // observed alongside the live writer, never persisted
	retirementQualified *bool  // optional in workers from earlier releases

	NativeThread     string                    `json:"nativeThread,omitempty"` // provider thread observed on this exact native process
	Journal          *managedJournal           `json:"journal,omitempty"`
	NativeGeneration string                    `json:"nativeGeneration,omitempty"`
	Conversation     api.AgentConversation     `json:"conversation"`
	LaunchID         string                    `json:"launchId"`
	BirthID          string                    `json:"birthId,omitempty"`
	Socket           string                    `json:"socket"`
	Boot             string                    `json:"boot"`
	PID              processinfo.PID           `json:"pid,omitempty"`
	Start            processinfo.StartIdentity `json:"start,omitempty"`
	Target           *api.Target               `json:"target,omitempty"`
	FencedRecovery   bool                      `json:"fencedRecovery,omitempty"`
	NotStarted       bool                      `json:"notStarted,omitempty"`
}

type managedJournal struct {
	Socket   string `json:"socket"`
	LaunchID string `json:"launchId"`
}

func (held agentWriter) retainedJournal() *managedJournal {
	if held.Journal != nil {
		return held.Journal
	}
	if held.Socket != "" && held.Target != nil && !held.NotStarted {
		return &managedJournal{Socket: held.Socket, LaunchID: held.birthID()}
	}
	return nil
}

func (held agentWriter) birthID() string {
	if held.BirthID != "" {
		return held.BirthID
	}
	return held.LaunchID
}

func (manager *Manager) writerPath(c api.AgentConversation) string {
	key := sha256.Sum256([]byte(c.Provider + "\x00" + c.Account + "\x00" + c.Thread))
	return filepath.Join(manager.writerDirectory(), fmt.Sprintf("%x.json", key))
}

func (manager *Manager) writerDirectory() string {
	return filepath.Join(filepath.Dir(manager.recovery.path), "agent-writers")
}

func (manager *Manager) readWriter(c api.AgentConversation) (agentWriter, error) {
	var held agentWriter
	data, err := privatefile.Read(manager.writerPath(c), 1<<16)
	if err != nil {
		return held, err
	}
	held, err = manager.decodeWriter(manager.writerPath(c), data)
	if err == nil && held.Conversation != c {
		err = errors.New("the saved conversation writer could not be verified")
	}
	return held, err
}

func (manager *Manager) decodeWriter(path string, data []byte) (agentWriter, error) {
	var held agentWriter
	if strictjson.Decode(data, &held) != nil || manager.writerPath(held.Conversation) != path || !api.ValidUUID(held.LaunchID) || held.Boot == "" || held.BirthID != "" && !api.ValidUUID(held.BirthID) {
		return held, errors.New("the saved conversation writer could not be verified")
	}
	if held.FencedRecovery && (held.BirthID == "" || held.Socket == "" || held.NativeGeneration != "") {
		return held, errors.New("invalid checkpoint writer binding")
	}
	if journal := held.Journal; journal != nil {
		if _, err := managedworker.SocketKey(filepath.Dir(manager.recovery.path), journal.Socket); err != nil ||
			!api.ValidUUID(journal.LaunchID) || held.Socket != "" && held.Socket != journal.Socket {
			return held, errors.New("invalid managed journal binding")
		}
	}
	if held.NativeGeneration != "" {
		if !api.ValidUUID(held.NativeGeneration) || held.Socket != "" || held.NativeThread != "" && !api.ValidUUID(held.NativeThread) {
			return held, errors.New("invalid native writer")
		}
		return held, nil
	}
	if _, err := managedworker.SocketKey(filepath.Dir(manager.recovery.path), held.Socket); err != nil {
		return held, err
	}
	return held, nil
}

// RecordedConversationPane is a routing hint. The caller must verify the live
// foreground, account and app conversation before addressing it.
func (manager *Manager) RecordedConversationPane(c api.AgentConversation) (api.Target, bool) {
	held, err := manager.readWriter(c)
	if err != nil || held.Target == nil || held.NotStarted {
		return api.Target{}, false
	}
	return *held.Target, true
}

// ExactReopenBirth returns the launch settings of the last writer of this visit.
// Observing its birth also resolves a launch interrupted by a previous gateway.
func (manager *Manager) ExactReopenBirth(ctx context.Context, owner ConversationDescriptor) (string, error) {
	c := api.AgentConversation{Provider: owner.Provider, Account: owner.Account, Thread: owner.Thread}
	held, err := manager.readWriter(c)
	if err != nil {
		return "", err
	}
	source := held.birthID()
	if _, err := manager.AgentLaunch(ctx, source); err != nil {
		return "", err
	}
	settings, err := manager.exactLaunchSettings(source, c)
	if err != nil || settings.Profile != owner.Profile || settings.CWD != owner.CWD {
		return "", ErrRetainedUnavailable
	}
	return source, nil
}

func (manager *Manager) savedWriters() ([]agentWriter, error) {
	dir := manager.writerDirectory()
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var writers []agentWriter
	for _, file := range files {
		if filepath.Ext(file.Name()) != ".json" {
			continue
		}
		path := filepath.Join(dir, file.Name())
		data, err := privatefile.Read(path, 1<<16)
		var writer agentWriter
		if err != nil || strictjson.Decode(data, &writer) != nil || manager.writerPath(writer.Conversation) != path {
			return nil, errors.New("a saved conversation writer cannot be inspected")
		}
		writers = append(writers, writer)
	}
	return writers, nil
}

func (manager *Manager) writeWriter(held agentWriter) error {
	data, err := json.Marshal(held)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(manager.writerPath(held.Conversation), data)
}

// ConfirmedWorker identifies a previously negotiated foreground worker while
// its socket is unavailable. This is display evidence only. New effects still
// require a live handshake and a verified conversation writer.
func (manager *Manager) ConfirmedWorker(session Session, account string) bool {
	agent, fg := session.Agent, session.foreground
	if agent == nil || fg == nil {
		return false
	}
	env, err := processinfo.ObserveForegroundEnvironment(fg.PID, *fg)
	if err != nil || !api.ValidUUID(env["SKID_LAUNCH_ID"]) {
		return false
	}
	conversation := api.AgentConversation{Provider: agent.Provider.String(), Account: account, Thread: env["SKID_RESUME_THREAD"]}
	if conversation.Thread == "" {
		birth, err := manager.readBirth(env["SKID_LAUNCH_ID"])
		if err != nil || birth.Receipt.State != "created" || birth.Conversation == nil || !birth.Conversation.MatchesAccount(conversation.Provider, account) {
			return false
		}
		conversation = *birth.Conversation
	}
	held, err := manager.readWriter(conversation)
	if err != nil || held.LaunchID != env["SKID_LAUNCH_ID"] || held.Socket != agent.WorkerSocket || held.PID != fg.PID || held.Start != fg.StartIdentity {
		return false
	}
	boot, err := processinfo.BootIdentity()
	return err == nil && held.Boot == boot
}

// A young worker may finish before the first foreground sample. The worker
// takes this lock and fsyncs its birth UUID before opening the provider. A
// matching marker read while owning that same inode proves that worker exited.
func (manager *Manager) previousWriterExited(held agentWriter, boot string) bool {
	if held.Boot != boot {
		return true
	}
	if held.PID > 0 && held.Start != "" {
		observed, err := processinfo.Observe(held.PID)
		if err == nil && observed.StartIdentity == held.Start || err != nil && !errors.Is(err, processinfo.ErrProcessAbsent) {
			return false
		}
	}
	if held.NativeGeneration != "" {
		if held.Conversation.Provider == agentruntime.ProviderCodex.String() && held.PID == 0 && !held.NotStarted {
			pid, reason := manager.nativeCodexRoute(held.NativeGeneration)
			if reason != "" {
				return true
			}
			if pid > 0 {
				_, err := processinfo.Observe(pid)
				return errors.Is(err, processinfo.ErrProcessAbsent)
			}
		}
		return held.NotStarted || held.PID > 0
	}
	generation, err := manager.releasedWorkerGeneration(held.Socket)
	if held.NotStarted && held.PID == 0 && held.Target == nil {
		// Host-proven nondispatch can leave no file or an older released
		// generation on a reused socket. A held kernel lease still wins.
		return err == nil || errors.Is(err, os.ErrNotExist)
	}
	return err == nil && generation == held.LaunchID
}

func (manager *Manager) releasedWorkerGeneration(socket string) (string, error) {
	file, err := privatefile.Open(manager.workerLockPath(socket))
	if err != nil {
		return "", err
	}
	defer file.Close()
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(file, 38))
	if err != nil {
		return "", err
	}
	generation := strings.TrimSuffix(string(data), "\n")
	if !api.ValidUUID(generation) || string(data) != generation+"\n" {
		return "", errors.New("the worker generation is unconfirmed")
	}
	return generation, nil
}

func (manager *Manager) workerLockPath(socket string) string {
	return filepath.Join(managedworker.ResultDirectory(filepath.Dir(manager.recovery.path)), "managed-"+filepath.Base(socket)+".lock")
}

var (
	errWorkerNotReady    = errors.New("the worker has no connected conversation")
	errWriterUnavailable = errors.New("the conversation writer is unavailable")
)

func liveWorkerThread(ctx context.Context, socket string) (string, error) {
	resume, err := liveWorkerResume(ctx, socket)
	// A previous worker may close an unrecognized operation without a reply.
	// Only its protocol handshake can distinguish that from a connection loss.
	if (errors.Is(err, errWorkerNotReady) || errors.Is(err, io.EOF)) && errors.Is(managedworker.CheckSessionProtocol(ctx, socket), managedworker.ErrSessionProtocol) {
		return "", managedworker.ErrSessionProtocol
	}
	return resume.thread, err
}

type workerResume struct {
	thread                   string
	additionalDirectories    []string
	model, effort, workspace string
}

func (resume workerResume) matches(other workerResume) bool {
	return resume.thread == other.thread && slices.Equal(resume.additionalDirectories, other.additionalDirectories) &&
		resume.model == other.model && resume.effort == other.effort && resume.workspace == other.workspace
}

func liveWorkerResume(ctx context.Context, socket string) (workerResume, error) {
	controls, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "review-controls"})
	if err != nil {
		return workerResume{}, err
	}
	resume := workerResume{thread: controls.Thread, additionalDirectories: controls.AdditionalDirectories}
	if (controls.State != "idle" && controls.State != "working" && controls.State != "needs-input") || !api.ValidAgentThread(controls.Thread) {
		return resume, errWorkerNotReady
	}
	return resume, nil
}

func (manager *Manager) observedLaunchID(socket, lifetime string) string {
	if data, err := privatefile.Read(manager.workerLockPath(socket), 37); err == nil {
		id := strings.TrimSuffix(string(data), "\n")
		if api.ValidUUID(id) && string(data) == id+"\n" {
			return id
		}
	}
	return localLaunchID("observed", lifetime)
}

// Checkpoint both the exact provider thread and the process which held it.
// Explicit resume must still see this owner if tmux disappears first.
func (manager *Manager) checkpointWriter(ctx context.Context, source checkpointSource, observation recoveryAgentObservation, resume workerResume) (agentWriter, bool) {
	confirmed, err := observeWorkerResume(ctx, observation)
	if err != nil || !confirmed.matches(resume) {
		return agentWriter{}, false
	}
	after, err := processinfo.ObserveForeground(processinfo.PID(observation.pane.PID))
	if err != nil || after != observation.foreground {
		return agentWriter{}, false
	}
	c := api.AgentConversation{Provider: observation.provider.String(), Account: observation.scope, Thread: resume.thread}
	held, err := manager.readWriter(c)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return agentWriter{}, false
	}
	id := manager.observedLaunchID(observation.socket, source.Server.Epoch+"\x00"+observation.pane.Key+"\x00"+string(after.StartIdentity))
	if held.Socket == observation.socket {
		if held.LaunchID != id {
			return agentWriter{}, false
		}
	} else {
		if held.Socket != "" && !manager.previousWriterExited(held, source.BootID) {
			return agentWriter{}, false
		}
		held = agentWriter{LaunchID: id, Socket: observation.socket, Conversation: c}
	}
	if held.PID == after.PID && held.Start == after.StartIdentity && held.Boot == source.BootID {
		return held, true
	}
	held.Boot, held.PID, held.Start, held.NotStarted = source.BootID, after.PID, after.StartIdentity, false
	return held, manager.writeWriter(held) == nil
}

func launchWorkerKey(id string) []byte {
	key := sha256.Sum256([]byte("skid.agent-session/2\x00" + id))
	return key[:16]
}

func (manager *Manager) AgentLaunchSocket(id string) string {
	return managedworker.SocketPath(filepath.Dir(manager.recovery.path), launchWorkerKey(id))
}

// Recovery and first observation of an existing worker have no client UUID.
// Their identity is derived from the durable source lifetime and pane, never
// from a display name. These locally generated UUIDs use the custom v8 space.
func localLaunchID(purpose, identity string) string {
	sum := sha256.Sum256([]byte("skid.agent-session/2/" + purpose + "\x00" + identity))
	sum[6] = sum[6]&0x0f | 0x80
	sum[8] = sum[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// CheckConversationWriter admits a new provider effect only for the exact
// account, thread, pane and process. Reading an existing receipt has no effect.
func (manager *Manager) CheckConversationWriter(ctx context.Context, target api.ReviewTarget) error {
	if target.Session.Machine != manager.recovery.machine.String() || !ValidSessionRef(target.Session) ||
		!api.ValidPeerForeground(target.Foreground) || !api.ValidSHA256(target.Account) || target.Thread == "" ||
		target.Session.ConversationID == "" && !tmux.ValidID(target.PaneID, '%') ||
		target.Session.ConversationID != "" && (target.Session.ConversationID != target.Thread || target.PaneID != "") {
		return errors.New("the requested writer identity is incomplete")
	}
	id := localLaunchID("observed", branchKey(target.Session)+"\x00"+target.PaneID+"\x00"+target.Foreground.StartIdentity)
	c := api.AgentConversation{Provider: target.Foreground.Provider, Account: target.Account, Thread: target.Thread}
	// A sibling can be visible in tmux before its worker serves the socket.
	// Rescan all holders before dispatch, releasing the host gate between reads.
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for {
		if err := manager.acquire(ctx); err != nil {
			return err
		}
		_, err := manager.claimConversation(ctx, id, c, &target, nil, "")
		manager.release()
		if !errors.Is(err, errWorkerNotReady) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// A handoff owns both visits until it either commits or returns the source.
// Only its own managed continuation may start in the intervening phases.
func (manager *Manager) writerHandoff(c api.AgentConversation, continuation string) (newSocket bool, err error) {
	transfer, err := manager.threadHandoff(c.Thread)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	switch transfer.Phase {
	case "committed":
		if !c.MatchesAccount(transfer.Destination.Provider, transfer.Destination.Account) {
			return false, errors.New("this app conversation now uses a different provider")
		}
	case "closing", "released", "starting":
		if continuation != transfer.ID {
			return false, ErrConversationTransition
		}
		return transfer.Destination.Native == "" || transfer.Request.Worktree != nil, nil
	case "failed", "blocked":
		if !c.MatchesAccount(transfer.Source.Provider, transfer.Source.Account) {
			return false, errors.New("the provider switch did not complete")
		}
	default:
		return false, ErrConversationTransition
	}
	return false, nil
}

// claimConversation runs under the host mutation gate. It returns a verified
// live target to reattach, or a durable reservation for a new worker.
func (manager *Manager) claimConversation(ctx context.Context, id string, c api.AgentConversation, expected *api.ReviewTarget, beforeReserve func() error, recoveryOf string) (agentWriter, error) {
	newSocket, err := manager.writerHandoff(c, id)
	if err != nil {
		return agentWriter{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	inspectionError := func(err error) error {
		if beforeReserve != nil && ctx.Err() != nil {
			return ErrAgentLaunchPreflightUnavailable
		}
		return err
	}
	boot, err := processinfo.BootIdentity()
	if err != nil {
		return agentWriter{}, err
	}
	held, err := manager.readWriter(c)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return agentWriter{}, err
	}
	if recoveryOf != "" && held.LaunchID != recoveryOf {
		return agentWriter{}, errors.New("the checkpoint writer generation changed")
	}
	preferred := held.Target
	if expected != nil {
		preferred = &api.Target{ConversationID: expected.Session.ConversationID, TmuxID: expected.Session.TmuxID, IdentityToken: expected.Session.IdentityToken, PaneID: expected.PaneID}
	}
	live, err := manager.liveConversation(ctx, c, preferred, "")
	if err != nil {
		return agentWriter{}, inspectionError(err)
	}
	if expected != nil && (live == nil || *live.Target != *preferred || int64(live.PID) != expected.Foreground.PID || string(live.Start) != expected.Foreground.StartIdentity) {
		return agentWriter{}, errors.New("the requested writer no longer holds this conversation")
	}
	if held.NativeGeneration != "" && !manager.previousWriterExited(held, boot) {
		return agentWriter{}, errors.New("native writer still holds this conversation; reopen its original launch")
	}
	// A checkpoint child reads this exact writer record under its journal's
	// lifetime lock before any provider contact. Keeping that lock until the
	// replacement is durable excludes both an unready owner and a delayed child.
	canReplaceRecovery := live == nil && expected == nil && held.FencedRecovery && held.Target == nil && held.PID == 0 && held.Start == "" && held.Boot == boot
	if canReplaceRecovery {
		lock := manager.workerLockPath(held.Socket)
		if err := os.MkdirAll(filepath.Dir(lock), 0700); err != nil {
			return agentWriter{}, err
		}
		owner, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return agentWriter{}, err
		}
		defer owner.Close()
		if err := syscall.Flock(int(owner.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			return agentWriter{}, fmt.Errorf("%w while restoring the conversation: %w", errWriterUnavailable, err)
		}
	}
	if !canReplaceRecovery && held.Socket != "" && (live == nil || live.Socket != held.Socket) && !manager.previousWriterExited(held, boot) {
		if held.PID == 0 && !held.NotStarted {
			if held.BirthID != "" {
				return agentWriter{}, fmt.Errorf("%w while restoring its saved pane", errWriterUnavailable)
			}
			if birth, err := manager.readBirth(held.LaunchID); err == nil && birth.Receipt.State == "unknown" && birth.Receipt.Target != nil {
				return agentWriter{}, fmt.Errorf("%w in pane %s", errWriterUnavailable, birth.Receipt.Target.PaneID)
			}
		}
		return agentWriter{}, errors.New("the previous conversation writer has no verified exit")
	}
	if live != nil {
		if held.Socket == live.Socket {
			live.LaunchID, live.BirthID = held.LaunchID, held.BirthID
		} else {
			live.LaunchID = manager.observedLaunchID(live.Socket, live.Target.IdentityToken+"\x00"+live.Target.PaneID+"\x00"+string(live.Start))
		}
		live.Boot = boot
		if held.PID == live.PID && held.Start == live.Start && held.Socket == live.Socket && held.Boot == boot && held.Target != nil && *held.Target == *live.Target {
			return held, nil
		}
		return *live, manager.writeWriter(*live)
	}
	if held.Socket == "" && !api.ValidUUID(c.Thread) {
		return agentWriter{}, errors.New("the provider has not confirmed this exact thread id")
	}
	journal := held.retainedJournal()
	socket := held.Socket
	if socket == "" && journal != nil {
		socket = journal.Socket
	}
	if socket == "" {
		socket = manager.AgentLaunchSocket(id)
	} else {
		server, present, err := manager.tmux.InspectServer(ctx)
		if err != nil {
			return agentWriter{}, inspectionError(err)
		}
		if present {
			if server.Identity.Epoch == "" {
				return agentWriter{}, errors.New("the terminal server changed before reopening the conversation")
			}
			if err = manager.sweepPaneWindows(ctx, server.Identity); err != nil {
				return agentWriter{}, inspectionError(err)
			}
		}
		path := filepath.Join(managedworker.ResultDirectory(filepath.Dir(manager.recovery.path)), "managed-"+filepath.Base(socket)+".retired.json")
		data, err := privatefile.Read(path, 4096)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return agentWriter{}, err
		}
		if err == nil {
			var last retirementReceipt
			if strictjson.Decode(data, &last) != nil || !api.ValidUUID(last.ID) || !api.ValidUUID(last.Epoch) || last.Thread != c.Thread || last.State != "retired" && last.State != "blocked" {
				return agentWriter{}, errors.New("the previous native retirement remains unresolved")
			}
		}
	}
	if newSocket {
		// A visit before /clear may still have receipts in the old socket journal.
		// A fresh native binding gets a new journal. The old one remains readable.
		socket = manager.AgentLaunchSocket(id)
		journal = nil
	}
	if beforeReserve != nil {
		if err := beforeReserve(); err != nil {
			return agentWriter{}, err
		}
	}
	next := agentWriter{Conversation: c, LaunchID: id, Boot: boot, Socket: socket, Journal: journal}
	if recoveryOf != "" {
		next.BirthID = held.birthID()
		next.FencedRecovery = true
	}
	return next, manager.writeWriter(next)
}

func (manager *Manager) writerPanes(ctx context.Context) (tmux.ServerIdentity, []tmux.PaneProcess, error) {
	observed, present, err := manager.tmux.InspectServer(ctx)
	if err != nil {
		return tmux.ServerIdentity{}, nil, err
	}
	if !present {
		return tmux.ServerIdentity{}, nil, nil
	}
	server := observed.Identity
	if err = manager.requireManaged(ctx, observed, present); err != nil {
		return server, nil, err
	}
	if present && server.Epoch == "" && observed.SessionCount != 0 {
		return server, nil, errors.New("the running terminal server has no verified lifetime")
	}
	panes, err := manager.tmux.ReadPaneProcesses(ctx, server)
	return server, panes, err
}

func writerTargetInPane(target *api.Target, paneID string, server tmux.ServerIdentity, panes []tmux.PaneProcess) bool {
	return target != nil && target.PaneID == paneID && target.IdentityToken == server.SessionToken(target.TmuxID) &&
		slices.ContainsFunc(panes, func(link tmux.PaneProcess) bool {
			return link.SessionID == target.TmuxID && link.PaneID == paneID
		})
}

// The host receipts the exact pane before it can observe the provider's socket.
// The pending birth and current writer reservation together bind that pane to
// one opening conversation, even before the worker can answer review-controls.
func (manager *Manager) pendingWriterBirth(held agentWriter, paneID string, server tmux.ServerIdentity, panes []tmux.PaneProcess) bool {
	birth, err := manager.readBirth(held.LaunchID)
	if err != nil || birth.Receipt.State != "unknown" || birth.Conversation == nil || *birth.Conversation != held.Conversation ||
		!held.Conversation.MatchesAccount(birth.Provider, birth.Account) || !writerTargetInPane(birth.Receipt.Target, paneID, server, panes) {
		return false
	}
	boot, err := processinfo.BootIdentity()
	return err == nil && held.Boot == boot
}

// Inspect every pane, including inactive windows. Titles and directories are
// mutable labels. Only process-bound thread evidence narrows a native holder.
func paneWriter(pid processinfo.PID) (*processinfo.Observation, agentruntime.Agent, map[string]string, error) {
	foreground, err := paneForeground(pid)
	if err != nil || foreground == nil {
		return nil, agentruntime.Agent{}, nil, err
	}
	env, err := processinfo.ObserveForegroundEnvironment(pid, *foreground)
	if err != nil {
		return nil, agentruntime.Agent{}, nil, errors.New("a pane's foreground account could not be verified")
	}
	agent, known := agentruntime.Classify(*foreground)
	if !known {
		agent, known = agentruntime.ManagedForeground(*foreground, env)
	}
	if !known {
		return nil, agentruntime.Agent{}, nil, nil
	}
	return foreground, agent, env, nil
}

func (manager *Manager) liveConversation(ctx context.Context, c api.AgentConversation, preferred *api.Target, freshSocket string) (*agentWriter, error) {
	return manager.inspectConversation(ctx, c, preferred, freshSocket, api.LaunchManaged)
}

func (manager *Manager) inspectConversation(ctx context.Context, c api.AgentConversation, preferred *api.Target, freshSocket string, mode api.LaunchMode) (*agentWriter, error) {
	server, panes, err := manager.writerPanes(ctx)
	if err != nil {
		return nil, err
	}
	var found *agentWriter
	held, readErr := manager.readWriter(c)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return nil, readErr
	}
	if held.Target != nil && held.Target.ConversationID == c.Thread && !held.NotStarted {
		live, err := manager.detachedWriter(ctx, held, held.LaunchID)
		if err == nil {
			found = &live
		} else {
			boot, bootErr := processinfo.BootIdentity()
			if bootErr != nil || !manager.previousWriterExited(held, boot) {
				return nil, errWriterUnavailable
			}
			// A close can have retired its worker before settling the branch.
			// Both launch modes must leave its generation available for replay.
			branches, err := manager.readBranches()
			if err != nil {
				return nil, err
			}
			if claims := branches.claims(c.Thread); claims.Unresolved || claims.Fence != nil {
				return nil, branchUnresolved()
			}
		}
	}
	var nativePanes []string
	var nativeID string
	seen := make(map[string]bool)
	for _, pane := range panes {
		if seen[pane.PaneID] {
			continue
		}
		seen[pane.PaneID] = true
		foreground, agent, env, err := paneWriter(processinfo.PID(pane.PID))
		if err != nil {
			return nil, err
		}
		if foreground == nil {
			continue
		}
		provider, socket := agent.Provider, agent.WorkerSocket
		// A qualified fresh provider start minted its own thread. Observing
		// that birth requires its original socket, without narrowing a native
		// pane whose thread is unknown. Resumes and effects scan every holder.
		if freshSocket != "" && socket != freshSocket {
			continue
		}
		if provider.String() != c.Provider {
			continue
		}
		account, err := agentruntime.ObservedAccountScope(provider, env)
		thread := ""
		if socket == "" {
			account, thread, err = manager.observedNativeVisit(ctx, provider, env, *foreground, server.SessionToken(pane.SessionID), pane.PaneID, c.Account)
		}
		if err != nil {
			return nil, errors.New("a live agent could hold this account; its identity is unavailable")
		}
		if account != c.Account {
			continue
		}
		if socket == "" && provider == agentruntime.ProviderCodex {
			// A native process may own multiple threads. The home-wide
			// writer protocol also accounts for clients outside tmux.
			continue
		}
		if socket == "" {
			if thread != "" && thread != c.Thread && nativeID == "" {
				_, nativeID, err = manager.nativeConversationIDs(ctx, c, "", false)
				if err != nil {
					return nil, errors.New("a native pane's conversation could not be verified")
				}
			}
			again, current, e := manager.observedNativeVisit(ctx, provider, env, *foreground, server.SessionToken(pane.SessionID), pane.PaneID, c.Account)
			stable := e == nil && again == account && thread != "" && current == thread
			if mode == api.LaunchNative && stable && (thread == c.Thread || thread == nativeID) {
				if found != nil {
					return nil, errors.New("more than one writer may hold this conversation")
				}
				found = &agentWriter{Conversation: c, PID: foreground.PID, Start: foreground.StartIdentity, Target: &api.Target{TmuxID: pane.SessionID, IdentityToken: server.SessionToken(pane.SessionID), PaneID: pane.PaneID}}
			} else if !stable || thread == c.Thread || thread == nativeID {
				nativePanes = append(nativePanes, pane.PaneID)
			}
		} else {
			if _, err := managedworker.SocketKey(filepath.Dir(manager.recovery.path), socket); err != nil {
				return nil, errors.New("a live worker could not be attributed to this host")
			}
			thread, err = liveWorkerThread(ctx, socket)
			if err != nil {
				// A different thread's pending claim can account for a worker
				// opening it. A missing socket also needs the exact launch pane;
				// other transport errors do not identify the conversation.
				notReady, missing := errors.Is(err, errWorkerNotReady), errors.Is(err, syscall.ENOENT)
				intended, id := env["SKID_RESUME_THREAD"], env["SKID_LAUNCH_ID"]
				if (notReady || missing) && api.ValidAgentThread(intended) && intended != c.Thread &&
					(thread == "" || thread == intended) && api.ValidUUID(id) {
					claim, e := manager.readWriter(api.AgentConversation{Provider: c.Provider, Account: c.Account, Thread: intended})
					if e == nil && claim.LaunchID == id && claim.Socket == socket && !claim.NotStarted &&
						claim.PID == 0 && claim.Start == "" && claim.Target == nil &&
						(notReady || manager.pendingWriterBirth(claim, pane.PaneID, server, panes)) {
						thread, err = intended, nil
					}
				}
				if err != nil {
					if errors.Is(err, managedworker.ErrSessionProtocol) {
						return nil, fmt.Errorf("the worker in pane %s requires an update", pane.PaneID)
					}
					if (notReady || missing) && api.ValidUUID(id) && manager.AgentLaunchSocket(id) == socket {
						return nil, fmt.Errorf("worker in pane %s: %w", pane.PaneID, errWorkerNotReady)
					}
					if notReady || missing || managedworker.SessionProtocolUnanswered(err) {
						return nil, fmt.Errorf("pane %s: %w", pane.PaneID, errWriterUnavailable)
					}
					return nil, fmt.Errorf("worker in pane %s has no verified conversation", pane.PaneID)
				}
			}
		}
		after, err := processinfo.ObserveForeground(processinfo.PID(pane.PID))
		if err != nil || after != *foreground {
			return nil, errors.New("a pane's foreground changed while checking conversation ownership")
		}
		if socket == "" || thread != c.Thread {
			continue
		}
		if err := managedworker.CheckSessionProtocol(ctx, socket); err != nil {
			if managedworker.SessionProtocolUnanswered(err) {
				return nil, fmt.Errorf("pane %s: %w", pane.PaneID, errWriterUnavailable)
			}
			return nil, fmt.Errorf("the worker in pane %s requires an update", pane.PaneID)
		}
		target := api.Target{TmuxID: pane.SessionID, IdentityToken: server.SessionToken(pane.SessionID), PaneID: pane.PaneID}
		if writerTargetInPane(preferred, pane.PaneID, server, panes) {
			target = *preferred
		}
		if found != nil {
			return nil, errors.New("two managed workers hold this conversation")
		}
		found = &agentWriter{Conversation: c, Socket: socket, PID: foreground.PID, Start: foreground.StartIdentity, Target: &target}
	}
	afterServer, after, err := manager.writerPanes(ctx)
	if err != nil {
		return nil, err
	}
	if afterServer != server || !slices.Equal(panes, after) {
		return nil, errors.New("the panes changed while checking conversation ownership")
	}
	if len(nativePanes) > 0 {
		names := strings.Join(nativePanes, ", ")
		if found != nil {
			return nil, fmt.Errorf("a managed worker and native pane %s may both hold this conversation", names)
		}
		return nil, fmt.Errorf("native pane %s may hold this conversation; close it before resuming", names)
	}
	if c.Provider == agentruntime.ProviderCodex.String() && freshSocket == "" {
		// The socket already proved the exact managed writer. A reader of its
		// existing session needs neither a second metadata connection nor a
		// competing lock probe against the provider's own writer.
		if found != nil {
			return found, nil
		}
		var home string
		for _, profile := range manager.Profiles() {
			if profile.Provider != agentruntime.ProviderCodex {
				continue
			}
			if profile.AuthHome != "" {
				profile.Home = profile.AuthHome
			}
			if account, e := retainedAccountScope(profile); e == nil && account == c.Account {
				home, e = filepath.EvalSymlinks(profile.Home)
				if e != nil {
					return nil, errWriterUnavailable
				}
				break
			}
		}
		if home == "" || !manager.codexWriterCoverage(ctx, home) {
			return nil, errWriterUnavailable
		}
		_, native, e := manager.nativeConversationIDs(ctx, c, "", false)
		if e != nil || !api.ValidUUID(native) {
			return nil, errWriterUnavailable
		}
		locks := probeCodexLocks(ctx, home)
		if !locks.complete || locks.unknown[native] {
			return nil, errWriterUnavailable
		}
		// A verified managed socket can be reached while its Codex writer
		// owns the native lock. Occupancy alone never identifies a raw pane.
		if locks.held[native] {
			return nil, errors.New("this conversation already has a native writer")
		}
	}
	return found, nil
}

// The host claims one public identity for both spellings of a provider thread.
func (manager *Manager) publicConversation(ctx context.Context, c api.AgentConversation, cwd string, requireOpen bool) (*api.AgentConversation, error) {
	app, _, err := manager.conversationIDs(ctx, c.Provider, c.Account, cwd, c.Thread, requireOpen)
	if err != nil {
		return nil, err
	}
	c.Thread = app
	return &c, nil
}
