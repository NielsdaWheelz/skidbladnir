package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

// This is an observation. Transferring custody still requires a transaction
// matching this slot revision, instance, binding, complete claim and writer.
type ManagedRecoveryLoss struct {
	Slot     api.RecoverySlotRef
	Instance api.InstanceID
	Exit     sessions.ManagedRecoveryExit
}

func (l *ManagedRecoveryLoss) matches(slot recoverySession) bool {
	if l == nil || l.Slot != slot.RecoverySlotRef || l.Instance != slot.Instance ||
		l.Exit.Reason != "boot_changed" && l.Exit.Reason != "worker_generation_released" {
		return false
	}
	w := l.Exit.Writer
	return w.Conversation.MatchesAccount(slot.Intent.Provider, slot.Intent.Account) &&
		w.Conversation.Thread == slot.Intent.AppThread && w.NativeThread == slot.Intent.NativeThread
}

type managedRecoverySource struct {
	instance api.InstanceID
	binding  string
	phase    string
	profile  string
	cwd      string
	claim    api.AgentConversation
	native   string
	slot     api.RecoverySlotRef
	writer   string
}

const managedRecoverySources = `SELECT i.id,CAST(i.binding AS TEXT),i.phase,i.profile,i.workspace,
	coalesce(w.provider,''),coalesce(w.account,''),coalesce(w.conversation,''),coalesce(w.native_thread,''),
	coalesce(r.id,''),coalesce(r.revision,0),coalesce(r.managed_writer,'')
	FROM instance i LEFT JOIN writer_claim w ON w.instance=i.id LEFT JOIN recovery_session r ON r.instance=i.id
	WHERE i.kind='managed' AND r.close_id IS NULL
	AND (i.phase='active' OR (r.id IS NOT NULL AND i.phase IN ('ended','closing','unresolved')))`

func readManagedRecoverySource(row interface{ Scan(...any) error }) (v managedRecoverySource, err error) {
	err = row.Scan(&v.instance, &v.binding, &v.phase, &v.profile, &v.cwd, &v.claim.Provider, &v.claim.Account,
		&v.claim.Thread, &v.native, &v.slot.SessionID, &v.slot.Revision, &v.writer)
	return
}

// ObserveManagedRecovery samples already admitted detached workers. The registry
// transaction is closed before probing their processes and sockets. A concurrent
// close, new claim, or successor invalidates the completed sample.
func (s *Store) ObserveManagedRecovery(ctx context.Context, manager *sessions.Manager, staged bool) ([]ManagedRecoveryLoss, error) {
	rows, err := s.db.QueryContext(ctx, managedRecoverySources+" ORDER BY i.id")
	if err != nil {
		return nil, err
	}
	var sources []managedRecoverySource
	for rows.Next() {
		r, err := readManagedRecoverySource(rows)
		if err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		sources = append(sources, r)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	var losses []ManagedRecoveryLoss
	var changed bool
	defer func() {
		if changed {
			s.publishCurrent(ctx)
		}
	}()
	type result struct {
		changed bool
		loss    *ManagedRecoveryLoss
		err     error
	}
	results := make([]result, len(sources))
	var workers sync.WaitGroup
	for i, source := range sources {
		workers.Go(func() {
			v := &results[i]
			v.changed, v.loss, v.err = s.observeManagedWorker(ctx, manager, source, staged)
		})
	}
	workers.Wait()
	for _, v := range results {
		changed = changed || v.changed
		err = errors.Join(err, v.err)
		if v.loss != nil {
			losses = append(losses, *v.loss)
		}
	}
	return losses, err
}

func (s *Store) observeManagedWorker(ctx context.Context, manager *sessions.Manager, src managedRecoverySource, staged bool) (changed bool, loss *ManagedRecoveryLoss, err error) {
	b, err := api.DecodeSessionBinding([]byte(src.binding))
	binding, ok := b.(api.ManagedBinding)
	if err != nil || !ok {
		return false, nil, ErrBinding
	}
	var prior *sessions.ManagedRecoveryWriter
	claimChanged := false
	if src.writer != "" {
		var w sessions.ManagedRecoveryWriter
		if err := strictjson.Decode([]byte(src.writer), &w); err != nil {
			return false, nil, err
		}
		if w.Binding == binding && w.Conversation.MatchesAccount(src.claim.Provider, src.claim.Account) && w.Conversation.Thread == src.claim.Thread && w.NativeThread == src.native {
			prior = &w
		} else {
			// A missing claim supplies no replacement identity.
			claimChanged = w.Binding != binding || src.claim.Provider != "" &&
				(!w.Conversation.MatchesAccount(src.claim.Provider, src.claim.Account) || w.Conversation.Thread != src.claim.Thread || src.native != "" && w.NativeThread != src.native)
		}
	}
	probe, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	sample, probeErr := manager.ObserveManagedRecovery(probe, binding, src.claim, src.native, prior)
	cancel()
	if err := ctx.Err(); err != nil {
		return false, nil, err
	}
	if probeErr != nil {
		sample.Live, sample.Exited = nil, nil
		if sample.Reason == "" {
			sample.Reason = "managed_writer_unavailable"
		}
	}
	if x := sample.Exited; x != nil && (prior == nil || *prior != x.Writer || x.Reason != "boot_changed" && x.Reason != "worker_generation_released") {
		return false, nil, ErrBinding
	}
	return s.recordManagedObservation(ctx, src, binding, claimChanged, sample, staged)
}

func (s *Store) recordManagedObservation(ctx context.Context, src managedRecoverySource, binding api.ManagedBinding, claimChanged bool, sample sessions.ManagedRecoveryObservation, staged bool) (changed bool, loss *ManagedRecoveryLoss, err error) {
	err = closeTx(ctx, s.db, func(tx *sql.Tx) error {
		current, e := readManagedRecoverySource(tx.QueryRowContext(ctx, managedRecoverySources+" AND i.id=?", src.instance))
		if errors.Is(e, sql.ErrNoRows) || e == nil && current != src {
			return nil
		}
		if e != nil {
			return e
		}
		var old recoverySession
		if src.slot.SessionID.Valid() {
			old, e = recoverySessionAt(ctx, tx, src.slot.SessionID)
			if e != nil {
				return e
			}
			if old.Intent.Kind != "managed" {
				return ErrBinding
			}
		}
		intent := old.Intent
		writer, executor, boot := src.writer, "", old.HostBoot
		if !old.SessionID.Valid() || claimChanged {
			intent = recoveryIntent{Kind: "managed", Provider: src.claim.Provider, Profile: src.profile, Account: binding.Account.Scope(), Reason: "managed_writer_unverified"}
			if filepath.IsAbs(src.cwd) {
				intent.CWD = src.cwd
			}
			if sample.Reason != "" {
				intent.Reason = sample.Reason
			}
			writer, boot = "", ""
		}
		if sample.Live != nil {
			w := sample.Live
			raw, e := api.EncodeJSON(w)
			if e != nil {
				return e
			}
			writer, boot = string(raw), w.Boot
			switch {
			case sample.Settings != nil && sample.Reason == "":
				settings, e := api.EncodeJSON(sample.Settings)
				if e != nil {
					return e
				}
				intent = recoveryIntent{Kind: "managed", CWD: sample.Settings.CWD, Profile: sample.Settings.Profile, Provider: w.Conversation.Provider, Account: w.Conversation.Account,
					Settings: sample.SettingsLaunch, SettingsData: string(settings), AppThread: w.Conversation.Thread, NativeThread: w.NativeThread, Evidence: "managed_peer"}
				executor = s.executor
			case intent.Reason != "":
				intent.Reason = sample.Reason
				executor = s.executor
			}
		}
		origin := closeDigest([]byte(src.binding + "\x00" + strings.ToLower(src.claim.Provider) + "\x00" + src.claim.Account + "\x00" + src.claim.Thread + "\x00" + src.native + "\x00" + writer))
		at := time.Now().UnixMilli()
		ref := src.slot
		surface := api.RecoveryTerminal
		if executor != "" {
			surface = api.RecoveryChat
		}
		if sample.Exited != nil {
			loss = &ManagedRecoveryLoss{Slot: ref, Instance: src.instance, Exit: *sample.Exited}
		}
		if old.SessionID.Valid() && intent == old.Intent && writer == src.writer && executor == old.LiveExecutor && surface == old.LiveSurface && boot == old.HostBoot && origin == old.Origin {
			return nil
		}
		if e := s.checkRecoveryCensus(ctx, tx, staged); e != nil {
			return e
		}
		if !intent.valid() {
			return ErrBinding
		}
		if !old.SessionID.Valid() {
			ref = api.RecoverySlotRef{SessionID: api.RecoverySessionID(api.NewUUID()), Revision: 1}
			if e := insertRecoverySession(ctx, tx, ref.SessionID, src.instance, at, origin, intent); e != nil {
				return e
			}
		}
		args := append(intent.values(), at, origin, writer, executor, surface, boot, ref.SessionID, ref.Revision, src.instance)
		res, e := tx.ExecContext(ctx, updateRecoveryIntent+`,observation_revision=observation_revision+1,observed_at=?,origin=?,managed_writer=?,live_executor=?,live_surface=?,host_boot=?
			WHERE id=? AND revision=? AND instance=? AND close_id IS NULL`, args...)
		if e := changedRecoverySession(res, e); e != nil {
			return e
		}
		ref.Revision++
		if loss != nil {
			loss.Slot = ref
		}
		changed = true
		return nil
	})
	if err != nil {
		return false, nil, err
	}
	return changed, loss, nil
}

// Read only the previously proved, reopenable writer. The offline runtime
// compares this complete witness against the process it is about to retire.
func (s *Store) PlannedWorkerRecovery(ctx context.Context, conversation api.AgentConversation, epoch string) (sessions.ManagedRecoveryWriter, error) {
	var writer sessions.ManagedRecoveryWriter
	var raw, binding []byte
	err := s.db.QueryRowContext(ctx, `SELECT r.managed_writer,i.binding FROM recovery_session r JOIN instance i ON i.id=r.instance
		WHERE r.kind='managed' AND r.close_id IS NULL AND r.reason='' AND r.settings_data<>'' AND r.managed_writer<>''
			AND i.phase='active' AND i.writer_epoch=? AND lower(r.provider)=lower(?) AND r.account=? AND r.app_thread=?`,
		epoch, conversation.Provider, conversation.Account, conversation.Thread).Scan(&raw, &binding)
	if err != nil {
		return writer, err
	}
	if err := strictjson.Decode(raw, &writer); err != nil {
		return writer, err
	}
	admitted, err := api.DecodeSessionBinding(binding)
	if err != nil || admitted != writer.Binding {
		return sessions.ManagedRecoveryWriter{}, errors.Join(ErrBinding, err)
	}
	if writer.Binding.Epoch != epoch || !writer.Conversation.MatchesAccount(conversation.Provider, conversation.Account) ||
		writer.Conversation.Thread != conversation.Thread {
		return writer, ErrBinding
	}
	if writer.Binding.Account.OwnerHome() {
		return sessions.ManagedRecoveryWriter{}, errors.New("planned retirement is not authorized for a selected-login worker")
	}
	return writer, nil
}
