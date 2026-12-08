package sessions

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

func (manager *Manager) startManagedProcess(cwd string, profile agentruntime.ProfileKey, launch *workerLaunch) error {
	command, err := launch.command(filepath.Dir(manager.recovery.path), manager.recovery.machine.String(), profile, launch.ProfileCommand)
	if err != nil {
		return err
	}

	// The gateway owns admission. The worker belongs to a separate OS session
	// on macOS and a separate user scope on systemd hosts.
	shell := "/bin/sh"
	args := []string{"-c", command}
	if runtime.GOOS == "linux" {
		args = append([]string{"--user", "--scope", "--quiet", "--unit=skid-managed-" + launch.LaunchID + ".scope", shell}, args...)
		shell = "systemd-run"
	}
	child := exec.Command(shell, args...)
	child.Dir = cwd
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	child.Env = append(os.Environ(), "TMUX=", "TMUX_PANE=")
	if err := child.Start(); err != nil {
		return err
	}
	// Wait releases the child process resources if this gateway outlives it.
	// Cancelling an HTTP request or stopping the gateway cannot cancel the worker.
	go func() { _ = child.Wait() }()
	return nil
}

func (manager *Manager) detachedWriter(ctx context.Context, held agentWriter, id string) (agentWriter, error) {
	path := manager.workerLockPath(held.Socket)
	marker, err := privatefile.Read(path, 37)
	if err != nil || string(marker) != id+"\n" {
		return agentWriter{}, errWorkerNotReady
	}

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	controls, worker, err := managedworker.ObserveWriter(ctx, held.Socket)
	if err != nil {
		return agentWriter{}, err
	}
	if controls.SessionProtocol != api.ManagedSessionProtocol {
		return agentWriter{}, managedworker.ErrSessionProtocol
	}
	if !api.ValidUUID(controls.Thread) ||
		controls.State != "idle" && controls.State != "working" && controls.State != "needs-input" {
		return agentWriter{}, errWorkerNotReady
	}
	if held.Conversation.Thread != "" && held.Conversation.Thread != controls.Thread ||
		held.PID != 0 && (held.PID != worker.PID || held.Start != worker.StartIdentity) || worker.TerminalDevice != 0 {
		return agentWriter{}, errWriterUnavailable
	}
	after, err := privatefile.Read(path, 37)
	if err != nil || string(after) != string(marker) {
		return agentWriter{}, errWriterUnavailable
	}
	boot, err := process.BootIdentity()
	if err != nil {
		return agentWriter{}, err
	}
	if held.Boot != "" && held.Boot != boot {
		return agentWriter{}, errWriterUnavailable
	}
	held.Boot = boot
	held.LaunchID = id
	held.Conversation.Thread = controls.Thread
	title := controls.DisplayTitle
	if controls.Lifecycle != nil && controls.Lifecycle.Title != "" {
		title = controls.Lifecycle.Title
	}
	held.displayTitle = strings.TrimSpace(displaytext.SingleLine(title))
	held.retirementQualified = controls.RetirementQualified
	held.PID, held.Start = worker.PID, worker.StartIdentity
	held.Target = &api.Target{ConversationID: controls.Thread}
	return held, nil
}

func (manager *Manager) observeManagedBirth(ctx context.Context, birth agentBirth, held agentWriter, socket string) api.AgentLaunchReceipt {
	id := birth.Receipt.LaunchID
	if birth.Settings == nil || !api.ValidSHA256(birth.Account) {
		return birth.Receipt
	}
	if held.Socket == "" {
		held.Socket = socket
		held.Conversation = api.AgentConversation{Provider: birth.Provider, Account: birth.Account}
	}
	live, err := manager.detachedWriter(ctx, held, id)
	if err != nil {
		if progress := manager.worktreeLaunchProgress(id, socket); progress != "" {
			birth.Receipt.Reason = progress
		}
		return birth.Receipt
	}

	other, err := manager.readWriter(live.Conversation)
	if err != nil && !errors.Is(err, os.ErrNotExist) ||
		err == nil && other.LaunchID != id && !manager.previousWriterExited(other, live.Boot) {
		return birth.Receipt
	}
	if manager.writeWriter(live) != nil {
		return birth.Receipt
	}
	if settings := birth.Settings; settings.PendingCheckout {
		checkout, err := readCheckoutProgress(manager.checkoutProgressPath(id), id)
		if err != nil || checkout.State != "bound" || checkout.Socket != filepath.Base(socket) ||
			checkout.Thread != live.Conversation.Thread || checkout.Source != settings.CWD ||
			checkout.Account != birth.Account || checkout.Provider != strings.ToLower(birth.Provider) {
			return birth.Receipt
		}
		settings.CWD, settings.PendingCheckout = checkout.CWD, false
	}
	birth.Conversation = &live.Conversation
	birth.Receipt.State, birth.Receipt.Target, birth.Receipt.Reason = "created", live.Target, ""
	birth.Receipt.Open = &api.SessionOpen{Kind: "managed", Target: live.Target}
	if manager.writeBirth(birth) != nil {
		birth.Receipt.State, birth.Receipt.Target, birth.Receipt.Open = "unknown", nil, nil
	}
	return birth.Receipt
}

// A checkpoint owns both the new instance and its original birth before the
// provider opens. A gateway restart may occur between that dispatch and proof.
func (held agentWriter) awaitingRecoveryWriter() bool {
	return held.Target == nil && !held.NotStarted && held.BirthID != "" && held.PID == 0
}

// Settle only the reserved generation. A later launch, close or handoff owns
// its own lease even if it reused the original journal socket.
func (manager *Manager) confirmRecoveryWriter(ctx context.Context, pending agentWriter) (agentWriter, error) {
	if err := manager.acquire(ctx); err != nil {
		return agentWriter{}, err
	}
	defer manager.release()
	return manager.confirmRecoveryWriterLocked(ctx, pending)
}

func (manager *Manager) confirmRecoveryWriterLocked(ctx context.Context, pending agentWriter) (agentWriter, error) {
	current, err := manager.readWriter(pending.Conversation)
	if err != nil {
		return agentWriter{}, err
	}
	if current.LaunchID != pending.LaunchID || !current.awaitingRecoveryWriter() {
		return current, nil
	}
	live, err := manager.detachedWriter(ctx, current, current.LaunchID)
	if err != nil {
		return agentWriter{}, err
	}
	return live, manager.writeWriter(live)
}

// ResolveManaged resolves the current app conversation visit and its live writer.
// The caller can bind a mutation to this result without addressing a terminal.
func (manager *Manager) ResolveManaged(ctx context.Context, thread string) (Session, error) {
	return manager.resolveManaged(ctx, thread, manager.confirmRecoveryWriter)
}

func (manager *Manager) resolveManaged(ctx context.Context, thread string, confirm func(context.Context, agentWriter) (agentWriter, error)) (Session, error) {
	owner, err := manager.CurrentConversation(ctx, thread)
	if err != nil {
		return Session{}, err
	}
	conversation := api.AgentConversation{Provider: owner.Provider, Account: owner.Account, Thread: owner.Thread}
	held, err := manager.readWriter(conversation)
	if err == nil && held.awaitingRecoveryWriter() {
		// Publish the verified writer durably before exposing any mutable actor.
		// The stored PID and start identity then govern replacement after exit.
		pendingID := held.LaunchID
		held, err = confirm(ctx, held)
		if err == nil && held.LaunchID != pendingID {
			return Session{}, errWriterUnavailable
		}
	}
	if err != nil || held.Target == nil || held.Target.ConversationID != thread || held.NotStarted || held.PID == 0 {
		return Session{}, errWriterUnavailable
	}
	live, err := manager.detachedWriter(ctx, held, held.LaunchID)
	if err != nil {
		return Session{}, err
	}
	profile, ok := manager.Profile(agentruntime.ProfileKey(owner.Profile))
	if !ok {
		return Session{}, errWriterUnavailable
	}
	birth, err := manager.readBirth(live.birthID())
	if err != nil || birth.Settings == nil || !birth.matchesConversation(conversation) {
		return Session{}, errWriterUnavailable
	}
	settings := birth.Settings
	label, naming := settings.Label, api.NameManual
	if label == "" {
		label, naming = cmp.Or(live.displayTitle, profile.Label, string(profile.Key)), api.NameAutomatic
	}
	workspace, err := group.Parse(settings.Group)
	if err != nil {
		return Session{}, err
	}
	// Older workers exposed no qualification flag. None of those workers
	// qualified Antigravity close. Existing Codex and Claude controls still
	// check their exact worker before dispatch.
	closeUnqualified := profile.Provider == agentruntime.ProviderAntigravity
	if live.retirementQualified != nil {
		closeUnqualified = !*live.retirementQualified
	}
	return Session{
		ConversationID: thread, ConversationAccount: owner.Account, CWD: owner.CWD, TmuxName: label, NameMode: naming, LaunchProfile: profile.Key, AgentLabel: profile.Label,
		ManagedCloseUnqualified: closeUnqualified,
		Objective:               settings.Objective, Group: workspace, family: settings.Family,
		Agent: &agentruntime.Agent{Provider: profile.Provider, Profile: profile.Key, PID: live.PID, StartIdentity: live.Start, WorkerSocket: live.Socket},
	}, nil
}

// ManagedPredecessor proves that one old pane and the current writer name the
// same durable journal. It grants only migration of client-side draft custody.
func (manager *Manager) ManagedPredecessor(ctx context.Context, thread string) (api.ManagedPredecessor, error) {
	mapping, _, err := manager.managedPredecessor(ctx, thread)
	return mapping, err
}

func (manager *Manager) managedPredecessor(ctx context.Context, thread string) (api.ManagedPredecessor, agentWriter, error) {
	owner, err := manager.describeConversation(ctx, thread, true)
	if err != nil {
		return api.ManagedPredecessor{}, agentWriter{}, err
	}
	conversation := api.AgentConversation{Provider: owner.Provider, Account: owner.Account, Thread: thread}
	held, err := manager.readWriter(conversation)
	if err != nil || held.Target == nil || held.Target.ConversationID != thread || held.Journal == nil || held.Journal.Socket != held.Socket {
		return api.ManagedPredecessor{}, agentWriter{}, ErrRetainedUnavailable
	}
	birth, err := manager.readBirth(held.Journal.LaunchID)
	if err != nil || birth.Receipt.State != "created" || birth.Receipt.Target == nil ||
		birth.Receipt.Target.TmuxID == "" || birth.Receipt.Interface == api.LaunchNative || !birth.matchesConversation(conversation) {
		return api.ManagedPredecessor{}, agentWriter{}, ErrRetainedUnavailable
	}
	// The upgraded worker uses the original socket key. Read only identity
	// from its journal, leaving draft, attachment and result bytes in place.
	path := filepath.Join(managedworker.ResultDirectory(filepath.Dir(manager.recovery.path)), "managed-"+filepath.Base(held.Socket)+".json")
	var identity struct {
		Thread string `json:"thread"`
		Native string `json:"nativeThread"`
	}
	if data, err := privatefile.ReadAll(path); err != nil || json.Unmarshal(data, &identity) != nil ||
		identity.Thread != owner.Thread || identity.Native != owner.Native {
		return api.ManagedPredecessor{}, agentWriter{}, ErrRetainedUnavailable
	}
	original := birth.Receipt.Target
	return api.ManagedPredecessor{
		State: "mapped", ConversationID: thread, Provider: owner.Provider, Account: owner.Account,
		Session: api.SessionRef{Machine: manager.recovery.machine.String(), TmuxID: original.TmuxID, IdentityToken: original.IdentityToken},
		PaneID:  original.PaneID,
	}, held, nil
}

// Keep the original launch target as a receipt. Its open action can follow a
// proven migration to a live writer without starting or changing either visit.
func (manager *Manager) currentLaunchOpen(ctx context.Context, birth agentBirth) api.AgentLaunchReceipt {
	receipt := birth.Receipt
	if birth.selectedNativeCodex() && (receipt.State == "created" || receipt.State == "reattached") {
		open := receipt.Open
		if birth.ResumeThread == "" || open == nil || open.Kind != "terminal" || receipt.Target == nil || open.PaneID != receipt.Target.PaneID ||
			receipt.State == "created" && open.Generation != receipt.LaunchID || !manager.codexVisitOpen(ctx, *birth.Conversation, birth.ResumeThread, receipt.Target, open.Generation) {
			receipt.Target, receipt.Open = nil, nil
		}
		return receipt
	}
	old := receipt.Target
	if receipt.Interface != api.LaunchManaged || receipt.State != "created" && receipt.State != "reattached" ||
		old == nil || old.TmuxID == "" || birth.Conversation == nil || !birth.matchesConversation(*birth.Conversation) {
		return receipt
	}
	mapping, writer, err := manager.managedPredecessor(ctx, birth.Conversation.Thread)
	if err != nil || !birth.Conversation.MatchesAccount(mapping.Provider, mapping.Account) ||
		receipt.State == "created" && writer.Journal.LaunchID != receipt.LaunchID ||
		mapping.Session.TmuxID != old.TmuxID || mapping.Session.IdentityToken != old.IdentityToken || mapping.PaneID != old.PaneID {
		return receipt
	}
	if live, err := manager.detachedWriter(ctx, writer, writer.LaunchID); err == nil {
		receipt.Open = &api.SessionOpen{Kind: "managed", Target: live.Target}
	}
	return receipt
}
