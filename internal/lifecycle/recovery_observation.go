package lifecycle

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalservice"
)

type RecoveryObservation struct {
	slot   recoverySession
	sample sessions.RecoverySelection
}

func (o RecoveryObservation) Ref() api.RecoverySlotRef { return o.slot.RecoverySlotRef }

// Only the offline installer may populate a gated, unpublished generation.
func (s *Store) StageRecoveryCensus(ctx context.Context, manager *sessions.Manager, expected *terminalservice.Source) error {
	collect := manager.ObserveRecoverySelections
	if expected != nil {
		source := *expected
		collect = func(ctx context.Context) (sessions.RecoverySelectionBatch, error) {
			return manager.ObserveRecoverySelectionsFrom(ctx, source)
		}
	}
	_, work, err := s.observeRecovery(ctx, collect, true)
	if err != nil {
		return err
	}
	if _, err := s.ObserveManagedRecovery(ctx, manager, true); err != nil {
		return err
	}
	if err := s.stageUnobservedRecoverySlots(ctx); err != nil {
		return err
	}
	failures := make([]error, len(work))
	var checks sync.WaitGroup
	for i, job := range work {
		checks.Go(func() { failures[i] = s.settleRecovery(ctx, manager.ResolveRecoverySelection, job, true) })
	}
	checks.Wait()
	return errors.Join(ctx.Err(), errors.Join(failures...))
}

func (s *Store) stageUnobservedRecoverySlots(ctx context.Context) error {
	return closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := s.checkRecoveryCensus(ctx, tx, true); err != nil {
			return err
		}
		rows, err := s.readLiveRows(ctx, tx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			id := row.Target.Address.Instance
			var tracked bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM recovery_session WHERE instance=?)", id).Scan(&tracked); err != nil {
				return err
			}
			if tracked {
				continue
			}
			intent := recoveryIntent{Kind: "unclassified", Reason: "previous_runtime_unverified"}
			switch b := row.Target.Binding.(type) {
			case api.OwnedBinding:
				intent.Server, intent.Pane = b.Server, b.Pane
			case api.ImportedBinding:
				intent.Server, intent.Pane = b.Server, b.Pane
			default:
				return ErrBinding // detached admission must be accounted for by its own census
			}
			if filepath.IsAbs(row.Workspace) {
				intent.CWD = row.Workspace
			}
			if err := insertRecoverySession(ctx, tx, api.RecoverySessionID(api.NewUUID()), id, time.Now().UnixMilli(), closeDigest([]byte(id)), intent); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) ObserveRecovery(ctx context.Context, manager *sessions.Manager) (sessions.RecoverySelectionBatch, []RecoveryObservation, error) {
	return s.observeRecovery(ctx, manager.ObserveRecoverySelections, false)
}

func recoveryPaneRevisions(rows *sql.Rows, err error) (map[api.RecoverySessionID]int64, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	revisions := make(map[api.RecoverySessionID]int64)
	for rows.Next() {
		var ref api.RecoverySlotRef
		if err := rows.Scan(&ref.SessionID, &ref.Revision); err != nil {
			return nil, err
		}
		revisions[ref.SessionID] = ref.Revision
	}
	return revisions, rows.Err()
}

func (s *Store) checkRecoveryCensus(ctx context.Context, tx *sql.Tx, staged bool) error {
	if !staged {
		return s.checkMutation(ctx, tx, s.incarnation)
	}
	var allowed bool
	err := tx.QueryRowContext(ctx, `SELECT gated AND NOT restore_pending AND incarnation=? FROM meta WHERE singleton=1`, s.incarnation).Scan(&allowed)
	if err == nil && !allowed {
		return ErrGated
	}
	return err
}

func (s *Store) observeRecovery(ctx context.Context, collect func(context.Context) (sessions.RecoverySelectionBatch, error), staged bool) (sessions.RecoverySelectionBatch, []RecoveryObservation, error) {
	// Bind the sample to the slot revision before the first runtime read.
	before, err := recoveryPaneRevisions(s.db.QueryContext(ctx, "SELECT id,revision FROM recovery_session WHERE server<>'' AND close_id IS NULL"))
	if err != nil {
		return sessions.RecoverySelectionBatch{}, nil, err
	}
	batch, err := collect(ctx)
	if err != nil {
		return batch, nil, err
	}
	boot, err := process.BootIdentity()
	if err != nil {
		return batch, nil, err
	}
	resample := false
	at := time.Now().UnixMilli()
	var work []RecoveryObservation
	err = closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := s.checkRecoveryCensus(ctx, tx, staged); err != nil {
			return err
		}
		seen := make([]string, 0, len(batch.Selections))
		anchored := make(map[api.SessionBinding]bool)
		for _, sample := range batch.Selections {
			server := strings.TrimSuffix(sample.Server.SessionToken("$0"), ".0")
			seen = append(seen, sample.Pane)
			for _, binding := range sample.Bindings {
				anchored[binding] = true
			}
			id, err := recoveryPaneInstance(ctx, tx, server, sample)
			if !staged && (errors.Is(err, sql.ErrNoRows) || errors.Is(err, ErrBinding)) {
				continue
			}
			if err != nil {
				return err
			}
			old, err := scanRecoverySession(tx.QueryRowContext(ctx, selectRecoverySession+" WHERE instance=?", id))
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if old.Close.Valid() {
				continue
			}
			// A newly committed slot has no entry in before. Only a pane
			// still without a slot may be registered by this census.
			if old.SessionID.Valid() && before[old.SessionID] != old.Revision {
				resample = true
				continue
			}
			if returned := sample.LaunchReturn; old.SessionID.Valid() && returned != nil && api.ValidUUID(returned.Generation) && api.ValidSHA256(returned.WaitKey) {
				if err := releaseReturnedClaudeWriter(ctx, tx, old, *returned); err != nil {
					return err
				}
			}
			subject, origin := sample.Subject(), sample.Origin()
			if origin == "" && old.SessionID.Valid() && (subject == "" || old.Subject == subject) {
				executor := ""
				if sample.Root.PID > 0 && sample.Reason != "pane_changed" {
					executor = s.executor
				}
				if _, err := tx.ExecContext(ctx, `UPDATE recovery_session SET live_executor=?,live_surface='terminal',pane_missing=0,revision=revision+1
					WHERE id=? AND (live_executor!=? OR live_surface!='terminal' OR pane_missing=1)`, executor, old.SessionID, executor); err != nil {
					return err
				}
				continue
			}
			if origin == "" {
				origin = subject
			}
			if origin == "" {
				origin = fmt.Sprintf("%x", sha256.Sum256([]byte(server+"/"+sample.Pane)))
			}
			next := observedPaneIntent(old.Intent, server, sample)
			if old.Intent.Kind == "native" && sample.Mode == "shell" && api.ValidSHA256(old.WaitKey) && sample.ReturnedWaitKey == old.WaitKey {
				var held bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM writer_claim WHERE instance=?)`, old.Instance).Scan(&held); err != nil {
					return err
				}
				if !held {
					next = recoveryIntent{Kind: "shell", Server: server, Pane: sample.Pane, CWD: sample.CWD}
				}
			}
			if subject != "" && subject == old.Subject && next.Kind == "native" &&
				next.Profile == old.Intent.Profile && next.Account == old.Intent.Account && next.Provider == old.Intent.Provider {
				next.Settings, next.SettingsData = old.Intent.Settings, old.Intent.SettingsData
			}
			if next.Kind == "shell" {
				origin = fmt.Sprintf("%x", sha256.Sum256([]byte(origin+"\x00"+next.CWD)))
			}
			if !old.SessionID.Valid() {
				ref := api.RecoverySessionID(api.NewUUID())
				if err := insertRecoverySession(ctx, tx, ref, id, at, origin, next); err != nil {
					return err
				}
				old, err = recoverySessionAt(ctx, tx, ref)
				if err != nil {
					return err
				}
			} else if old.Origin != origin {
				if err := invalidateRecoveryObservation(ctx, tx, old, at, origin, next); err != nil {
					return err
				}
			}
			pid, start := 0, ""
			waitKey := ""
			surface := api.RecoveryTerminal
			if next.Kind == "shell" {
				surface = api.RecoveryShell
			} else if old.Intent.Reason == "" && old.Intent.AppThread != "" && old.Origin == origin && sample.Mode == "registry" && sample.Reason == "" {
				surface = api.RecoveryChat
			}
			if next.Kind == "native" {
				pid, start = int(sample.Foreground.PID), string(sample.Foreground.StartIdentity)
				switch {
				case api.ValidSHA256(sample.WaitKey):
					waitKey = sample.WaitKey
				case sample.Mode == "shell" || subject == old.Subject:
					pid, start, waitKey = old.NativePID, old.NativeStart, old.WaitKey
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE recovery_session SET subject=?,host_boot=?,live_executor=?,live_surface=?,native_pid=?,native_start=?,wait_key=?,pane_missing=0,revision=revision+1
			   WHERE id=? AND (subject!=? OR host_boot!=? OR live_executor!=? OR live_surface!=? OR native_pid!=? OR native_start!=? OR wait_key!=? OR pane_missing=1)`,
				subject, boot, s.executor, surface, pid, start, waitKey, old.SessionID, subject, boot, s.executor, surface, pid, start, waitKey); err != nil {
				return err
			}
			slot, err := recoverySessionAt(ctx, tx, old.SessionID)
			if err != nil {
				return err
			}
			// A previously identified process without grants needs another catalog
			// read only when its launch settings can now be recovered. Changed
			// names or registry ids already invalidated the old origin above.
			if slot.Intent.Reason == "original_launch_settings_unverified" && slot.Intent.AppThread != "" &&
				sample.SettingsLaunch == "" && sample.ManualCWD == "" {
				continue
			}
			if slot.Intent.Kind == "native" && slot.Intent.Reason != "" && (sample.Mode == "title" &&
				(sample.Reason == "" || sample.Reason == "title_missing" && slot.Intent.SettingsData == "") || sample.Mode == "registry" && (sample.Reason == "" && api.ValidUUID(sample.Thread) || sample.Reason == "registry_unverified" && slot.Intent.SettingsData == "")) {
				work = append(work, RecoveryObservation{slot, sample})
			}
		}
		// Losing the outer pane does not invalidate the exact private runtime.
		// Keep the saved intent untouched and offer the same terminal.
		retained := make(map[api.RecoverySessionID]bool)
		rows, err := s.readLiveRows(ctx, tx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			binding, owned := row.Target.Binding.(api.OwnedBinding)
			if !owned || row.Phase != "active" || anchored[binding] || !batch.OwnsRaw(binding) || !row.SessionID.Valid() {
				continue
			}
			retained[row.SessionID] = true
			if _, err := tx.ExecContext(ctx, `UPDATE recovery_session SET live_executor=?,live_surface='terminal',pane_missing=0,revision=revision+1
				WHERE id=? AND revision=? AND destination='' AND close_id IS NULL
				  AND (live_executor!=? OR live_surface!='terminal' OR pane_missing=1)`,
				s.executor, row.SessionID, before[row.SessionID], s.executor); err != nil {
				return err
			}
		}
		if batch.Source.Valid() {
			panes, err := api.EncodeJSON(seen)
			if err != nil {
				return err
			}
			server := strings.TrimSuffix(batch.Source.Server.SessionToken("$0"), ".0")
			missing, err := recoveryPaneRevisions(tx.QueryContext(ctx, `SELECT id,revision FROM recovery_session
				WHERE server=? AND destination='' AND close_id IS NULL AND pane_missing=0
				  AND pane NOT IN (SELECT value FROM json_each(CAST(? AS TEXT)))`, server, panes))
			if err != nil {
				return err
			}
			for id, revision := range missing {
				if retained[id] {
					continue
				}
				if before[id] != revision {
					resample = true
					continue
				}
				if _, err := tx.ExecContext(ctx, `UPDATE recovery_session SET pane_missing=1,live_executor='',revision=revision+1 WHERE id=?`, id); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return batch, nil, err
	}
	s.publishCurrent(ctx)
	if resample {
		return batch, work, ErrCurrentChanged
	}
	return batch, work, nil
}

// The shell waited for the child started by this exact recovery launch.
// A later /resume can change the selected chat. The permit identifies the
// exited child's original claim. Its terminal and birth receipt stay live.
func releaseReturnedClaudeWriter(ctx context.Context, tx *sql.Tx, slot recoverySession, returned sessions.NativeLaunchReturn) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM writer_claim WHERE instance=? AND provider='claude' AND return_wait_key=? AND EXISTS(
		SELECT 1 FROM recovery_session JOIN instance i ON i.id=recovery_session.instance JOIN operation o ON o.instance=i.id
		WHERE recovery_session.id=? AND i.id=writer_claim.instance AND i.kind='owned' AND i.phase='active' AND i.runtime_birth=?
		  AND json_extract(CAST(i.binding AS TEXT),'$.value.generation')=i.runtime_birth
		  AND o.kind='launch' AND o.phase='opened' AND json_extract(CAST(o.request AS TEXT),'$.kind')='resolve_recovery'
		  AND json_extract(CAST(o.request AS TEXT),'$.value.sessionId')=recovery_session.id
		  AND json_extract(CAST(o.permit AS TEXT),'$.generation')=i.runtime_birth
		  AND lower(json_extract(CAST(o.permit AS TEXT),'$.conversation.provider'))=writer_claim.provider
		  AND json_extract(CAST(o.permit AS TEXT),'$.conversation.account')=writer_claim.account
		  AND json_extract(CAST(o.permit AS TEXT),'$.conversation.thread')=writer_claim.conversation
		  AND json_extract(CAST(o.permit AS TEXT),'$.nativeThread')=writer_claim.native_thread
		  AND NOT EXISTS(SELECT 1 FROM operation busy WHERE busy.instance=i.id AND `+busyRecoveryOperation+`)`+noRecoveryParticipants+`)`, slot.Instance, returned.WaitKey, slot.SessionID, returned.Generation)
	return err
}

func observedPaneIntent(previous recoveryIntent, server string, sample sessions.RecoverySelection) recoveryIntent {
	next := recoveryIntent{Kind: "unclassified", Server: server, Pane: sample.Pane, CWD: sample.CWD, Reason: "foreground_unverified"}
	switch {
	case sample.Mode == "shell" && (previous.Kind == "" || previous.Kind == "shell"):
		next.Kind, next.Reason = "shell", ""
	case sample.Mode == "shell" && previous.Kind == "native":
		// A different foreground or an absent PID does not establish a
		// deliberate quit. The shell stays attachable, but its recovery asks.
		next.Kind, next.Provider, next.Account, next.Profile = previous.Kind, previous.Provider, previous.Account, previous.Profile
		next.Settings, next.SettingsData = previous.Settings, previous.SettingsData
		next.Reason = "previous_chat_exit_unverified"
	case sample.Provider == agentruntime.ProviderCodex || sample.Provider == agentruntime.ProviderClaude:
		next.Kind, next.Provider, next.Profile, next.Account = "native", sample.Provider.String(), string(sample.Profile), sample.Account
		next.Settings = sample.SettingsLaunch
		next.Reason = sample.Reason
		if next.Reason == "" {
			next.Reason = "conversation_unverified"
			if sample.Mode == "title" {
				next.Reason = "title_unverified"
			}
		}
	}
	return next
}

func recoveryPaneInstance(ctx context.Context, tx *sql.Tx, server string, sample sessions.RecoverySelection) (api.InstanceID, error) {
	var id api.InstanceID
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT id,binding FROM instance
		WHERE server_lifetime=? AND pane_id=? AND kind IN ('owned','imported') AND phase IN ('active','closing')`, server, sample.Pane).Scan(&id, &raw)
	if err != nil {
		return "", err
	}
	binding, err := api.DecodeSessionBinding(raw)
	if err != nil || !slices.Contains(sample.Bindings, binding) {
		return "", ErrBinding
	}
	return id, nil
}

func (s *Store) SettleRecovery(ctx context.Context, manager *sessions.Manager, work RecoveryObservation) error {
	return s.settleRecovery(ctx, manager.ResolveRecoverySelection, work, false)
}

func (s *Store) settleRecovery(ctx context.Context, resolve func(context.Context, sessions.RecoverySelection) (sessions.ResolvedRecoverySelection, error), work RecoveryObservation, staged bool) error {
	selection, err := resolve(ctx, work.sample)
	if err != nil {
		// A failed read cannot replace the last observed selection. Conversion
		// may retain an unresolved slot while the live sampler retries.
		if staged {
			return ctx.Err()
		}
		return err
	}
	next := work.slot.Intent
	if (selection.Reason == "title_catalog_unavailable" || selection.Reason == "conversation_unverified") &&
		(next.AppThread != "" || next.Reason == "title_not_unique") {
		return nil // same observed pane and report; a failed read adds no evidence of a change
	}
	next.Settings, next.SettingsData = selection.SettingsLaunch, ""
	if selection.Settings != nil {
		settings, err := api.EncodeJSON(selection.Settings)
		if err != nil {
			return err
		}
		next.SettingsData = string(settings)
	}
	next.AppThread, next.NativeThread = selection.Conversation.Thread, selection.NativeThread
	next.Reason, next.Evidence, next.Title = selection.Reason, "", ""
	if next.AppThread != "" {
		if !selection.Conversation.MatchesAccount(next.Provider, next.Account) {
			return ErrBinding
		}
		if work.sample.Provider == agentruntime.ProviderClaude {
			next.Evidence = "claude_registry"
		} else {
			next.Evidence, next.Title = "codex_title", work.sample.Report
		}
	}
	err = closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := s.checkRecoveryCensus(ctx, tx, staged); err != nil {
			return err
		}
		slot := work.slot
		if selection.Reason != "" {
			if slot.Intent == next {
				return nil
			}
			// An unverified old receipt can be dropped at the same observation.
			// This path cannot confer authority to launch.
			if !next.valid() || slot.Intent.Reason == "" {
				return ErrBinding
			}
			args := append(next.values(), slot.SessionID, slot.Revision, slot.ObservationRevision, slot.Instance, slot.Origin)
			return changedRecoverySession(tx.ExecContext(ctx, updateRecoveryIntent+matchRecoveryObservation+" AND origin=?", args...))
		}
		if slot.Intent.Reason != "" {
			if err := settleRecoveryObservation(ctx, tx, slot, time.Now().UnixMilli(), next); err != nil {
				return err
			}
			slot.Revision++
		} else if slot.Intent.AppThread != next.AppThread || slot.Intent.NativeThread != next.NativeThread ||
			!sameRecoveryScope(slot.Intent, next) {
			return ErrBinding
		}
		if work.sample.Mode == "title" {
			return nil
		}
		return changedRecoverySession(tx.ExecContext(ctx, `UPDATE recovery_session SET live_surface='chat',revision=revision+1`+matchRecoveryObservation+" AND origin=?",
			slot.SessionID, slot.Revision, slot.ObservationRevision, slot.Instance, slot.Origin))
	})
	if errors.Is(err, errRecoverySessionChanged) && !staged {
		return nil
	}
	if err == nil {
		s.publishCurrent(ctx)
	}
	return err
}
