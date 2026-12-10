package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// This principal is constructed only by the host's workflow executors.
const backgroundLaunchOwner = "host workflow"

// BackgroundKey retains the scope of a previously recorded workflow birth.
// A new workflow's input and its launch have independent identities.
func (s LaunchService) BackgroundKey(ctx context.Context, id string) (api.OperationKey, error) {
	key := api.OperationKey{ID: id}
	if s.Store == nil || !api.ValidUUID(id) {
		return key, ErrLaunchCommand
	}
	predecessor := api.WorkflowID("predecessor lifecycle namespace", s.Store.host)
	err := s.Store.db.QueryRowContext(ctx, `SELECT incarnation FROM operation
		WHERE id=? AND kind='launch' AND (owner=? OR incarnation=?)
		ORDER BY incarnation=? LIMIT 1`, id, backgroundLaunchOwner, predecessor, s.Store.incarnation).Scan(&key.Incarnation)
	if errors.Is(err, sql.ErrNoRows) {
		key.Incarnation = s.Store.incarnation
		return key, nil
	}
	return key, err
}

// PriorBirth selects the operation that produced a verified runtime birth.
// The uniqueness of runtime_birth excludes an unrelated writer in the store.
func (s LaunchService) PriorBirth(ctx context.Context, birth string) (api.OperationKey, error) {
	var key api.OperationKey
	if s.Store == nil || !api.ValidUUID(birth) {
		return key, ErrLaunchCommand
	}
	predecessor := api.WorkflowID("predecessor lifecycle namespace", s.Store.host)
	err := s.Store.db.QueryRowContext(ctx, `
		SELECT o.incarnation,o.id FROM operation o
		LEFT JOIN instance i ON i.id=o.instance
		WHERE o.kind='launch' AND (i.runtime_birth=? OR (o.incarnation=? AND o.id=?))
		AND json_extract(CAST(o.receipt AS TEXT),'$.effects.launchId')=?
		AND json_extract(CAST(o.receipt AS TEXT),'$.effects.state')='created'
		ORDER BY o.incarnation=? LIMIT 1`, birth, predecessor, birth, birth, predecessor).Scan(&key.Incarnation, &key.ID)
	return key, err
}

func (s LaunchService) StartBackground(ctx context.Context, key api.OperationKey, cmd api.CreateCommand) (api.LifecycleLaunchReceipt, error) {
	return s.Put(ctx, backgroundLaunchOwner, "", key, cmd, nil)
}

func (s LaunchService) GetBackground(ctx context.Context, key api.OperationKey) (api.LifecycleLaunchReceipt, error) {
	return s.Get(ctx, backgroundLaunchOwner, key)
}

func (s LaunchService) RunBackground(ctx context.Context, key api.OperationKey, cmd api.CreateCommand) (api.LifecycleLaunchReceipt, error) {
	receipt, err := s.StartBackground(ctx, key, cmd)
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for err == nil && (receipt.Phase == api.LaunchReserved || receipt.Phase == api.LaunchDispatching) {
		select {
		case <-ctx.Done():
			return receipt, ctx.Err()
		case <-tick.C:
			receipt, err = s.GetBackground(ctx, key)
		}
	}
	return receipt, err
}

func (s LaunchService) OpenBackgroundCommandShell(ctx context.Context, key api.OperationKey, cwd string, before func(context.Context) error) (api.LifecycleLaunchReceipt, error) {
	return s.PutReviewedShell(ctx, backgroundLaunchOwner, key, cwd, before)
}
