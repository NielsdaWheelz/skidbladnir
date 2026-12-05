package sessions

import (
	"context"
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	tmuxclient "github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// The terminal target sentinels are tmux's own; consumers keep these names.
var (
	ErrTerminalTargetChanged        = tmuxclient.ErrTargetChanged
	ErrTerminalUnavailable          = tmuxclient.ErrUnavailable
	ErrTerminalWriteUnknown         = tmuxclient.ErrWriteUnknown
	ErrSessionDeleteUnknown         = errors.New("session deletion is unknown")
	ErrManagedCloseUnconfirmed      = errors.New("could not confirm the native stop. the terminal remains open; inspect current work before closing again.")
	ErrManagedWriterExitUnconfirmed = errors.New("the terminal closed, but the local agent has not confirmed exit. check the saved conversation before reopening.")
	ErrManagedCloseBlocked          = errors.New("the agent could not confirm it stopped. inspect current work, then close the session.")
)

type TerminalTarget struct {
	TmuxID        string `json:"-"`
	IdentityToken string `json:"identityToken"`
	PaneID        string `json:"paneId"`
}

// Called only after resolution has accepted this exact lifetime token.
func (target TerminalTarget) paneTarget() tmuxclient.PaneTarget {
	server, _ := parseLifetime(target.TmuxID, target.IdentityToken)
	return tmuxclient.PaneTarget{SessionID: target.TmuxID, PaneID: target.PaneID, Server: server}
}

// Terminal observations/effects require no manager mutex: immutable configuration
// is read here, and tmux synchronously guards each effect against external clients.
func (manager *Manager) ResolveTerminal(ctx context.Context, target TerminalTarget) (Session, error) {
	if ctx.Err() != nil {
		return Session{}, ErrTerminalUnavailable
	}
	server, row, err := manager.resolve(ctx, target.TmuxID, target.IdentityToken)
	if err != nil {
		var sessionErr *Error
		if errors.As(err, &sessionErr) {
			return Session{}, err
		}
		return Session{}, ErrTerminalUnavailable
	}
	if row.PaneID != target.PaneID {
		return Session{}, ErrTerminalTargetChanged
	}
	raw, err := manager.tmux.ReadRawPanes(ctx, server)
	if err != nil {
		return Session{}, ErrTerminalUnavailable
	}
	session := enrichOwnedSession(server, row, manager.settings.Load(), raw[row.ID])
	err = manager.RequireServer(ctx, server)
	// An expired ctx fails the identity read and degrades enrichment without
	// saying anything about the target, so it outranks the read's failure.
	if ctx.Err() != nil {
		return Session{}, ErrTerminalUnavailable
	}
	if err != nil {
		return Session{}, ErrTerminalTargetChanged
	}
	return session, nil
}

// ReadTerminal captures plain text between two resolutions of the same foreground.
// The opening observation owns the labels and capabilities of the captured bytes.
func (manager *Manager) ReadTerminal(ctx context.Context, target TerminalTarget, maxBytes int) (Session, api.ReadResult, error) {
	before, err := manager.ResolveTerminal(ctx, target)
	if err == nil && before.ForegroundFailed() {
		err = ErrTerminalUnavailable
	}
	if err != nil {
		return Session{}, api.ReadResult{}, err
	}
	var capture tmuxclient.Capture
	if owner := before.activeRawOwner; owner != nil {
		capture, err = manager.tmux.CaptureRawPane(ctx, *owner, maxBytes)
	} else {
		capture, err = manager.tmux.CapturePane(ctx, target.paneTarget(), maxBytes)
	}
	if err != nil {
		return Session{}, api.ReadResult{}, err
	}
	after, err := manager.ResolveTerminal(ctx, target)
	if err == nil && (after.ForegroundFailed() || !sameForeground(before, after)) {
		err = ErrTerminalUnavailable
	}
	if err != nil {
		return Session{}, api.ReadResult{}, err
	}
	scope := "terminal_history"
	if capture.Alternate {
		scope = "visible"
	}
	return before, api.ReadResult{Text: capture.Text, Source: "terminal", Scope: scope, Truncated: capture.Truncated}, nil
}

// Text and keys address the captured inner terminal generation. A visible
// process in an external pane is observable but grants no input authority.
func (manager *Manager) SendTerminal(ctx context.Context, target TerminalTarget, text string) error {
	owner, err := manager.writableTerminal(ctx, target)
	if err != nil {
		return err
	}
	return manager.tmux.RunShellCommand(ctx, *owner, text, func() error {
		current, err := manager.writableTerminal(ctx, target)
		if err == nil && (current.InnerServer != owner.InnerServer || current.Generation != owner.Generation) {
			return ErrTerminalTargetChanged
		}
		return err
	})
}

func (manager *Manager) TerminalKeys(ctx context.Context, target TerminalTarget, keys []string) error {
	owner, err := manager.writableTerminal(ctx, target)
	if err != nil {
		return err
	}
	return manager.tmux.RawKeys(ctx, *owner, keys)
}

func (manager *Manager) writableTerminal(ctx context.Context, target TerminalTarget) (*tmuxclient.RawOwner, error) {
	session, err := manager.ResolveTerminal(ctx, target)
	if err != nil {
		return nil, err
	}
	if session.Agent != nil && session.Agent.WorkerSocket != "" {
		return nil, managedworker.ErrSessionProtocol
	}
	if session.activeRawOwner == nil || session.ForegroundFailed() {
		return nil, ErrTerminalUnavailable
	}
	return session.activeRawOwner, nil
}

// Recheck before reserving close and again before the irreversible effect.
func (manager *Manager) requireCloseSurface(ctx context.Context, id, token string) error {
	server, row, err := manager.resolve(ctx, id, token)
	if err != nil {
		return err
	}
	raw, err := manager.tmux.ReadRawPanes(ctx, server)
	if err != nil {
		return err
	}
	current := enrichOwnedSession(server, row, manager.settings.Load(), raw[id])
	if current.Open().Kind == "external" {
		return newSessionError(ErrorLaunchOptionsInvalid, "external terminal is observation only")
	}
	return nil
}

func sameForeground(left, right Session) bool {
	l, r := left.activeRawOwner, right.activeRawOwner
	if (l == nil) != (r == nil) || l != nil && (l.Generation != r.Generation || l.InnerServer != r.InnerServer) {
		return false
	}
	if left.foreground == nil || right.foreground == nil {
		return left.foreground == nil && right.foreground == nil
	}
	return *left.foreground == *right.foreground
}

func (manager *Manager) Profile(key agentruntime.ProfileKey) (agentruntime.Profile, bool) {
	profile, found := manager.settings.Load().byKey[key]
	return profile, found
}
