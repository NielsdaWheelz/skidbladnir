package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

var errRecoverySettings = errors.New("original launch settings are unverified")

type recoveryAdmission struct {
	slot     recoverySession
	auto     bool
	managed  *ManagedRecoveryLoss
	released *releasedCodexWriter
}

func (s LaunchService) prepareRecoveryChoice(ctx context.Context, key api.OperationKey, generation string, command api.ResolveRecoveryCreate, auto bool, managed *ManagedRecoveryLoss) (recoverySession, sessions.LifecycleLaunchPermit, api.AgentLaunchRequest, error) {
	var permit sessions.LifecycleLaunchPermit
	var request api.AgentLaunchRequest
	slot, err := scanRecoverySession(s.Store.db.QueryRowContext(ctx, selectRecoverySession+" WHERE id=?", command.SessionID))
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrFamilyChanged
	}
	if err != nil {
		return slot, permit, request, err
	}
	if slot.Revision != command.ExpectedRevision || slot.Close.Valid() || auto && slot.Intent.Reason != "" ||
		!command.Saved.Conversation.MatchesAccount(slot.Intent.Provider, slot.Intent.Account) {
		return slot, permit, request, ErrFamilyChanged
	}
	if slot.ManagedOwnerHome && !auto {
		// Only the observed loss of this folder's original chat authorizes its reopen.
		return slot, permit, request, ErrFamilyPending
	}
	var settings sessions.RecoveryLaunchSettings
	if slot.Intent.SettingsData == "" || strictjson.Decode([]byte(slot.Intent.SettingsData), &settings) != nil {
		return slot, permit, request, errRecoverySettings
	}
	mode := api.LaunchManaged
	var to tmux.RecoveryDestination
	if slot.Intent.Kind == "native" {
		if slot.Destination == "" || strictjson.Decode([]byte(slot.Destination), &to) != nil || !to.Valid() {
			return slot, permit, request, errors.New("a verified recovery pane is not available")
		}
		mode = api.LaunchNative
	}
	native := ""
	if auto {
		saved, ok := slot.Intent.saved(s.Store)
		if !ok || saved != command.Saved || mode == api.LaunchNative && !nativeRecoveryWriterExited(slot) ||
			mode == api.LaunchManaged && !managed.matches(slot) {
			return slot, permit, request, ErrFamilyPending
		}
		if mode == api.LaunchManaged && settings.ActiveAntigravity != managed.Exit.Writer.Binding.Account.OwnerHome() {
			return slot, permit, request, errRecoverySettings
		}
		native = slot.Intent.NativeThread
	}
	permit, request, err = s.Runtime.PrepareRecoveryAgent(ctx, key, generation, mode, command.Saved.Conversation, native, settings)
	if err == nil && mode == api.LaunchNative {
		if to.Server != permit.Server {
			err = ErrBinding
		} else {
			permit.Destination = &to
		}
	}
	return slot, permit, request, err
}

func nativeRecoveryWriterExited(slot recoverySession) bool {
	if slot.HostBoot == "" || slot.NativePID <= 0 || slot.NativeStart == "" {
		return false
	}
	boot, err := process.BootIdentity()
	if err != nil {
		return false
	}
	if !strings.EqualFold(boot, slot.HostBoot) {
		return true
	}
	before, err := process.Observe(process.PID(slot.NativePID))
	return errors.Is(err, process.ErrProcessAbsent) || err == nil && string(before.StartIdentity) != slot.NativeStart
}

func (s LaunchService) ReopenRecovery(ctx context.Context, ref api.RecoverySlotRef, managed *ManagedRecoveryLoss) (api.LifecycleLaunchReceipt, error) {
	slot, err := scanRecoverySession(s.Store.db.QueryRowContext(ctx, selectRecoverySession+" WHERE id=? AND revision=? AND close_id IS NULL", ref.SessionID, ref.Revision))
	if err != nil {
		return api.LifecycleLaunchReceipt{}, err
	}
	saved, ok := slot.Intent.saved(s.Store)
	if !ok || slot.Intent.Kind == "native" && (slot.Destination == "" || !nativeRecoveryWriterExited(slot)) ||
		slot.Intent.Kind == "managed" && !managed.matches(slot) {
		return api.LifecycleLaunchReceipt{}, ErrFamilyPending
	}
	key := api.OperationKey{Incarnation: s.Store.incarnation, ID: api.WorkflowID("reopen recovery", string(ref.SessionID)+"/"+strconv.FormatInt(ref.Revision, 10))}
	cmd := api.ResolveRecoveryCreate{SessionID: ref.SessionID, ExpectedRevision: ref.Revision, Saved: saved}
	return s.put(ctx, backgroundLaunchOwner, "", key, cmd, nil, nil, nil, managed)
}

// The original pane may have held a different thread from the owner's choice.
// Prove release against its own journal, then compare that exact claim at dispatch.
func (s LaunchService) releasedRecoveryCodexWriter(ctx context.Context, slot recoverySession) (*releasedCodexWriter, error) {
	c := api.AgentConversation{Provider: "Codex", Account: slot.Intent.Account}
	var native string
	err := s.Store.db.QueryRowContext(ctx, `SELECT w.conversation,w.native_thread FROM writer_claim w
        JOIN instance i ON i.id=w.instance WHERE i.id=? AND i.phase='ended' AND coalesce(i.exit_proof,'')<>''
        AND w.provider='codex' AND w.account=? AND w.native_thread IS NOT NULL`, slot.Instance, c.Account).Scan(&c.Thread, &native)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.releasedCodexWriter(ctx, slot.Instance, c, native)
}

func (s *Store) admitRecoveryLaunch(ctx context.Context, tx *sql.Tx, key api.OperationKey, a recoveryAdmission, successor api.InstanceID, permit sessions.LifecycleLaunchPermit) error {
	old := a.slot
	if a.auto {
		if permit.Conversation == nil || permit.Conversation.Thread != old.Intent.AppThread || permit.NativeThread != old.Intent.NativeThread ||
			!permit.Conversation.MatchesAccount(old.Intent.Provider, old.Intent.Account) ||
			old.Intent.Kind == "managed" && !a.managed.matches(old) {
			return ErrBinding
		}
		var available bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM recovery_session WHERE id=? AND revision=? AND close_id IS NULL`+noOtherRecoveryEffect+`)`,
			old.SessionID, old.Revision, key.Incarnation, key.ID).Scan(&available)
		if err != nil || !available {
			return errors.Join(err, ErrFamilyChanged)
		}
		if a.managed != nil {
			if err := retireObservedManagedWriter(ctx, tx, a); err != nil {
				return err
			}
		} else {
			var ended bool
			if err := tx.QueryRowContext(ctx, `SELECT phase='ended' AND coalesce(exit_proof,'')<>'' FROM instance WHERE id=?`, old.Instance).Scan(&ended); err != nil || !ended {
				return errors.Join(err, ErrFamilyChanged)
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM writer_claim WHERE instance=?", old.Instance); err != nil {
				return err
			}
		}
		return bindRecoveryInstance(ctx, tx, old, successor)
	}
	if a.released != nil {
		if err := a.released.retire(ctx, tx); err != nil {
			return err
		}
	}
	allowed, err := recoverySessionAllows(ctx, tx, old.RecoverySlotRef, chooseRecoveryGuard)
	if err != nil {
		return err
	}
	if !allowed || permit.Conversation == nil || !permit.Conversation.MatchesAccount(old.Intent.Provider, old.Intent.Account) {
		return ErrFamilyChanged
	}
	next := old.Intent
	next.AppThread, next.NativeThread = permit.Conversation.Thread, permit.NativeThread
	next.Evidence, next.Reason = "owner_choice", ""
	data, err := api.EncodeJSON(permit.RecoverySettings)
	if err != nil {
		return err
	}
	next.SettingsData = string(data)
	if err := s.chooseRecoverySession(ctx, tx, key, old, next); err != nil {
		return err
	}
	old.Revision++
	return bindRecoveryInstance(ctx, tx, old, successor)
}

func retireObservedManagedWriter(ctx context.Context, tx *sql.Tx, a recoveryAdmission) error {
	old, proof := a.slot, a.managed.Exit
	w := proof.Writer
	raw, err := api.EncodeJSON(w)
	if err != nil {
		return err
	}
	binding, err := api.EncodeSessionBinding(w.Binding)
	if err != nil {
		return err
	}
	if err := changedRecoverySession(tx.ExecContext(ctx, `DELETE FROM writer_claim WHERE instance=? AND provider=? AND account=? AND conversation=? AND native_thread=?
		AND EXISTS(SELECT 1 FROM instance WHERE id=writer_claim.instance AND binding=? AND phase IN ('active','ended'))
		AND EXISTS(SELECT 1 FROM recovery_session WHERE id=? AND revision=? AND managed_writer=?)`,
		old.Instance, strings.ToLower(w.Conversation.Provider), w.Conversation.Account, w.Conversation.Thread, w.NativeThread, binding,
		old.SessionID, old.Revision, string(raw))); err != nil {
		return err
	}
	return changedRecoverySession(tx.ExecContext(ctx, "UPDATE instance SET phase='ended',exit_proof=coalesce(exit_proof,?) WHERE id=?",
		proof.Reason+"/"+w.Generation, old.Instance))
}

func (s *Store) recordRecoveryOpen(ctx context.Context, tx *sql.Tx, id api.InstanceID, cwd string, effect sessions.LifecycleAgentResult) error {
	var server, pane string
	managed := false
	switch binding := effect.Binding.(type) {
	case api.OwnedBinding:
		server, pane = binding.Server, binding.Pane
	case api.ImportedBinding:
		server, pane = binding.Server, binding.Pane
	case api.ManagedBinding:
		managed = true
	default:
		return ErrBinding
	}
	slot, err := scanRecoverySession(tx.QueryRowContext(ctx, selectRecoverySession+" WHERE instance=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		if !managed && cwd == "" {
			return nil // the terminal owner supplies the actual directory in its census
		}
		next := recoveryIntent{Kind: "unclassified", CWD: cwd, Server: server, Pane: pane, Reason: "foreground_unverified"}
		switch {
		case managed:
			next.Kind, next.Reason = "managed", "original_launch_settings_unverified"
		case effect.Receipt.Interface == "":
			next.Kind, next.Reason = "shell", ""
		case effect.Conversation != nil && (strings.EqualFold(effect.Conversation.Provider, "Codex") || strings.EqualFold(effect.Conversation.Provider, "Claude")):
			next.Kind, next.Reason = "native", "original_launch_settings_unverified"
			next.Provider, next.Account = effect.Conversation.Provider, effect.Conversation.Account
		}
		if managed && effect.Conversation != nil {
			next.Provider, next.Account = effect.Conversation.Provider, effect.Conversation.Account
		}
		slot.SessionID = api.RecoverySessionID(api.NewUUID())
		if err := insertRecoverySession(ctx, tx, slot.SessionID, id, time.Now().UnixMilli(), closeDigest([]byte(id)), next); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if proof := effect.RecoveredNative; proof != nil {
		sample, intent := proof.Selection, slot.Intent
		subject, origin := sample.Subject(), sample.Origin()
		if !proof.Source.Valid() || proof.Source.Server != sample.Server || sample.Pane != pane ||
			!slices.Contains(sample.Bindings, effect.Binding) || subject == "" || origin == "" ||
			sample.Foreground.StartIdentity == "" || sample.Revision > math.MaxInt64 ||
			intent.Kind != "native" || intent.Reason != "" || intent.Profile != string(sample.Profile) ||
			intent.Provider != sample.Provider.String() || intent.Account != sample.Account || intent.NativeThread != sample.Thread ||
			effect.Conversation == nil || effect.Conversation.Thread != intent.AppThread {
			return ErrBinding
		}
		if sample.SettingsLaunch != "" {
			intent.Settings = sample.SettingsLaunch
		}
		intent.Evidence = "codex_receiver"
		if sample.Mode == "registry" {
			intent.Evidence = "claude_registry"
			if sample.LaunchWaitKey != "" {
				owned, ok := effect.Binding.(api.OwnedBinding)
				if !ok || owned.Generation != effect.Receipt.LaunchID || !api.ValidSHA256(sample.LaunchWaitKey) || sample.LaunchWaitKey != sample.WaitKey {
					return ErrBinding
				}
				// A later manual foreground owns the slot's wait_key. Keep this
				// child's running proof with the claim that its return can release.
				if err := changedRecoverySession(tx.ExecContext(ctx, `UPDATE writer_claim SET return_wait_key=?
					WHERE instance=? AND provider='claude' AND account=? AND conversation=? AND native_thread=?
					  AND (return_wait_key IS NULL OR return_wait_key=?)`,
					sample.LaunchWaitKey, id, intent.Account, intent.AppThread, intent.NativeThread, sample.LaunchWaitKey)); err != nil {
					return err
				}
			}
		}
		return changedRecoverySession(tx.ExecContext(ctx, `UPDATE recovery_session SET server=?,pane=?,destination='',pane_missing=0,
			settings=?,evidence=?,live_executor=?,live_surface='chat',observed_at=?,subject=?,origin=?,host_boot=?,native_pid=?,native_start=?,
			producer_revision=?,wait_key=?,revision=revision+1,observation_revision=observation_revision+1
			WHERE id=? AND close_id IS NULL`, server, pane, intent.Settings, intent.Evidence, s.executor, time.Now().UnixMilli(),
			subject, origin, proof.Source.BootID, sample.Foreground.PID, sample.Foreground.StartIdentity, sample.Revision, sample.WaitKey, slot.SessionID))
	}
	surface := api.RecoveryTerminal
	if managed {
		surface = api.RecoveryChat
	} else if effect.Receipt.Interface == "" {
		surface = api.RecoveryShell
	}
	return changedRecoverySession(tx.ExecContext(ctx, `UPDATE recovery_session SET server=?,pane=?,destination='',live_executor=?,live_surface=?,revision=revision+1
		WHERE id=? AND close_id IS NULL`, server, pane, s.executor, surface, slot.SessionID))
}

// A refusal can precede binding a successor. Its request still names the
// exact slot revision that was refused, never a later owner decision.
const recoveryChoiceForSlot = `json_extract(CAST(o.request AS TEXT),'$.kind')='resolve_recovery'
	AND json_extract(CAST(o.request AS TEXT),'$.value.sessionId')=r.id
	AND json_extract(CAST(o.request AS TEXT),'$.value.expectedRevision')=r.revision`

func (s *Store) NativeRecoveryCandidates(ctx context.Context) ([]api.RecoverySlotRef, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.id,r.revision FROM recovery_session r JOIN instance i ON i.id=r.instance
		WHERE r.kind='native' AND r.destination<>'' AND r.reason='' AND r.close_id IS NULL AND i.phase='ended'
		  AND NOT EXISTS(SELECT 1 FROM operation o WHERE o.kind='launch' AND o.phase='refused' AND (
		    o.instance=r.instance AND json_extract(CAST(o.permit AS TEXT),'$.destination.nonce')=json_extract(r.destination,'$.nonce')
		    OR `+recoveryChoiceForSlot+`))
		ORDER BY r.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var refs []api.RecoverySlotRef
	for rows.Next() {
		var ref api.RecoverySlotRef
		if err := rows.Scan(&ref.SessionID, &ref.Revision); err != nil {
			return nil, err
		}
		refs = append(refs, ref)
	}
	return refs, rows.Err()
}

// Progress dispatched effects on their original keys. Never recreate an
// effect merely because the last executor died or its reply was lost.
func (s LaunchService) ObserveRecoveryAttempts(ctx context.Context) error {
	rows, err := s.Store.db.QueryContext(ctx, `SELECT o.incarnation,o.id,o.owner FROM operation o
		JOIN recovery_session r ON r.instance=o.instance
		WHERE o.kind='launch' AND json_extract(CAST(o.request AS TEXT),'$.kind')='resolve_recovery'
		  AND o.phase IN ('dispatching','partial','unresolved')`)
	if err != nil {
		return err
	}
	type attempt struct {
		key   api.OperationKey
		owner string
	}
	var operations []attempt
	for rows.Next() {
		var a attempt
		if err := rows.Scan(&a.key.Incarnation, &a.key.ID, &a.owner); err != nil {
			return errors.Join(err, rows.Close())
		}
		operations = append(operations, a)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var observed error
	for _, a := range operations {
		_, err := s.Get(ctx, a.owner, a.key)
		observed = errors.Join(observed, err)
	}
	return observed
}
