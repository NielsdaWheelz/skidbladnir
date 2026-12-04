package sessions

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
)

type titleClaim struct {
	Receipt api.AppLifecycleReceipt `json:"receipt"`
	Prompt  string                  `json:"prompt"`
}

func (m *Manager) titleCatalog(ctx context.Context, thread, id string, query map[string]any) (titleClaim, error) {
	var claim titleClaim
	query["thread"], query["id"], query["titleHost"] = thread, id, m.titleHost
	if err := m.lifecycleCatalog(ctx, query, &claim); err != nil {
		return claim, err
	}
	r := claim.Receipt
	if r.State == "conflict" {
		return claim, ErrConversationActionConflict
	}
	if r.ID != id || r.Thread != thread || r.Lifecycle == nil {
		return claim, ErrRetainedUnavailable
	}
	return claim, nil
}

func (m *Manager) regenerateTitle(ctx context.Context, owner ConversationDescriptor, id string, change *api.AppLifecycleChange) (api.AppLifecycleReceipt, error) {
	var out api.AppLifecycleReceipt
	thread, host := owner.Thread, m.recovery.owner
	profile, ok := m.Profile(agentruntime.ProfileKey(owner.Profile))
	if !ok || host == nil {
		return out, ErrRetainedUnavailable
	}
	page, err := m.readAgentConversations(ctx, profile, owner.CWD, "", thread)
	if err != nil || len(page.Conversations) > 1 || page.Truncated {
		return out, ErrRetainedUnavailable
	}
	query := map[string]any{"owner": owner, "command": change}
	if len(page.Conversations) == 1 {
		row := page.Conversations[0]
		if row.Conversation.Thread != thread || row.Conversation.Account != owner.Account || row.CWD != owner.CWD {
			return out, ErrRetainedUnavailable
		}
		query["previous"], query["nativeArchived"] = row.Name, row.NativeArchived
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	claim, err := m.titleCatalog(host, thread, id, query)
	if err != nil || claim.Prompt == "" {
		return claim.Receipt, err
	}
	// The action belongs to the host after admission, including when the originating client disconnects.
	// The catalog checks the same id again before publishing the generated title.
	go func() {
		gen, cancel := context.WithTimeout(host, 180*time.Second)
		defer cancel()
		home, err := m.workdir.ParseStart("~")
		if err == nil {
			home, err = filepath.EvalSymlinks(home)
		}
		var title string
		if err == nil {
			var pair []string
			pair, err = m.qualifiedProfile(gen, profile, false, nil)
			if err == nil {
				title, err = checkout.GenerateThreadTitle(gen, home, pair[0], profile, claim.Prompt)
			}
		}
		finish := map[string]any{"titleFinish": title}
		if err != nil {
			finish["failure"] = "the selected provider could not generate a title"
			if errors.Is(gen.Err(), context.DeadlineExceeded) {
				finish["failure"] = "title generation timed out"
			}
		}
		finishCtx, done := context.WithTimeout(host, 10*time.Second)
		defer done()
		_, _ = m.titleCatalog(finishCtx, thread, id, finish)
	}()
	return claim.Receipt, nil
}
