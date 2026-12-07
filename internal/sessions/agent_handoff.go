package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

var ErrSwitchRefused = errors.New("provider switch refused")

type conversationHandoff struct {
	ID                string                 `json:"id"`
	Previous          string                 `json:"previous,omitempty"`
	Digest            string                 `json:"digest"`
	Environment       string                 `json:"environment"`
	Phase             string                 `json:"phase"`
	Reason            string                 `json:"reason,omitempty"`
	Source            ConversationDescriptor `json:"source"`
	Destination       ConversationDescriptor `json:"destination"`
	Request           api.AgentSwitchRequest `json:"request"`
	Owner             agentWriter            `json:"owner"`
	Directories       []string               `json:"directories,omitempty"`
	SourceGroup       string                 `json:"sourceGroup,omitempty"`
	SourceEditorID    string                 `json:"sourceEditorId,omitempty"`
	CheckoutCleanup   string                 `json:"checkoutCleanup,omitempty"`
	InitiatingRoot    string                 `json:"initiatingRoot,omitempty"`
	Model             *string                `json:"model,omitempty"`
	Effort            *string                `json:"effort,omitempty"`
	SourceDirectories []string               `json:"sourceDirectories,omitempty"`
	Target            *api.Target            `json:"target,omitempty"`
}

func (m *Manager) handoffDirectory() string {
	return managedworker.ResultDirectory(filepath.Dir(m.recovery.path))
}

func (m *Manager) AppHistory(ctx context.Context, q api.AppHistoryRequest) (api.ThreadReferencePage, error) {
	var out api.ThreadReferencePage
	if !api.ValidUUID(q.Thread) || (q.Item != "" && !api.ValidUUID(q.Item)) || len(q.After) > 4096 {
		return out, ErrRetainedUnavailable
	}
	if scope := q.Selection; scope != nil {
		profile, ok := m.Profile(agentruntime.ProfileKey(scope.Profile))
		if !ok || !api.ValidSHA256(scope.Account) || !validWorkspacePath(scope.CWD) {
			return out, ErrRetainedUnavailable
		}
		args := []string{"--saved-page", "--cwd", scope.CWD, "--thread", q.Thread, "--after", q.After}
		if q.Item != "" {
			args = append(args, "--item", q.Item)
		}
		if link := q.LinkedFile; link != nil {
			if q.Item == "" || q.After != "" || !link.Valid() {
				return out, ErrRetainedUnavailable
			}
			args = append(args, "--link-index", strconv.Itoa(link.LinkIndex))
		}
		if err := m.retainedCommand(ctx, profile, "", scope.Account, args, &out); err != nil ||
			out.Messages == nil || out.Thread.EnvironmentID != m.recovery.machine.String() || out.Thread.ThreadID != q.Thread ||
			out.Source != "app" && out.Source != "native" {
			return api.ThreadReferencePage{}, ErrRetainedUnavailable
		}
		return out, nil
	}
	if _, err := m.describeConversation(ctx, q.Thread, true); err != nil {
		return out, err
	}
	history := map[string]any{"thread": q.Thread, "item": q.Item, "after": q.After}
	if link := q.LinkedFile; link != nil {
		if q.Item == "" || q.After != "" || !link.Valid() {
			return out, ErrRetainedUnavailable
		}
		history["linkIndex"] = link.LinkIndex // Resolve this entry in the original host-owned item.
	}
	data, err := json.Marshal(map[string]any{"environment": m.recovery.machine.String(), "history": history})
	if err != nil || m.readConversationCatalog(ctx, data, &out) != nil || out.Source != "app" || out.Messages == nil {
		return api.ThreadReferencePage{}, ErrRetainedUnavailable
	}
	return out, nil
}

func (m *Manager) handoffByID(id string) (conversationHandoff, error) {
	var h conversationHandoff
	if !api.ValidUUID(id) {
		return h, ErrRetainedUnavailable
	}
	data, err := privatefile.Read(filepath.Join(m.handoffDirectory(), "handoff-"+id+".json"), api.WorktreeContinuationWireLimit)
	if err != nil {
		return h, err
	}
	if json.Unmarshal(data, &h) != nil || h.ID != id || !api.ValidUUID(h.Source.Thread) || h.Destination.Thread != h.Source.Thread || h.Environment != m.recovery.machine.String() {
		return conversationHandoff{}, ErrRetainedUnavailable
	}
	return h, nil
}

func (m *Manager) threadHandoff(thread string) (conversationHandoff, error) {
	if !api.ValidUUID(thread) {
		return conversationHandoff{}, os.ErrNotExist
	}
	buf, err := privatefile.Read(filepath.Join(m.handoffDirectory(), "conversation-"+thread+".handoff"), 37)
	if err != nil {
		return conversationHandoff{}, err
	}
	h, err := m.handoffByID(strings.TrimSpace(string(buf)))
	if err == nil && h.Source.Thread != thread {
		return conversationHandoff{}, ErrRetainedUnavailable
	}
	return h, err
}

func (m *Manager) saveHandoff(h conversationHandoff) error {
	data, err := json.Marshal(h)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(filepath.Join(m.handoffDirectory(), "handoff-"+h.ID+".json"), data)
}

func (h conversationHandoff) receipt() api.AgentSwitchReceipt {
	state := "unknown"
	switch h.Phase {
	case "committed":
		state = "created"
	case "blocked", "failed":
		state = "refused"
	}
	var cwd, continuation string
	if move := h.Request.Worktree; move != nil {
		if h.Phase == "committed" {
			cwd = h.Destination.CWD
		}
		if move.ContinuationPrompt != nil {
			continuation = localLaunchID("worktree-continuation", h.ID)
		}
	}
	return api.AgentSwitchReceipt{Workspace: cwd, ContinuationID: continuation, ID: h.ID, Thread: h.Source.Thread, State: state, Phase: h.Phase, Reason: h.Reason, Target: h.Target, Request: h.Request}
}

func (m *Manager) previousProviderVisit(ctx context.Context, destination ConversationDescriptor) (string, error) {
	data, err := json.Marshal(map[string]any{"environment": m.recovery.machine.String(), "visit": destination})
	if err != nil {
		return "", err
	}
	var out struct{ Native string }
	if m.readConversationCatalog(ctx, data, &out) != nil || (out.Native != "" && !api.ValidUUID(out.Native)) {
		return "", ErrRetainedUnavailable
	}
	return out.Native, nil
}

func (m *Manager) reserveHandoff(ctx context.Context, id string, request api.AgentSwitchRequest, initiatingRoot string) (conversationHandoff, error) {
	from := request.From
	h := conversationHandoff{ID: id, Environment: m.recovery.machine.String(), Request: request, Phase: "closing"}
	if request.SessionProtocol != api.ManagedSessionProtocol || from.Session.Machine != h.Environment || !ValidSessionRef(from.Session) ||
		!tmux.ValidID(from.PaneID, '%') || !api.ValidPeerForeground(from.Foreground) || !api.ValidUUID(from.Thread) ||
		!api.ValidUUID(request.Epoch) || !api.ValidSHA256(from.Account) || !api.ValidUUID(id) || request.Profile == "" {
		return h, errors.New("invalid provider switch")
	}
	if move := request.Worktree; move != nil && (request.Profile != from.Profile || request.Model != nil || request.Effort != nil ||
		!validLaunchOption(move.Branch, 255) || move.BaseRef != "" && !validLaunchOption(move.BaseRef, 255)) {
		return h, errors.New("invalid in-project worktree move")
	}
	if move := request.Worktree; move != nil && move.ContinuationPrompt != nil {
		prompt := api.TrimWorktreeContinuation(*move.ContinuationPrompt)
		if !api.ValidWorktreeContinuation(prompt) {
			return h, errors.New("invalid worktree continuation prompt")
		}
		normalized := *move
		normalized.ContinuationPrompt = &prompt
		request.Worktree, h.Request.Worktree = &normalized, &normalized
	}
	body, _ := json.Marshal(request)
	h.Digest = fmt.Sprintf("%x", sha256.Sum256(body))
	stored, err := m.handoffByID(id)
	if err == nil {
		if h.Digest != stored.Digest {
			return h, ErrAgentLaunchConflict
		}
		if stored.Phase == "closing" {
			current, err := m.threadHandoff(from.Thread)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return h, err
			}
			if current.ID != stored.ID {
				// The process may have exited between storing this immutable
				// intent and installing its app pointer, before any native call.
				if current.ID != stored.Previous {
					return h, ErrConversationTransition
				}
				status, err := managedworker.Call(ctx, stored.Owner.Socket, managedworker.Request{Op: "session-protocol"})
				if err != nil || status.Thread != from.Thread || status.Epoch != request.Epoch || status.Workspace != stored.Source.CWD {
					return h, ErrConversationTransition
				}
				if err = privatefile.WriteFile(filepath.Join(m.handoffDirectory(), "conversation-"+from.Thread+".handoff"), []byte(id+"\n")); err != nil {
					return h, err
				}
			}
		}
		return stored, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return h, err
	}
	if _, err := m.readBirth(id); !errors.Is(err, os.ErrNotExist) {
		return h, ErrAgentLaunchConflict
	}
	h.Source, err = m.CurrentConversation(ctx, from.Thread)
	if err != nil || h.Source.Profile != from.Profile || h.Source.Provider != from.Foreground.Provider || h.Source.Account != from.Account {
		return h, errors.New("the selected source conversation changed")
	}
	profile, found := m.Profile(agentruntime.ProfileKey(request.Profile))
	if !found || profile.Provider == "" {
		return h, ErrRetainedUnavailable
	}
	account, err := agentruntime.AccountScope(profile)
	if err != nil {
		return h, err
	}
	if request.ExpectedAccount != "" && request.ExpectedAccount != account {
		return h, errors.New("the selected destination account changed")
	}
	h.Destination = ConversationDescriptor{Thread: from.Thread, Provider: profile.Provider.String(), Profile: request.Profile, Account: account, CWD: h.Source.CWD}
	if request.Worktree == nil {
		h.Destination.Native, err = m.previousProviderVisit(ctx, h.Destination)
		if err != nil {
			return h, err
		}
	} else if h.Destination.Account != from.Account {
		return h, errors.New("the selected worktree account changed")
	}
	selection := api.AgentLaunchRequest{LaunchProtocol: api.AgentLaunchProtocol, Interface: api.LaunchManaged, SessionProtocol: api.ManagedSessionProtocol, Profile: request.Profile, CWD: h.Source.CWD, Model: request.Model, Effort: request.Effort}
	dest := api.AgentConversation{Provider: h.Destination.Provider, Account: account, Thread: from.Thread}
	if h.Destination.Native != "" {
		selection.Conversation = &dest
		if !dest.MatchesAccount(h.Source.Provider, h.Source.Account) {
			selection.ExpectedAccount = h.Destination.Account
			if err = m.checkRetainedSelection(ctx, profile, h.Source.CWD, selection); err != nil {
				return h, err
			}
		}
	}
	if _, err = m.launchCommand(ctx, profile, h.Source.CWD, selection, ""); err != nil {
		return h, err
	}
	h.Owner, err = m.claimConversation(ctx, id, api.AgentConversation{Provider: h.Source.Provider, Account: h.Source.Account, Thread: from.Thread}, &from, nil, "")
	if err != nil {
		return h, err
	}
	status, err := managedworker.Call(ctx, h.Owner.Socket, managedworker.Request{Op: "session-protocol"})
	if err != nil || status.Thread != from.Thread || status.Epoch != request.Epoch || status.Workspace != h.Source.CWD {
		return h, errors.New("the selected source visit changed")
	}
	if request.Worktree != nil {
		controls, err := managedworker.Call(ctx, h.Owner.Socket, managedworker.Request{Op: "review-controls"})
		if err != nil || controls.Thread != from.Thread || controls.Epoch != request.Epoch || controls.Workspace != h.Source.CWD || (controls.State != "idle" && (initiatingRoot == "" || controls.CurrentRoot != initiatingRoot)) {
			return h, errors.New("finish the current turn before moving this conversation")
		}
		if controls.Editor == nil || !api.ValidUUID(controls.Editor.ID) {
			return h, errors.New("the source editor changed")
		}
		session, err := m.ResolveTerminal(ctx, TerminalTarget{TmuxID: h.Owner.Target.TmuxID, IdentityToken: h.Owner.Target.IdentityToken, PaneID: h.Owner.Target.PaneID, Root: h.Owner.Target.Root})
		if err != nil {
			return h, err
		}
		h.SourceGroup, h.SourceEditorID = session.Group.String(), controls.Editor.ID
		h.InitiatingRoot, h.SourceDirectories = initiatingRoot, controls.AdditionalDirectories
		if controls.Model != "" {
			h.Model = &controls.Model
		}
		if controls.Effort != "" {
			h.Effort = &controls.Effort
		}
	}
	if !dest.MatchesAccount(h.Source.Provider, h.Source.Account) {
		if holder, e := m.liveConversation(ctx, dest, nil, ""); e != nil || holder != nil {
			return h, errors.New("the destination has a conflicting writer")
		}
	}
	previous, err := m.threadHandoff(from.Thread)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return h, err
	}
	h.Previous = previous.ID
	if err = m.saveHandoff(h); err != nil {
		return h, err
	}
	err = privatefile.WriteFile(filepath.Join(m.handoffDirectory(), "conversation-"+from.Thread+".handoff"), []byte(id+"\n"))
	return h, err
}

func (m *Manager) releaseHandoff(ctx context.Context, h *conversationHandoff) error {
	active, err := m.threadHandoff(h.Source.Thread)
	if err != nil || active.ID != h.ID {
		return ErrConversationTransition
	}
	var receipt struct {
		ID, Thread, Epoch, State string
		ResumeNative             *bool
	}
	marker := filepath.Join(m.handoffDirectory(), "handoff-stop-"+h.ID+".json")
	buf, err := privatefile.Read(marker, 4096)
	if errors.Is(err, os.ErrNotExist) {
		reply, e := managedworker.Call(ctx, h.Owner.Socket, managedworker.Request{Op: "session-handoff-stop", SessionProtocol: api.ManagedSessionProtocol, ID: h.ID, Thread: h.Source.Thread, Epoch: h.Request.Epoch})
		if e == nil && reply.State == "blocked" {
			h.Phase, h.Reason = "blocked", reply.Reason
			return m.saveHandoff(*h)
		}
		buf, err = privatefile.Read(marker, 4096)
	}
	if err != nil || json.Unmarshal(buf, &receipt) != nil || receipt.ID != h.ID || receipt.Thread != h.Source.Thread || receipt.Epoch != h.Request.Epoch || receipt.State != "stopping" {
		h.Reason = "waiting for the original session to confirm its stop"
		return m.saveHandoff(*h)
	}
	boot, err := process.BootIdentity()
	if err != nil {
		return err
	}
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if !m.waitForWriterExit(wait, h.Owner, boot) {
		h.Reason = "waiting for the original writer to exit"
		return m.saveHandoff(*h)
	}
	if h.Request.Worktree != nil {
		if receipt.ResumeNative == nil {
			return errors.New("the source native resume binding is unconfirmed")
		}
		if *receipt.ResumeNative {
			h.Destination.Native = h.Source.Native
		}
	}
	h.Phase, h.Reason = "released", ""
	return m.saveHandoff(*h)
}

// TransferredDraft verifies that this exact prior writer released the same app
// conversation now held by the receiver. It grants no access to another app.
func (m *Manager) TransferredDraft(ctx context.Context, source api.ReviewTarget, epoch, socket string, destination api.ReviewTarget) bool {
	if source.Thread != destination.Thread || source.Session.Machine != destination.Session.Machine ||
		source.Session.Machine != m.recovery.machine.String() || !api.ValidUUID(epoch) {
		return false
	}
	current, err := m.CurrentConversation(ctx, destination.Thread)
	if err != nil || current.Profile != destination.Profile || current.Provider != destination.Foreground.Provider ||
		current.Account != destination.Account {
		return false
	}
	paths, err := os.ReadDir(m.handoffDirectory())
	if err != nil {
		return false
	}
	for _, path := range paths {
		name := path.Name()
		if !strings.HasPrefix(name, "handoff-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(strings.TrimPrefix(name, "handoff-"), ".json")
		if !api.ValidUUID(id) {
			continue
		}
		record, err := m.handoffByID(id)
		if err == nil && record.Phase == "committed" && record.Source.Thread == destination.Thread &&
			record.Request.From == source && record.Request.Epoch == epoch && record.Owner.Socket == socket {
			return true
		}
	}
	return false
}

// SwitchAgent has one irreversible boundary: the previous generation releases its writer
// before the normal launch can start the successor. Repeating the same id may advance a
// proved release; the ordinary birth record owns all ambiguous dispatches.
func (m *Manager) SwitchAgent(ctx context.Context, id string, request api.AgentSwitchRequest) (api.AgentSwitchReceipt, error) {
	return m.SwitchFromTurn(ctx, id, request, "")
}

// initiatingRoot comes only from a live worker's confirmed native tool call.
func (m *Manager) SwitchFromTurn(ctx context.Context, id string, request api.AgentSwitchRequest, initiatingRoot string) (api.AgentSwitchReceipt, error) {
	if err := m.acquire(ctx); err != nil {
		return api.AgentSwitchReceipt{}, err
	}
	h, err := m.reserveHandoff(ctx, id, request, initiatingRoot)
	if err != nil && ctx.Err() == nil && !errors.Is(err, ErrAgentLaunchConflict) {
		// No native stop or launch can precede the durable intent.
		if _, observed := m.handoffByID(id); errors.Is(observed, os.ErrNotExist) {
			err = fmt.Errorf("%w: %v", ErrSwitchRefused, err)
		}
	}
	if err == nil && h.Phase == "closing" && h.Request.Worktree != nil && h.Destination.CWD == h.Source.CWD {
		err = m.prepareWorktreeHandoff(ctx, &h)
	}
	if err == nil && h.Phase == "closing" && h.Request.Worktree != nil && h.Request.Worktree.ContinuationPrompt != nil {
		err = privatefile.WriteFile(filepath.Join(m.handoffDirectory(), "worktree-continuations", id+".json"), []byte("{}\n"))
	}
	if err == nil && h.Phase == "closing" {
		err = m.releaseHandoff(ctx, &h)
	}
	m.release()
	if err != nil {
		return api.AgentSwitchReceipt{}, err
	}
	if h.Phase == "released" {
		launch := api.AgentLaunchRequest{LaunchProtocol: api.AgentLaunchProtocol, Interface: api.LaunchManaged, SessionProtocol: api.ManagedSessionProtocol, Profile: h.Destination.Profile, CWD: h.Destination.CWD, Model: request.Model, Effort: request.Effort, ExpectedAccount: h.Destination.Account}
		if request.Worktree != nil {
			launch.Model, launch.Effort = h.Model, h.Effort
		}
		label, err := group.Parse(h.SourceGroup)
		if err != nil {
			return h.receipt(), err
		}
		birth, err := m.launchAgent(ctx, id, launch, label, "", "", nil, "", "", &h, false)
		if errors.Is(err, ErrAgentLaunchConflict) {
			// A different birth digest after release is not proof the receiver
			// never started. Preserve the handoff and its original launch id.
			return h.receipt(), fmt.Errorf("%w: receiving launch identity changed", ErrConversationTransition)
		}
		if err != nil {
			return h.receipt(), err
		}
		if h.Phase == "released" && birth.State == "refused" {
			// A pre-dispatch refusal may happen before the birth's prepare hook.
			if err := m.acquire(ctx); err != nil {
				return h.receipt(), err
			}
			stored, err := m.handoffByID(id)
			if err == nil && stored.Phase == "released" {
				stored.Phase, stored.Reason = "failed", "previous provider stopped; "+birth.Reason
				err = m.saveHandoff(stored)
			}
			m.release()
			if err != nil {
				return h.receipt(), err
			}
		}
	}
	return m.ObserveSwitch(ctx, id)
}

func (m *Manager) createProviderWindow(ctx context.Context, from api.ReviewTarget, cwd string, profile agentruntime.ProfileKey, worker *workerLaunch, confirmed *tmux.ServerIdentity) (*api.Target, error) {
	server, err := parseLifetime(from.Session.TmuxID, from.Session.IdentityToken)
	if err != nil {
		return nil, err
	}
	if err := m.RequireServer(ctx, server); err != nil {
		return nil, err
	}
	client := m.tmux.WithShell(m.settings.Load().shellPath)
	terminal, err := m.agentTerminalCommand(client, cwd, profile, worker)
	if err != nil {
		return nil, err
	}
	source := tmux.PaneTarget{SessionID: from.Session.TmuxID, PaneID: from.PaneID, Server: server}
	pane, sent, err := client.CreateAgentWindow(ctx, cwd, source, string(profile), terminal)
	if !sent {
		if err != nil {
			return nil, err
		}
		return nil, sessionIdentityMismatch()
	}
	if !tmux.ValidID(pane, '%') {
		return nil, errors.Join(ErrCreateDispatchUnknown, err)
	}
	target := &api.Target{TmuxID: source.SessionID, IdentityToken: from.Session.IdentityToken, PaneID: pane}
	if err != nil {
		return target, err
	}
	*confirmed = server
	return target, nil
}

func (m *Manager) ObserveSwitch(ctx context.Context, id string) (api.AgentSwitchReceipt, error) {
	if err := m.acquire(ctx); err != nil {
		return api.AgentSwitchReceipt{}, err
	}
	defer m.release()
	h, err := m.handoffByID(id)
	if err != nil {
		return api.AgentSwitchReceipt{}, err
	}
	if h.Phase == "starting" {
		birth, err := m.readBirth(id)
		if err != nil {
			return h.receipt(), nil
		}
		end := m.observeBirth(ctx, birth)
		switch end.State {
		case "created":
			native, err := m.previousProviderVisit(ctx, h.Destination)
			if err != nil || native == "" {
				return h.receipt(), nil
			}
			h.Phase, h.Target, h.Destination.Native, h.Reason = "committed", end.Target, native, ""
		case "refused":
			h.Phase, h.Reason = "failed", "previous provider stopped; "+end.Reason
		default:
			return h.receipt(), nil
		}
		if err := m.saveHandoff(h); err != nil {
			return api.AgentSwitchReceipt{}, err
		}
	}
	if (h.Phase == "blocked" || h.Phase == "failed") && h.Request.Worktree != nil && h.Destination.CWD != h.Source.CWD && h.CheckoutCleanup == "" {
		cleanup, err := m.handoffCheckout(ctx, h, true)
		if err != nil {
			return api.AgentSwitchReceipt{}, err
		}
		switch cleanup.State {
		case "retained":
			h.Reason += "; checkout retained at " + h.Destination.CWD
		case "removed":
		default:
			return api.AgentSwitchReceipt{}, errors.New("unconfirmed worktree cleanup")
		}
		h.CheckoutCleanup = cleanup.State
		if err := m.saveHandoff(h); err != nil {
			return api.AgentSwitchReceipt{}, err
		}
	}
	return h.receipt(), nil
}
