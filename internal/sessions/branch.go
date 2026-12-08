package sessions

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

const (
	ErrorBranchConfirmationRequired ErrorCode = "BranchConfirmationRequired"
	ErrorBranchChanged              ErrorCode = "BranchChanged"
	ErrorBranchUnresolved           ErrorCode = "BranchUnresolved"
)

func branchChanged() error {
	return newSessionError(ErrorBranchChanged, "the branch changed. review its current sessions.")
}

func branchUnresolved() error {
	return newSessionError(ErrorBranchUnresolved, "branch ownership is unresolved. inspect the involved machines.")
}

func ValidSessionRef(ref api.SessionRef) bool {
	_, err := machine.Parse(ref.Machine)
	if ref.ConversationID != "" {
		return err == nil && ref.TmuxID == "" && ref.IdentityToken == "" && api.ValidUUID(ref.ConversationID)
	}
	_, lifetimeErr := parseLifetime(ref.TmuxID, ref.IdentityToken)
	return err == nil && lifetimeErr == nil
}

func branchRef(machine, address, terminalToken string) api.SessionRef {
	if api.ValidUUID(address) {
		return api.SessionRef{Machine: machine, ConversationID: address, IdentityToken: terminalToken}
	}
	return api.SessionRef{Machine: machine, TmuxID: address, IdentityToken: terminalToken}
}

func branchKey(ref api.SessionRef) string {
	if ref.ConversationID != "" {
		return ref.ConversationID
	}
	return ref.IdentityToken
}

func ValidBranchID(id string) bool {
	return len(id) == 32 && strings.Trim(id, "0123456789abcdef") == ""
}

// InspectBranch observes a session's current branch, following a proven restoration.
func (manager *Manager) InspectBranch(ctx context.Context, id, token string) (api.BranchNode, error) {
	if err := manager.acquire(ctx); err != nil {
		return api.BranchNode{}, err
	}
	defer manager.release()
	store, err := manager.readBranches()
	if err != nil {
		return api.BranchNode{}, err
	}
	if current, ok := store.Restored[token]; ok {
		id, token = current.TmuxID, current.IdentityToken
	}
	return manager.inspectBranch(ctx, id, token, store)
}

func (manager *Manager) inspectBranch(ctx context.Context, id, token string, store branchStore) (api.BranchNode, error) {
	if api.ValidUUID(id) && token == "" {
		session, err := manager.resolveManaged(ctx, id, manager.confirmRecoveryWriterLocked)
		if err != nil {
			if manager.closedManagedOccupant(ctx, id, store.claims(id)) {
				return api.BranchNode{}, sessionNotFound()
			}
			return api.BranchNode{}, branchUnresolved()
		}
		relation, birth, err := store.project(id, encodeFamily(session.family))
		if err != nil {
			return api.BranchNode{}, err
		}
		claims := store.claims(id)
		return api.BranchNode{Target: api.Target{ConversationID: id}, Name: session.TmuxName,
			Relationship: relation, Previous: birth.Previous, BirthAdmission: birth.Admission,
			Children: append([]api.BranchRegistration{}, claims.Children...), Pending: claims.pending()}, nil
	}
	server, err := parseLifetime(id, token)
	if err != nil {
		return api.BranchNode{}, err
	}
	capture, err := manager.tmux.ReadSession(ctx, id)
	if err != nil {
		return api.BranchNode{}, err
	}
	if capture.Server == (tmux.ServerIdentity{}) || manager.recovery.recipe != nil && manager.recovery.recipe.Attempted {
		return api.BranchNode{}, branchUnresolved()
	}
	if err := manager.requireManaged(ctx, tmux.ServerObservation{Identity: capture.Server, SessionCount: len(capture.Rows)}, true); err != nil {
		return api.BranchNode{}, err
	}
	if capture.Server != server {
		if _, mapped := store.Restored[token]; mapped {
			return api.BranchNode{}, branchChanged()
		}
		if proven, ok := store.Completed[server.SessionToken("$0")]; !ok || proven != capture.Server {
			return api.BranchNode{}, branchUnresolved()
		}
	}
	if capture.Server != server || len(capture.Rows) == 0 {
		// A missing target can still be resurrected by the last workspace recipe.
		// Require a healthy checkpoint for this server before retiring a remote edge.
		recipe := manager.recovery.recipe
		if manager.recovery.fact.State == api.RecoveryBroken || manager.recovery.fact.State == api.RecoveryDelayed ||
			recipe != nil && (recipe.Source.Server != capture.Server ||
				recipe.Source.Server == server && slices.ContainsFunc(recipe.Sessions, func(s tmux.WorkspaceSession) bool { return s.Key == id })) {
			return api.BranchNode{}, branchUnresolved()
		}
		return api.BranchNode{}, sessionNotFound()
	}
	row := capture.Rows[0]
	relation, birth, err := store.project(token, row.LocalSession.Family)
	if err != nil {
		return api.BranchNode{}, err
	}
	raw, err := manager.tmux.ReadRawPanes(ctx, server)
	if err != nil {
		return api.BranchNode{}, err
	}
	surface := enrichOwnedSession(server, row, manager.settings.Load(), raw[id])
	claims := store.claims(token)
	return api.BranchNode{Target: api.Target{Root: surface.directRoot, TmuxID: row.ID, IdentityToken: token, PaneID: row.PaneID}, Name: row.Name,
		Relationship: relation, Previous: birth.Previous, BirthAdmission: birth.Admission,
		Children: append([]api.BranchRegistration{}, claims.Children...), Pending: claims.pending()}, nil
}

func (manager *Manager) Branch(ctx context.Context, id string, request api.BranchRequest, verifyGrant func(context.Context, api.ParentGrant) (bool, error)) (any, error) {
	if request.Action == "inspect" {
		return manager.InspectBranch(ctx, id, request.IdentityToken)
	}
	if manager.recovery.lifecycle != nil && request.Action != "edit-status" {
		return nil, newSessionError(ErrorBranchUnresolved, "the predecessor branch ledger is read-only")
	}
	var grantFailure error
	if request.Grant != nil && request.Action != "abort-edit" && request.Action != "edit-status" {
		grantCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		active, err := verifyGrant(grantCtx, *request.Grant)
		cancel()
		switch {
		case err != nil:
			grantFailure = branchUnresolved()
		case !active:
			grantFailure = branchChanged()
		}
	}
	if err := manager.acquire(ctx); err != nil {
		return nil, err
	}
	defer manager.release()
	store, err := manager.readBranches()
	if err != nil {
		if request.Action == "edit-status" {
			return api.ParentEditReceipt{Disposition: api.ParentEditUnresolved}, nil
		}
		return nil, err
	}
	self := branchRef(manager.recovery.machine.String(), id, request.IdentityToken)
	if request.Action == "edit-status" {
		current := store.current(self)
		claims := store.claims(branchKey(current))
		if receipt, ok := claims.Edits[request.ID]; ok {
			return receipt, nil
		}
		if claims.Unresolved {
			return api.ParentEditReceipt{Disposition: api.ParentEditUnresolved}, nil
		}
		return api.ParentEditReceipt{Disposition: api.ParentEditUnseen}, nil
	}
	if store.current(self) != self {
		return nil, branchChanged()
	}
	claims := store.claims(branchKey(self))
	if claims.Unresolved {
		return nil, branchUnresolved()
	}

	// These operations settle an existing exact-lifetime record. External
	// tmux removal between the effect and this acknowledgement is harmless.
	switch request.Action {
	case "set-parent", "abort-edit":
		return manager.decideParentEdit(ctx, store, claims, self, request, grantFailure)
	case "complete":
		return manager.completeBranch(store, claims, self, request)
	case "release":
		if claims.Fence == nil || claims.Fence.ID != request.CloseID {
			return nil, manager.cancelUndelivered(store, claims, request.CloseID)
		}
		if claims.Fence.Dispatching {
			return nil, branchChanged()
		}
		claims.Fence = nil
		return nil, manager.cancelUndelivered(store, claims, request.CloseID)
	case "unlink":
		fence := claims.Fence
		if request.CloseID == "" && fence != nil ||
			request.CloseID != "" && (fence == nil || fence.ID != request.CloseID || fence.Dispatching || fence.PreCut) {
			return nil, branchChanged()
		}
		return nil, manager.retireBranchRegistration(store, claims, *request.Registration)
	}

	node, err := manager.inspectBranch(ctx, id, request.IdentityToken, store)
	if err != nil {
		return nil, err
	}
	switch request.Action {
	case "reserve":
		if prior, ok := claims.Reservations[request.ID]; ok {
			if prior.Machine == request.Machine && equalGrant(prior.Grant, request.Grant) {
				return prior, nil
			}
			return nil, branchChanged()
		}
		if grantFailure != nil {
			return nil, grantFailure
		}
		if !store.admitGrant(request.Grant) || slices.Contains(claims.Canceled, request.ID) || claims.Fence != nil {
			return nil, branchChanged()
		}
		if claims.Reservations == nil {
			claims.Reservations = map[string]api.BranchReservation{}
		}
		reservation := api.BranchReservation{ID: request.ID, Parent: self, Machine: request.Machine, Grant: request.Grant, Disposition: api.BranchReserved}
		claims.Reservations[request.ID] = reservation
		return reservation, manager.saveBranches(store)
	case "prepare":
		var surface Session
		if self.ConversationID != "" {
			if request.Mode != "managed" {
				return nil, branchChanged()
			}
		} else {
			surface, err = manager.closeSurface(ctx, id, request.IdentityToken)
			if err != nil {
				return nil, err
			}
		}
		want := request.Expected
		if _, settled := claims.ManagedCloses[request.CloseID]; settled || slices.Contains(claims.Canceled, request.CloseID) {
			return nil, branchChanged()
		}
		if node.Target.Root != want.Target.Root || node.Target.Root != surface.directRoot || node.Pending || want.Pending || !node.Relationship.Equal(want.Relationship) || !slices.Equal(node.Children, want.Children) || node.Target.ConversationID != want.Target.ConversationID || node.Target.TmuxID != want.Target.TmuxID || node.Target.IdentityToken != want.Target.IdentityToken || (request.Mode != "terminal" || surface.directPID != 0) && (node.Target.PaneID != want.Target.PaneID || node.Target.PaneID != surface.ActivePaneID) {
			return nil, branchChanged()
		}
		fence := closeFence{ID: request.CloseID, Mode: request.Mode, PanePID: surface.directPID, Root: surface.directRoot}
		if request.Mode != "terminal" || surface.directPID != 0 {
			fence.PaneID = node.Target.PaneID
		}
		if claims.Fence != nil {
			if !claims.Fence.PreCut && *claims.Fence == fence {
				return nil, nil
			}
			return nil, branchChanged()
		}
		claims.Fence = &fence
		return nil, manager.saveBranches(store)
	}
	return nil, branchChanged()
}

// BeginClose reserves the session before interrupt or attachment cleanup.
// Dispatching persists across a gateway crash so a lost write cannot be
// replayed or raced by a new admission.
func (manager *Manager) BeginClose(ctx context.Context, id, token, pane, root, mode, closeID string) (string, error) {
	if err := manager.acquire(ctx); err != nil {
		return "", err
	}
	defer manager.release()
	store, err := manager.readBranches()
	if err != nil {
		return "", err
	}
	node, err := manager.inspectBranch(ctx, id, token, store)
	if err != nil {
		return "", err
	}
	surface, err := manager.closeSurface(ctx, id, token)
	if err != nil {
		return "", err
	}
	claims := store.claims(token)
	if claims.pending() {
		return "", branchUnresolved()
	}
	if len(claims.Children) > 0 {
		return "", newSessionError(ErrorBranchConfirmationRequired, "closing this branch requires confirmation.")
	}
	if mode == "terminal" && closeID != "" && claims.Fence != nil && claims.Fence.ID == closeID && pane == "" {
		// The confirmed fence is the authority for the second phase.
		pane = claims.Fence.PaneID
	}
	if closeID != "" && root == "" && claims.Fence != nil {
		root = claims.Fence.Root
	}
	if root != surface.directRoot || root != node.Target.Root || surface.directPID != 0 && pane == "" || pane != "" && (pane != node.Target.PaneID || pane != surface.ActivePaneID) {
		return "", ErrTerminalTargetChanged
	}
	if closeID != "" {
		if claims.Fence == nil || claims.Fence.ID != closeID || claims.Fence.Mode != mode || claims.Fence.PaneID != pane || claims.Fence.Root != root || claims.Fence.Dispatching || claims.Fence.PreCut {
			return "", branchChanged()
		}
	} else {
		if claims.Fence != nil {
			return "", branchChanged()
		}
		var random [16]byte
		rand.Read(random[:])
		closeID = hex.EncodeToString(random[:])
		claims.Fence = &closeFence{ID: closeID, Mode: mode, PaneID: pane, PanePID: surface.directPID, Root: root}
	}
	claims.Fence.Dispatching = true
	if err := manager.saveBranches(store); err != nil {
		if errors.Is(err, ErrBranchWriteUnknown) {
			return "", branchUnresolved()
		}
		return "", err
	}
	return closeID, nil
}

// FinishClose retires the barrier only when the gateway has finished its
// dispatch. It never settles a possibly dispatched tmux deletion.
func (manager *Manager) FinishClose(ctx context.Context, token, closeID string, closed bool) error {
	if err := manager.acquire(ctx); err != nil {
		return err
	}
	defer manager.release()
	store, err := manager.readBranches()
	if err != nil {
		return err
	}
	claims := store.claims(token)
	if claims.Fence == nil || claims.Fence.ID != closeID || claims.Fence.PreCut {
		return branchChanged()
	}
	claims.Fence = nil
	if closed {
		claims.Canceled = nil
	}
	return manager.saveBranches(store)
}

// A cleanup sent after losing a reply can reach this gateway before the
// original reservation or preparation. Remember that cancellation until the
// session ends so later delivery cannot strand a pending child or close fence.
func (manager *Manager) cancelUndelivered(store branchStore, claims *branchClaims, id string) error {
	if slices.Contains(claims.Canceled, id) {
		return nil
	}
	claims.Canceled = append(claims.Canceled, id)
	return manager.saveBranches(store)
}
