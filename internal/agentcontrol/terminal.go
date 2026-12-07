package agentcontrol

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	tmuxclient "github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

var ErrReplyUnavailable = errors.New("reply address is unavailable")

// TerminalAddress names the managed foreground of an exact pane.
func (service *Service) TerminalAddress(ctx context.Context, machine string, target sessions.TerminalTarget, expected *api.PeerForeground) (api.PeerAddress, error) {
	session, err := service.sessions.ResolveTerminal(ctx, target)
	if err != nil {
		return api.PeerAddress{}, err
	}
	if session.Agent == nil || session.Agent.WorkerSocket == "" {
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
	encoded, _ := json.Marshal([]string{"skid-peer-reply-v1", machine, session.IdentityToken, session.ActivePaneID,
		agent.Provider.String(), strconv.FormatInt(int64(agent.PID), 10), string(agent.StartIdentity)})
	digest := sha256.Sum256(encoded)
	return base64.RawURLEncoding.EncodeToString(digest[:12])
}

func (service *Service) Text(ctx context.Context, target sessions.TerminalTarget, text string) (api.WriteResult, error) {
	return terminalWriteResult(service.sessions.SendTerminal(ctx, target, text))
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
