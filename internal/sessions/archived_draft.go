package sessions

import (
	"context"
	"errors"
	"os"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

var ErrArchivedDraftTooLarge = errors.New("the linked text and retained context exceed the draft limit")

// ArchivedDraft uses the same owner and mutation gate as saved lifecycle changes.
// Its catalog command only visits saved state. It never resolves or starts a writer.
func (m *Manager) ArchivedDraft(ctx context.Context, thread string, edit *api.ArchivedDraftEdit) (api.ArchivedDraft, error) {
	var result struct {
		State string `json:"state"`
		api.ArchivedDraft
	}
	if !api.ValidUUID(thread) || edit != nil && !edit.Valid() {
		return api.ArchivedDraft{}, ErrConversationActionInvalid
	}
	if edit != nil {
		if err := m.acquire(ctx); err != nil {
			return api.ArchivedDraft{}, err
		}
		defer m.release()
	}
	owner, err := m.describeConversation(ctx, thread, edit == nil)
	if errors.Is(err, errConversationMissing) {
		if edit == nil {
			return api.ArchivedDraft{}, os.ErrNotExist
		}
		return api.ArchivedDraft{}, ErrConversationActionConflict
	}
	if err != nil {
		return api.ArchivedDraft{}, err
	}
	var change any = struct{}{}
	if edit != nil {
		change = edit
	}
	payload, err := api.EncodeJSON(map[string]any{
		"environment": m.recovery.machine.String(),
		"lifecycle":   map[string]any{"thread": thread, "owner": owner, "archivedDraft": change},
	})
	if err != nil {
		return api.ArchivedDraft{}, err
	}
	if err := m.readBoundedConversationCatalog(ctx, payload, &result, api.PromptResponseLimit); err != nil {
		if edit != nil {
			return api.ArchivedDraft{}, errors.Join(ErrAppLifecycleUnknown, err)
		}
		return api.ArchivedDraft{}, err
	}
	if result.State == "missing" && edit == nil {
		return api.ArchivedDraft{}, os.ErrNotExist
	}
	if result.State == "conflict" || result.State == "missing" {
		return api.ArchivedDraft{}, ErrConversationActionConflict
	}
	if result.State == "too_large" {
		return api.ArchivedDraft{}, ErrArchivedDraftTooLarge
	}
	if result.State != "archived" || !api.ValidSHA256(result.Version) {
		if edit != nil {
			return api.ArchivedDraft{}, ErrAppLifecycleUnknown
		}
		return api.ArchivedDraft{}, ErrRetainedUnavailable
	}
	result.Conversation = api.ReviewConversation{Provider: owner.Provider, Account: owner.Account, Thread: owner.Thread}
	return result.ArchivedDraft, nil
}
