package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

type taskDeleteIntent struct {
	Thread string
	ID     string
}

func (g *Gateway) taskDeleteDir() string { return filepath.Join(g.stateDir, "agent-task-deletes") }
func (g *Gateway) taskDeleteIntent(thread, id string) string {
	return filepath.Join(g.taskDeleteDir(), api.WorkflowID("app delete", thread+" "+id))
}
func (g *Gateway) prepareTaskDeletion(thread, id string) error {
	if !api.ValidUUID(thread) || !api.ValidUUID(id) {
		return review.ErrInvalid
	}
	raw, err := json.Marshal(taskDeleteIntent{thread, id})
	if err != nil {
		return err
	}
	return privatefile.WriteFile(g.taskDeleteIntent(thread, id), raw)
}
func (g *Gateway) taskDeletedPath(thread string) string {
	return filepath.Join(g.stateDir, "agent-task-disposed", thread)
}

// The app catalog decides parent and side-chat deletion together. The pending
// marker is written before that separate owner's effect and cleared only after
// all affected task tombstones and byte removals are durable.
func (g *Gateway) recordTaskDeletion(receipt api.AppLifecycleReceipt) error {
	if receipt.State == "pending" {
		return nil
	}
	if receipt.State != "applied" || receipt.Lifecycle == nil || receipt.Lifecycle.State != "deleted" {
		if receipt.State == "refused" || receipt.State == "conflict" || receipt.State == "invalid" {
			return privatefile.Remove(g.taskDeleteIntent(receipt.Thread, receipt.ID))
		}
		return nil
	}
	threads := []string{receipt.Thread}
	for _, side := range receipt.SideChats {
		if side.State == "deleted" {
			threads = append(threads, side.Thread)
		}
	}
	for _, thread := range threads {
		if !api.ValidUUID(thread) {
			return review.ErrStale
		}
		if err := privatefile.WriteFile(g.taskDeletedPath(thread), []byte(receipt.ID)); err != nil {
			return err
		}
	}
	inputs, err := g.reviews.OrchestratedResults(threads)
	if err != nil {
		return err
	}
	for _, input := range inputs {
		if input.State != "accepted" && input.State != "steered" {
			continue
		}
		page, err := g.reviews.InputResult(input, 0)
		if err == nil && page.Binding != nil {
			if err := g.retainPromisedTaskInput(input); err != nil {
				return err
			}
		} else if err != nil && !errors.Is(err, review.ErrResultPending) && !errors.Is(err, review.ErrResultAcknowledged) {
			return err
		}
	}
	if err := g.reviews.DisposeOrchestratedResults(inputs); err != nil {
		return err
	}
	err = g.eachDelegation(func(t api.AgentDelegation) error {
		if t.TaskRef == nil || !slices.Contains(threads, t.Parent.Thread) {
			return nil
		}
		files, err := filepath.Glob(g.taskResultPath(t.ID) + ".*.partial")
		if err != nil {
			return err
		}
		files = append(files, g.taskResultPath(t.ID)+".bytes")
		for _, name := range files {
			if _, err := os.Stat(name); errors.Is(err, os.ErrNotExist) {
				continue
			} else if err != nil {
				return err
			}
			if err := privatefile.Remove(name); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if _, err = os.Stat(g.taskDeleteIntent(receipt.Thread, receipt.ID)); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return privatefile.Remove(g.taskDeleteIntent(receipt.Thread, receipt.ID))
}

func (g *Gateway) checkInputAvailable(ctx context.Context, s api.OrchestrationSubject) error {
	g.delegationMu.Lock()
	defer g.delegationMu.Unlock()
	return g.checkTaskDestination(ctx, s)
}

// Called under delegationMu. The normal path checks local files. Only a
// gateway death or an ambiguous deletion needs to consult the original catalog.
func (g *Gateway) checkTaskDestination(ctx context.Context, s api.OrchestrationSubject) error {
	thread := s.Address().Conversation.Thread
	if _, err := os.Stat(g.taskDeletedPath(thread)); err == nil {
		return errOrchestrationDisposed
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	intents, err := os.ReadDir(g.taskDeleteDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	unknown := false
	for _, entry := range intents {
		if !api.ValidUUID(entry.Name()) {
			continue
		}
		b, e := privatefile.Read(filepath.Join(g.taskDeleteDir(), entry.Name()), 256)
		if e != nil {
			return e
		}
		var intent taskDeleteIntent
		if err := json.Unmarshal(b, &intent); err != nil || !api.ValidUUID(intent.Thread) || !api.ValidUUID(intent.ID) || filepath.Base(g.taskDeleteIntent(intent.Thread, intent.ID)) != entry.Name() {
			return review.ErrStale
		}
		receipt, e := g.sessions.AppLifecycleAction(ctx, intent.Thread, intent.ID, nil, nil)
		if e != nil || receipt.State == "pending" {
			unknown = true
			continue
		}
		if e = g.recordTaskDeletion(receipt); e != nil {
			return e
		}
	}
	if _, err = os.Stat(g.taskDeletedPath(thread)); err == nil {
		return errOrchestrationDisposed
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if unknown {
		owner, e := g.sessions.CurrentConversation(ctx, thread)
		if errors.Is(e, sessions.ErrConversationDeleted) {
			return errOrchestrationDisposed
		}
		if e != nil {
			return e
		}
		if owner.Thread != thread || owner.Provider != s.Address().Conversation.Provider || owner.Account != s.Address().Conversation.Account {
			return review.ErrStale
		}
	}
	return nil
}
