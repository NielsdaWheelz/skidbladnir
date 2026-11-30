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

// TerminalInputBlockedError refuses a guarded send before anything is written.
// Reason is dialog, draft, initial_not_ready or unknown.
type TerminalInputBlockedError struct{ Reason string }

var (
	ErrReplyUnavailable = errors.New("reply address is unavailable")
	ErrReplyAmbiguous   = errors.New("reply address is ambiguous")
)

func (err *TerminalInputBlockedError) Error() string { return "terminal input blocked: " + err.Reason }

// TerminalRead captures at most limit bytes of terminal text: the retained
// history, or the visible screen of an alternate-screen program.
func (service *Service) TerminalRead(ctx context.Context, target sessions.TerminalTarget, limit int) (api.ReadResult, error) {
	capture, err := service.sessions.CaptureTerminal(ctx, target, limit)
	if err != nil {
		return api.ReadResult{}, err
	}
	scope := "terminal_history"
	if capture.Alternate {
		scope = "visible"
	}
	return api.ReadResult{Text: capture.Text, Source: "terminal", Scope: scope, Truncated: capture.Truncated}, nil
}

// TerminalSend pastes only into a freshly recognized local provider's empty
// ordinary composer: activity working or idle, interaction none. Initial sends
// also require the requested profile, idle activity and no notice. It resolves
// target, observes it once, and refuses before writing: a request interaction
// is a dialog, a composer holding input a draft, anything else unknown. An
// unavailable observation is ErrTerminalUnavailable. An unknown initialProfile
// is ErrInvalidInput, before resolution.
func (service *Service) TerminalSend(ctx context.Context, target sessions.TerminalTarget, text string, initialProfile agentruntime.ProfileKey) (api.WriteResult, error) {
	if initialProfile != "" {
		if _, found := service.sessions.Profile(initialProfile); !found {
			return api.WriteResult{}, ErrInvalidInput
		}
	}
	session, err := service.sessions.ResolveTerminal(ctx, target)
	if err != nil {
		return api.WriteResult{}, err
	}
	return service.send(ctx, session, target, text, initialProfile)
}

func (service *Service) send(ctx context.Context, session sessions.Session, target sessions.TerminalTarget, text string, initialProfile agentruntime.ProfileKey) (api.WriteResult, error) {
	if session.Agent != nil && session.Agent.WorkerSocket != "" {
		if initialProfile != "" {
			return api.WriteResult{}, &TerminalInputBlockedError{Reason: "initial_not_ready"}
		}
		return service.sendWorker(ctx, session, target, text)
	}
	read, err := service.sample(ctx, session)
	if err != nil {
		return api.WriteResult{}, err
	}
	// Only a classified screen has an empty composer, so past the composer
	// checks session.Agent is the recognized local provider, attributed only to
	// a profile of its own provider, whose exact foreground the paste requires.
	status := read.status
	switch {
	case status.Source == api.SourceUnavailable:
		return api.WriteResult{}, sessions.ErrTerminalUnavailable
	case status.Interaction.Request():
		return api.WriteResult{}, &TerminalInputBlockedError{Reason: "dialog"}
	case read.composer == composerDraft:
		return api.WriteResult{}, &TerminalInputBlockedError{Reason: "draft"}
	case (status.Activity != api.ActivityWorking && status.Activity != api.ActivityIdle) ||
		status.Interaction != api.InteractionNone || read.composer != composerEmpty:
		return api.WriteResult{}, &TerminalInputBlockedError{Reason: "unknown"}
	case initialProfile != "" && (session.Agent.Profile != initialProfile || status.Activity != api.ActivityIdle || status.Notice != api.NoticeNone):
		return api.WriteResult{}, &TerminalInputBlockedError{Reason: "initial_not_ready"}
	}
	return terminalWriteResult(service.sessions.SendTerminal(ctx, target, text, session.Agent))
}

// TerminalAddress issues a digest only for the named pane's freshly sampled
// provider. A stamped foreground also has to match the current launch.
func (service *Service) TerminalAddress(ctx context.Context, machine string, target sessions.TerminalTarget, expected *api.PeerForeground) (api.PeerAddress, error) {
	session, err := service.sessions.ResolveTerminal(ctx, target)
	if err != nil {
		return api.PeerAddress{}, err
	}
	if session.Agent == nil || session.Connection != nil {
		return api.PeerAddress{}, ErrReplyUnavailable
	}
	agent := session.Agent
	if expected != nil && (expected.Provider != agent.Provider.String() || expected.PID != int64(agent.PID) || expected.StartIdentity != string(agent.StartIdentity)) {
		return api.PeerAddress{}, ErrReplyUnavailable
	}
	return api.PeerAddress{Sender: session.TmuxName, Digest: peerDigest(machine, session)}, nil
}

// TerminalReply resolves a short address once on its owner. The same sampled
// foreground is then required at both the screen guard and the paste.
func (service *Service) TerminalReply(ctx context.Context, machine, digest, text string) (api.WriteResult, error) {
	inventory, err := service.sessions.List(ctx)
	if err != nil {
		return api.WriteResult{}, err
	}
	var matched *sessions.Session
	for _, session := range inventory.Sessions {
		if session.Agent == nil || session.Connection != nil || peerDigest(machine, session) != digest {
			continue
		}
		if matched != nil {
			return api.WriteResult{}, ErrReplyAmbiguous
		}
		matched = &session
	}
	if matched == nil {
		return api.WriteResult{}, ErrReplyUnavailable
	}
	target := sessions.TerminalTarget{TmuxID: matched.TmuxID, IdentityToken: matched.IdentityToken, PaneID: matched.ActivePaneID}
	return service.send(ctx, *matched, target, text, "")
}

func peerDigest(machine string, session sessions.Session) string {
	agent := session.Agent
	encoded, _ := json.Marshal([]string{"skid-peer-reply-v1", machine, session.IdentityToken, session.ActivePaneID,
		agent.Provider.String(), strconv.FormatInt(int64(agent.PID), 10), string(agent.StartIdentity)})
	digest := sha256.Sum256(encoded)
	return base64.RawURLEncoding.EncodeToString(digest[:12])
}

func (service *Service) Text(ctx context.Context, target sessions.TerminalTarget, text string) (api.WriteResult, error) {
	return terminalWriteResult(service.sessions.SendTerminal(ctx, target, text, nil))
}

func (service *Service) Keys(ctx context.Context, target sessions.TerminalTarget, keys []string) (api.WriteResult, error) {
	return terminalWriteResult(service.sessions.TerminalKeys(ctx, target, keys, nil))
}

func (service *Service) TerminalStop(ctx context.Context, target sessions.TerminalTarget) (api.WriteResult, error) {
	session, err := service.sessions.ResolveTerminal(ctx, target)
	if err != nil {
		return api.WriteResult{}, err
	}
	// Agent is nil for a shell or a remote connection, which take an unguarded ctrl-c.
	key := "ctrl-c"
	if session.Agent != nil && session.Agent.WorkerSocket == "" && session.Agent.Provider == agentruntime.ProviderCodex {
		key = "escape"
	}
	return terminalWriteResult(service.sessions.TerminalKeys(ctx, target, []string{key}, session.Agent))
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
