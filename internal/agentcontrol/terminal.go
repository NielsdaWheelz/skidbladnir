package agentcontrol

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	tmuxclient "github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

type TerminalInputBlockedError struct{ Reason string }

func (err *TerminalInputBlockedError) Error() string { return "terminal input blocked: " + err.Reason }

func (service *Service) TerminalSend(ctx context.Context, target sessions.TerminalTarget, text, initialProfile, workspace string, expected api.PeerForeground) (api.WriteResult, error) {
	session, err := service.sessions.ResolveTerminal(ctx, target)
	if err != nil {
		return api.WriteResult{}, err
	}
	a := session.Agent
	if workspace != "" && session.CWD != workspace || !matchesNativeForeground(a, expected) || a.Profile == "" || (a.Provider != agentruntime.ProviderCodex && a.Provider != agentruntime.ProviderClaude) {
		return api.WriteResult{}, sessions.ErrTerminalTargetChanged
	}
	selected := service.claudeTarget(ctx, session)
	var roster []claudeEntry
	if selected.thread != "" {
		// Admission requires a query started after this send observed its target.
		roster = readClaudeList(ctx, selected.profile)
	}
	read, frame, err := service.readNativeFrame(ctx, session, selected, roster, false)
	if err != nil {
		return api.WriteResult{}, err
	}
	switch {
	case read.interaction != api.InteractionNone && read.interaction != api.InteractionUnknown:
		return api.WriteResult{}, &TerminalInputBlockedError{"dialog"}
	case read.composer == composerDraft:
		return api.WriteResult{}, &TerminalInputBlockedError{"draft"}
	case read.composer != composerEmpty || read.interaction != api.InteractionNone || read.activity != api.ActivityIdle && read.activity != api.ActivityWorking:
		return api.WriteResult{}, &TerminalInputBlockedError{"unknown"}
	case initialProfile != "" && (string(a.Profile) != initialProfile || read.activity != api.ActivityIdle || read.notice != ""):
		return api.WriteResult{}, &TerminalInputBlockedError{"initial_not_ready"}
	}
	return terminalWriteResult(service.sessions.SendToNativeComposer(ctx, target, text, workspace, session, frame, selected.thread))
}

var ErrReplyUnavailable = errors.New("reply address is unavailable")

// TerminalAddress names the verified foreground of an exact pane.
func (service *Service) TerminalAddress(ctx context.Context, machine string, target sessions.TerminalTarget, expected *api.PeerForeground) (api.PeerAddress, error) {
	session, err := service.sessions.ResolveTerminal(ctx, target)
	if err != nil {
		return api.PeerAddress{}, err
	}
	return addressOf(machine, session, expected)
}

// ManagedAddress binds the stable app thread to its current kernel-proven writer.
func (service *Service) ManagedAddress(ctx context.Context, machine, thread string, expected *api.PeerForeground) (api.PeerAddress, error) {
	session, err := service.sessions.ResolveManaged(ctx, thread)
	if err != nil {
		return api.PeerAddress{}, ErrReplyUnavailable
	}
	return addressOf(machine, session, expected)
}

func addressOf(machine string, session sessions.Session, expected *api.PeerForeground) (api.PeerAddress, error) {
	if session.Agent == nil || session.Connection != nil || session.Agent.Profile == "" || session.ConversationID == "" && session.Agent.Provider == agentruntime.ProviderAntigravity {
		return api.PeerAddress{}, ErrReplyUnavailable
	}
	agent := session.Agent
	if expected != nil && (expected.Provider != agent.Provider.String() || expected.PID != int64(agent.PID) || expected.StartIdentity != string(agent.StartIdentity)) {
		return api.PeerAddress{}, ErrReplyUnavailable
	}
	return api.PeerAddress{Sender: session.TmuxName, Digest: peerDigest(machine, session)}, nil
}

func peerDigest(machine string, session sessions.Session) string {
	agent := session.Agent
	target := []string{"skid-peer-reply-v1", machine, session.IdentityToken, session.ActivePaneID}
	if session.ConversationID != "" {
		target = []string{"skid-conversation-reply-v1", machine, session.ConversationID}
	}
	encoded, _ := json.Marshal(append(target, agent.Provider.String(), strconv.FormatInt(int64(agent.PID), 10), string(agent.StartIdentity)))
	digest := sha256.Sum256(encoded)
	return base64.RawURLEncoding.EncodeToString(digest[:12])
}

func (service *Service) Text(ctx context.Context, target sessions.TerminalTarget, text string) (api.WriteResult, error) {
	return terminalWriteResult(service.sessions.SendTerminal(ctx, target, text))
}

func (service *Service) StopNative(ctx context.Context, target sessions.TerminalTarget, expected *api.PeerForeground) (api.WriteResult, error) {
	if expected != nil && expected.Provider == agentruntime.ProviderAntigravity.String() {
		return api.WriteResult{}, &TerminalInputBlockedError{"target_unverified"}
	}
	session, err := service.sessions.ResolveTerminal(ctx, target)
	if err != nil {
		return api.WriteResult{}, err
	}
	a := session.Agent
	if a != nil && a.Provider == agentruntime.ProviderAntigravity {
		return api.WriteResult{}, &TerminalInputBlockedError{"target_unverified"}
	}
	if expected == nil && a != nil || expected != nil && !matchesNativeForeground(a, *expected) {
		return api.WriteResult{}, sessions.ErrTerminalTargetChanged
	}
	key := "ctrl-c"
	if a != nil && a.Provider == agentruntime.ProviderCodex {
		key = "escape"
	}
	return terminalWriteResult(service.sessions.KeysToObserved(ctx, target, []string{key}, &session))
}

func matchesNativeForeground(a *agentruntime.Agent, expected api.PeerForeground) bool {
	return a != nil && a.WorkerSocket == "" && a.Provider.String() == expected.Provider &&
		int64(a.PID) == expected.PID && string(a.StartIdentity) == expected.StartIdentity
}

func (service *Service) Keys(ctx context.Context, target sessions.TerminalTarget, keys []string) (api.WriteResult, error) {
	return terminalWriteResult(service.sessions.TerminalKeys(ctx, target, keys))
}

func terminalWriteResult(err error) (api.WriteResult, error) {
	if err == nil {
		return api.WriteResult{Method: "terminal", Outcome: "written"}, nil
	}
	if errors.Is(err, sessions.ErrTerminalWriteUnknown) {
		return api.WriteResult{Method: "terminal", Outcome: "unknown"}, nil
	}
	if errors.Is(err, tmuxclient.ErrInputInvalid) {
		return api.WriteResult{}, ErrInvalidInput
	}
	return api.WriteResult{}, err
}
