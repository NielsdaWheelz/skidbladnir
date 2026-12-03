package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
)

type SettlementCandidate struct {
	Thread, CWD, Project, Profile, Account string
	Branch                                 *string
	Snapshot                               api.SettlementSnapshot
}

type SettlementCandidates struct {
	Candidates []SettlementCandidate
	Next       string
}

func (m *Manager) SettlementCandidates(ctx context.Context, after string) (SettlementCandidates, error) {
	var page SettlementCandidates
	if _, err := os.Stat(managedworker.ResultDirectory(filepath.Dir(m.recovery.path))); errors.Is(err, os.ErrNotExist) {
		return page, nil
	}
	data, err := json.Marshal(map[string]string{"environment": m.recovery.machine.String(), "settlementCandidates": after})
	if err == nil {
		err = m.readConversationCatalog(ctx, data, &page)
	}
	return page, err
}

func (m *Manager) AutoSettle(ctx context.Context, c SettlementCandidate) error {
	if err := m.acquire(ctx); err != nil {
		return err
	}
	defer m.release()
	results := managedworker.ResultDirectory(filepath.Dir(m.recovery.path))
	if _, err := os.Stat(filepath.Join(results, "project-runs", c.Thread)); err == nil {
		var busy bool
		owner := ConversationDescriptor{Thread: c.Thread, CWD: c.CWD}
		if err := m.projectActionCommand(ctx, owner, "busy", nil, &busy); err != nil || busy {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	request := api.AppLifecycleChange{Operation: "settle", Selection: &api.SavedConversationScope{Profile: c.Profile, Account: c.Account, CWD: c.CWD}}
	_, err := m.appLifecycleAction(ctx, c.Thread, api.NewUUID(), &request, nil, &c.Snapshot)
	return err
}
