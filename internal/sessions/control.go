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
	ErrTerminalTargetChanged = tmuxclient.ErrTargetChanged
	ErrTerminalUnavailable   = tmuxclient.ErrUnavailable
	ErrTerminalWriteUnknown  = tmuxclient.ErrWriteUnknown
)

type TerminalTarget struct {
	TmuxID        string `json:"-"`
	IdentityToken string `json:"identityToken"`
	PaneID        string `json:"paneId"`
	Root          string `json:"root,omitempty"`
	Generation    string `json:"generation,omitempty"`
}

func TerminalTargetFrom(t api.Target) TerminalTarget {
	return TerminalTarget{Root: t.Root, TmuxID: t.TmuxID, PaneID: t.PaneID, IdentityToken: t.IdentityToken}
}

// Called only after resolution has accepted this exact lifetime token.
func (target TerminalTarget) paneTarget() tmuxclient.PaneTarget {
	server, _ := parseLifetime(target.TmuxID, target.IdentityToken)
	return tmuxclient.PaneTarget{Root: target.Root, SessionID: target.TmuxID, PaneID: target.PaneID, Server: server}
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
	if target.Generation != "" && (session.activeRawOwner == nil || session.activeRawOwner.Generation != target.Generation) {
		return Session{}, ErrTerminalTargetChanged
	}
	if target.Root != "" && session.directRoot != target.Root {
		return Session{}, ErrTerminalTargetChanged
	}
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
	return manager.readTerminal(ctx, maxBytes, func() (Session, tmuxclient.PaneTarget, error) {
		if target.Root == "" {
			session, err := manager.ResolveTerminal(ctx, target)
			return session, target.paneTarget(), err
		}
		server, row, err := manager.resolve(ctx, target.TmuxID, target.IdentityToken)
		if err != nil {
			return Session{}, tmuxclient.PaneTarget{}, err
		}
		return manager.observeImportedView(ctx, server, row, target)
	})
}

func (manager *Manager) ReadOwnedTerminal(ctx context.Context, binding api.OwnedBinding, maxBytes int) (Session, api.ReadResult, error) {
	var first *tmuxclient.RawTerminal
	return manager.readTerminal(ctx, maxBytes, func() (Session, tmuxclient.PaneTarget, error) {
		session, raw, err := manager.observeBoundRawTerminal(ctx, binding)
		if err == nil && first != nil && !first.SameBinding(*raw) {
			err = ErrTerminalTargetChanged
		}
		first = raw
		return session, tmuxclient.PaneTarget{}, err
	})
}

func (manager *Manager) readTerminal(ctx context.Context, maxBytes int, observe func() (Session, tmuxclient.PaneTarget, error)) (Session, api.ReadResult, error) {
	before, pane, err := observe()
	if err == nil && before.ActiveProcessFailed() {
		err = ErrTerminalUnavailable
	}
	if err != nil {
		return Session{}, api.ReadResult{}, err
	}
	var capture tmuxclient.Capture
	if owner := before.activeRawOwner; owner != nil {
		capture, err = manager.tmux.CaptureRawPane(ctx, *owner, maxBytes)
	} else {
		capture, err = manager.tmux.CapturePane(ctx, pane, maxBytes)
	}
	if err != nil {
		return Session{}, api.ReadResult{}, err
	}
	after, _, err := observe()
	if err == nil && (after.ActiveProcessFailed() || !sameForeground(before, after)) {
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

func (s Session) nativeTerminalTarget() TerminalTarget {
	target := TerminalTarget{TmuxID: s.TmuxID, IdentityToken: s.IdentityToken, PaneID: s.ActivePaneID, Root: s.directRoot}
	if s.activeRawOwner != nil {
		target.Generation = s.activeRawOwner.Generation
	}
	return target
}

// ConfirmNativeForeground closes the observation bracket around a provider or screen read.
func (manager *Manager) ConfirmNativeForeground(ctx context.Context, session Session) error {
	after, err := manager.ResolveTerminal(ctx, session.nativeTerminalTarget())
	if err != nil {
		return err
	}
	if !sameForeground(session, after) {
		return ErrTerminalTargetChanged
	}
	return nil
}

// ObserveNativeScreen captures the selected pane and verifies its foreground afterwards.
func (manager *Manager) ObserveNativeScreen(ctx context.Context, session Session) (tmuxclient.PaneObservation, error) {
	var frame tmuxclient.PaneObservation
	var err error
	if owner := session.activeRawOwner; owner != nil {
		frame, err = manager.tmux.ObserveRawPane(ctx, *owner)
	} else if session.directPID > 0 {
		pane := session.nativeTerminalTarget().paneTarget()
		pane.ProcessID = session.directPID
		frame, err = manager.tmux.ObservePane(ctx, pane)
	} else {
		return frame, ErrTerminalUnavailable
	}
	if err != nil {
		return frame, err
	}
	return frame, manager.ConfirmNativeForeground(ctx, session)
}

// WatchNativePanes reports hints. The selected runtime is read separately.
func (manager *Manager) WatchNativePanes(ctx context.Context, started, changed chan<- struct{}, report func(string)) {
	manager.tmux.WatchProgramStatus(ctx, started, changed, report)
}

// Owned input goes to the inner generation. Direct input goes to the
// observed root of the exact original outer pane.
func (manager *Manager) SendTerminal(ctx context.Context, target TerminalTarget, text string) error {
	return manager.sendToObservedTerminal(ctx, target, text, nil, "", "", "")
}

func (manager *Manager) SendToNativeComposer(ctx context.Context, target TerminalTarget, text, workspace string, observed Session, frame tmuxclient.PaneObservation, claudeThread string) error {
	if frame.Stamp == "" {
		return ErrTerminalTargetChanged
	}
	return manager.sendToObservedTerminal(ctx, target, text, &observed, frame.Stamp, workspace, claudeThread)
}
func (manager *Manager) sendToObservedTerminal(ctx context.Context, target TerminalTarget, text string, expected *Session, stamp, workspace, claudeThread string) error {
	session, err := manager.writableTerminal(ctx, target)
	if err != nil {
		return err
	}
	if workspace != "" && session.CWD != workspace || expected != nil && !sameForeground(*expected, session) {
		return ErrTerminalTargetChanged
	}
	recheck := func() error {
		current, err := manager.writableTerminal(ctx, target)
		if err != nil {
			return err
		}
		if workspace != "" && current.CWD != workspace || !sameForeground(session, current) || current.directPID != session.directPID {
			return ErrTerminalTargetChanged
		}
		if claudeThread != "" {
			if current.Agent == nil || current.Agent.Profile != expected.Agent.Profile {
				return ErrTerminalTargetChanged
			}
			profile, ok := manager.Profile(current.Agent.Profile)
			if !ok {
				return ErrTerminalTargetChanged
			}
			id, _ := agentruntime.ClaudeProcessSelection(ctx, map[string]string{"CLAUDE_CONFIG_DIR": profile.Home}, current.Agent.PID)
			if id != claudeThread {
				return ErrTerminalTargetChanged
			}
		}
		return nil
	}
	if owner := session.activeRawOwner; owner != nil {
		return manager.tmux.PasteRawTerminal(ctx, *owner, text, stamp, recheck)
	}
	pane := target.paneTarget()
	pane.ProcessID, pane.ScreenStamp, pane.Directory = session.directPID, stamp, workspace
	return manager.tmux.Paste(ctx, pane, text, recheck)
}

func (manager *Manager) TerminalKeys(ctx context.Context, target TerminalTarget, keys []string) error {
	return manager.KeysToObserved(ctx, target, keys, nil)
}

func (manager *Manager) KeysToObserved(ctx context.Context, target TerminalTarget, keys []string, expected *Session) error {
	session, err := manager.writableTerminal(ctx, target)
	if err != nil {
		return err
	}
	if owner := session.activeRawOwner; owner != nil {
		if expected != nil && !sameForeground(*expected, session) {
			return ErrTerminalTargetChanged
		}
		return manager.tmux.RawKeys(ctx, *owner, keys)
	}
	pane := target.paneTarget()
	pane.ProcessID = session.directPID
	if expected != nil && !sameForeground(*expected, session) {
		return ErrTerminalTargetChanged
	}
	return manager.tmux.Keys(ctx, pane, keys)
}

func (manager *Manager) writableTerminal(ctx context.Context, target TerminalTarget) (Session, error) {
	session, err := manager.ResolveTerminal(ctx, target)
	if err != nil {
		return Session{}, err
	}
	if session.Agent != nil && session.Agent.WorkerSocket != "" {
		return Session{}, managedworker.ErrSessionProtocol
	}
	if target.Root != session.directRoot {
		return Session{}, ErrTerminalTargetChanged
	}
	if session.ActiveProcessFailed() || session.activeRawOwner == nil && session.Open().Kind != "direct" {
		return Session{}, ErrTerminalUnavailable
	}
	return session, nil
}

func sameForeground(left, right Session) bool {
	l, r := left.activeRawOwner, right.activeRawOwner
	if (l == nil) != (r == nil) || l != nil && (l.Generation != r.Generation || l.InnerServer != r.InnerServer) {
		return false
	}
	if left.activeProcess == nil || right.activeProcess == nil {
		return left.activeProcess == nil && right.activeProcess == nil
	}
	return *left.activeProcess == *right.activeProcess
}

func (manager *Manager) Profile(key agentruntime.ProfileKey) (agentruntime.Profile, bool) {
	profile, found := manager.settings.Load().byKey[key]
	return profile, found
}
