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
	ErrManagedCloseBlocked          = errors.New("the session cannot close safely. check current work and recent results.")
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
	observe := func() (Session, tmuxclient.PaneTarget, error) {
		if target.Root == "" {
			session, err := manager.ResolveTerminal(ctx, target)
			return session, target.paneTarget(), err
		}
		server, row, err := manager.resolve(ctx, target.TmuxID, target.IdentityToken)
		if err != nil {
			return Session{}, tmuxclient.PaneTarget{}, err
		}
		return manager.observeImportedView(ctx, server, row, target)
	}
	before, pane, err := observe()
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
		capture, err = manager.tmux.CapturePane(ctx, pane, maxBytes)
	}
	if err != nil {
		return Session{}, api.ReadResult{}, err
	}
	after, _, err := observe()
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

// ObserveNativeScreen captures the selected process and rejects a change of its terminal or foreground during the read.
func (manager *Manager) ObserveNativeScreen(ctx context.Context, session Session) (tmuxclient.PaneObservation, error) {
	target := TerminalTarget{TmuxID: session.TmuxID, IdentityToken: session.IdentityToken, PaneID: session.ActivePaneID, Root: session.directRoot}
	var frame tmuxclient.PaneObservation
	var err error
	if owner := session.activeRawOwner; owner != nil {
		target.Generation = owner.Generation
		frame, err = manager.tmux.ObserveRawPane(ctx, *owner)
	} else if session.directPID > 0 {
		pane := target.paneTarget()
		pane.ProcessID = session.directPID
		frame, err = manager.tmux.ObservePane(ctx, pane)
	} else {
		return frame, ErrTerminalUnavailable
	}
	if err != nil {
		return frame, err
	}
	after, err := manager.ResolveTerminal(ctx, target)
	if err != nil {
		return frame, err
	}
	if !sameForeground(session, after) {
		return frame, ErrTerminalTargetChanged
	}
	return frame, nil
}

// WatchNativePanes reports hints. The selected runtime is read separately.
func (manager *Manager) WatchNativePanes(ctx context.Context, started, changed chan<- struct{}) {
	manager.tmux.WatchProgramStatus(ctx, started, changed)
}

// Owned input goes to the inner generation. Direct input goes to the
// observed root of the exact original outer pane.
func (manager *Manager) SendTerminal(ctx context.Context, target TerminalTarget, text string) error {
	return manager.sendToObservedTerminal(ctx, target, text, nil, "")
}

func (manager *Manager) SendToNativeComposer(ctx context.Context, target TerminalTarget, text string, observed Session, frame tmuxclient.PaneObservation) error {
	if frame.Stamp == "" {
		return ErrTerminalTargetChanged
	}
	return manager.sendToObservedTerminal(ctx, target, text, &observed, frame.Stamp)
}
func (manager *Manager) sendToObservedTerminal(ctx context.Context, target TerminalTarget, text string, expected *Session, stamp string) error {
	session, err := manager.writableTerminal(ctx, target)
	if err != nil {
		return err
	}
	if expected != nil && !sameForeground(*expected, session) {
		return ErrTerminalTargetChanged
	}
	recheck := func() error {
		current, err := manager.writableTerminal(ctx, target)
		if err != nil {
			return err
		}
		if !sameForeground(session, current) || current.directPID != session.directPID {
			return ErrTerminalTargetChanged
		}
		return nil
	}
	if owner := session.activeRawOwner; owner != nil {
		return manager.tmux.PasteRawTerminal(ctx, *owner, text, stamp, recheck)
	}
	pane := target.paneTarget()
	pane.ProcessID, pane.ScreenStamp = session.directPID, stamp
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
	if session.ForegroundFailed() || session.activeRawOwner == nil && session.Open().Kind != "direct" {
		return Session{}, ErrTerminalUnavailable
	}
	return session, nil
}

// Recheck before reserving close and again before the irreversible effect.
func (manager *Manager) closeSurface(ctx context.Context, id, token string) (Session, error) {
	server, row, err := manager.resolve(ctx, id, token)
	if err != nil {
		return Session{}, err
	}
	raw, err := manager.tmux.ReadRawPanes(ctx, server)
	if err != nil {
		return Session{}, err
	}
	current := enrichOwnedSession(server, row, manager.settings.Load(), raw[id])
	if current.directPID != 0 && !row.SinglePane {
		return Session{}, newSessionError(ErrorTerminalCloseRequiresSinglePane, "this session contains other panes or windows. close them individually in tmux.")
	}
	if current.Open().Kind == "external" {
		return Session{}, newSessionError(ErrorLaunchOptionsInvalid, "external terminal is observation only")
	}
	return current, nil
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
