package sessions

import (
	"context"
	"slices"
	"strings"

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
