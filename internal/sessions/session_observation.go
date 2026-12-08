package sessions

import (
	"context"
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// ObserveSession projects the selected session with its own branch metadata.
// Its pane or writer is observed independently of other sessions.
func (manager *Manager) ObserveSession(ctx context.Context, target api.Target) (Session, error) {
	if target.ConversationID != "" {
		session, err := manager.ResolveManaged(ctx, target.ConversationID)
		if errors.Is(err, errConversationMissing) || errors.Is(err, ErrConversationDeleted) {
			return Session{}, sessionNotFound()
		}
		if err != nil {
			return Session{}, ErrTerminalUnavailable
		}
		branches, err := manager.managedBranchSnapshot(ctx)
		if err != nil {
			return Session{}, err
		}
		relation, _, err := branches.project(session.ConversationID, encodeFamily(session.family))
		session.Parent, session.ParentRevision, session.ParentUnresolved = relation.Parent, relation.Revision, err != nil
		return session, nil
	}
	session, row, err := manager.observeTerminalSession(ctx, target.TmuxID, target.IdentityToken)
	if err != nil {
		return Session{}, err
	}
	branches, err := manager.managedBranchSnapshot(ctx)
	if err != nil {
		return Session{}, err
	}
	projectMembership(&session, row, branches)
	return session, nil
}
