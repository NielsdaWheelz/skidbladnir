package lifecycle

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// One host-local row per logical session. A close overlays the open intent so
// a proven refusal can restore it. The referenced operation owns exit evidence.
const recoveryTableSchema = `CREATE TABLE recovery_session (
 family_parent BLOB CHECK(family_parent IS NULL OR json_type(CAST(family_parent AS TEXT))='object'),
 family_edge TEXT NOT NULL DEFAULT '' CHECK(length(family_edge)<=256 AND (family_parent IS NULL OR family_edge<>'')),
 id TEXT PRIMARY KEY CHECK(length(id)=36 AND id GLOB '????????-????-????-????-????????????' AND length(replace(id,'-',''))=32 AND replace(id,'-','') NOT GLOB '*[^0-9a-f]*'),
 instance TEXT UNIQUE REFERENCES instance(id),
 revision INTEGER NOT NULL CHECK(revision>0), observation_revision INTEGER NOT NULL CHECK(observation_revision>0 AND observation_revision<=revision),
 observed_at INTEGER NOT NULL CHECK(observed_at>0), origin TEXT NOT NULL CHECK(length(origin)=64 AND origin NOT GLOB '*[^0-9a-f]*'),
 live_executor TEXT NOT NULL DEFAULT '' CHECK(live_executor='' OR length(live_executor)=36),
 live_surface TEXT NOT NULL DEFAULT 'terminal' CHECK(live_surface IN ('shell','terminal','chat')),
 pane_missing INTEGER NOT NULL DEFAULT 0 CHECK(pane_missing IN (0,1)),
 subject TEXT NOT NULL DEFAULT '' CHECK(subject='' OR (length(subject)=64 AND subject NOT GLOB '*[^0-9a-f]*')),
 host_boot TEXT NOT NULL DEFAULT '' CHECK(length(host_boot)<=128),
 native_pid INTEGER NOT NULL DEFAULT 0 CHECK(native_pid>=0),
 native_start TEXT NOT NULL DEFAULT '' CHECK(length(native_start)<=128),
 wait_key TEXT NOT NULL DEFAULT '' CHECK(wait_key='' OR (length(wait_key)=64 AND wait_key NOT GLOB '*[^0-9a-f]*')),
 destination TEXT NOT NULL DEFAULT '' CHECK(destination='' OR (length(destination)<=1024 AND json_type(destination)='object')),
 kind TEXT NOT NULL CHECK(kind IN ('shell','native','managed','unclassified')),
 cwd TEXT NOT NULL CHECK(length(cwd) BETWEEN 1 AND 4096 AND substr(cwd,1,1)='/' OR kind IN ('managed','unclassified') AND reason<>'' AND cwd=''),
 server TEXT NOT NULL CHECK(length(server)<=128), pane TEXT NOT NULL CHECK(length(pane)<=32),
 profile TEXT NOT NULL CHECK(length(profile)<=256), provider TEXT NOT NULL CHECK(length(provider)<=64),
 account TEXT NOT NULL CHECK(account='' OR (length(account)=64 AND account NOT GLOB '*[^0-9a-f]*')),
 settings TEXT NOT NULL CHECK(settings='' OR (length(settings)=36 AND settings GLOB '????????-????-????-????-????????????' AND length(replace(settings,'-',''))=32 AND replace(settings,'-','') NOT GLOB '*[^0-9a-f]*')),
 settings_data TEXT NOT NULL CHECK(settings_data='' OR length(settings_data)<=32768 AND json_type(settings_data)='object'),
 managed_writer TEXT NOT NULL DEFAULT '' CHECK(managed_writer='' OR (kind='managed' AND length(managed_writer)<=4096 AND json_type(managed_writer)='object')),
 app_thread TEXT NOT NULL CHECK(app_thread='' OR (length(app_thread)=36 AND app_thread GLOB '????????-????-????-????-????????????' AND length(replace(app_thread,'-',''))=32 AND replace(app_thread,'-','') NOT GLOB '*[^0-9a-f]*')), native_thread TEXT NOT NULL CHECK(native_thread='' OR (length(native_thread)=36 AND native_thread GLOB '????????-????-????-????-????????????' AND length(replace(native_thread,'-',''))=32 AND replace(native_thread,'-','') NOT GLOB '*[^0-9a-f]*')),
 evidence TEXT NOT NULL, observed_title TEXT NOT NULL DEFAULT '' CHECK(length(observed_title)<=240 AND (evidence='codex_title')=(observed_title<>'')), reason TEXT NOT NULL CHECK(length(reason)<=256),
 close_incarnation TEXT, close_id TEXT, member_root TEXT, member_attempt TEXT,
 local_close_incarnation TEXT GENERATED ALWAYS AS (CASE WHEN member_root IS NULL THEN close_incarnation END),
 local_close_id TEXT GENERATED ALWAYS AS (CASE WHEN member_root IS NULL THEN close_id END),
 FOREIGN KEY(local_close_incarnation,local_close_id) REFERENCES operation(incarnation,id),
 FOREIGN KEY(member_root,close_incarnation,close_id,member_attempt,instance) REFERENCES participant(root,plan_incarnation,plan,attempt,instance),
 CHECK((member_root IS NULL AND member_attempt IS NULL) OR (member_root IS NOT NULL AND member_attempt IS NOT NULL AND close_id IS NOT NULL AND instance IS NOT NULL)),
 CHECK((close_incarnation IS NULL)=(close_id IS NULL)),
 CHECK((server='' AND pane='' AND kind='managed') OR (server<>'' AND length(pane)>1 AND substr(pane,1,1)='%' AND substr(pane,2) NOT GLOB '*[^0-9]*')),
 CONSTRAINT recovery_identity_independent CHECK((kind IN ('shell','unclassified') AND profile='' AND provider='' AND account='' AND settings='' AND settings_data='' AND app_thread='' AND native_thread='' AND evidence=''
        AND ((kind='shell')=(reason='')))
    OR (kind IN ('native','managed') AND (kind!='native' OR lower(provider) IN ('codex','claude')) AND
      ((reason<>'' AND app_thread='' AND native_thread='' AND evidence='') OR
       (profile<>'' AND provider<>'' AND account<>'' AND app_thread<>'' AND native_thread<>'' AND
        ((reason='' AND (settings<>'' OR settings_data<>'')) OR
         (kind='native' AND reason='original_launch_settings_unverified' AND settings='' AND settings_data='')) AND
        (evidence='owner_choice' OR kind='managed' AND evidence='managed_peer' OR
         kind='native' AND lower(provider)='codex' AND evidence='codex_title' OR
         kind='native' AND lower(provider)='claude' AND evidence='claude_registry')))))
) STRICT;
`

const recoverySessionSchema = recoveryTableSchema + `ALTER TABLE writer_claim ADD COLUMN return_wait_key TEXT CHECK(return_wait_key IS NULL OR
 (length(return_wait_key)=64 AND return_wait_key NOT GLOB '*[^0-9a-f]*'));
-- Each birth owner stores only the other owner's slot. Its local slot comes
-- from the permanent association with the exact runtime in its admission.
ALTER TABLE predecessor_parent ADD COLUMN child_incarnation TEXT;
ALTER TABLE predecessor_parent ADD COLUMN cleaned INTEGER NOT NULL DEFAULT 0 CHECK(cleaned IN (0,1));
ALTER TABLE edge ADD COLUMN child_slot TEXT CHECK(child_slot IS NULL OR length(child_slot)=36);
ALTER TABLE birth_admission ADD COLUMN parent_slot TEXT CHECK(parent_slot IS NULL OR length(parent_slot)=36);
ALTER TABLE instance ADD COLUMN recovery_slot TEXT REFERENCES recovery_session(id);
CREATE INDEX instance_recovery_slot ON instance(recovery_slot) WHERE recovery_slot IS NOT NULL;
CREATE TRIGGER recovery_family_revision AFTER UPDATE OF family_revision ON instance
 WHEN NEW.family_revision!=OLD.family_revision AND EXISTS(SELECT 1 FROM recovery_session r
   WHERE r.id=NEW.recovery_slot AND r.close_id IS NULL AND r.instance!=NEW.id)
 BEGIN UPDATE meta SET view_revision=view_revision+1; END;
CREATE TRIGGER recovery_family_participant AFTER UPDATE OF phase ON participant
 WHEN OLD.phase IN ('prepared','dispatching','unresolved') AND NEW.phase NOT IN ('prepared','dispatching','unresolved')
 AND EXISTS(SELECT 1 FROM instance i JOIN recovery_session r ON r.id=i.recovery_slot
            WHERE i.id=NEW.instance AND r.close_id IS NULL AND r.instance!=i.id)
 BEGIN UPDATE meta SET view_revision=view_revision+1; END;
CREATE VIEW recovery_family_custody AS
 SELECT i.recovery_slot AS slot,i.id AS instance FROM instance i WHERE i.recovery_slot IS NOT NULL AND (
 EXISTS(SELECT 1 FROM participant p WHERE p.instance=i.id AND p.phase IN ('prepared','dispatching','unresolved')) OR
 EXISTS(SELECT 1 FROM parent_participant p WHERE p.instance=i.id AND p.phase IN ('prepared','applied')) OR
 EXISTS(SELECT 1 FROM edge e WHERE e.parent=i.id AND e.state IN ('reserved','linked')) OR
 EXISTS(SELECT 1 FROM birth_admission b WHERE b.child_instance=i.id AND b.phase IN ('opened','ended') AND b.parent_settled=0) OR
 EXISTS(SELECT 1 FROM moved_parent m WHERE m.child=i.id AND m.parent IS NOT NULL AND m.cleaned=0) OR
 EXISTS(SELECT 1 FROM predecessor_parent p WHERE p.child=i.id AND p.cleaned=0 AND NOT EXISTS(SELECT 1 FROM moved_parent m WHERE m.child=i.id)
        AND NOT EXISTS(SELECT 1 FROM edge e WHERE e.admission=p.edge_key AND e.state='retired')));
-- A physical exit can precede a successor. Only the slot's closed operation
-- or closed branch participant establishes that its family edge may retire.
-- An instance outside the slot census needs its own completed close.
CREATE VIEW family_closed_instance AS
 SELECT i.id AS instance FROM instance i LEFT JOIN recovery_session r ON r.id=i.recovery_slot
 WHERE i.phase='ended' AND length(i.exit_proof)>0 AND (
 EXISTS(SELECT 1 FROM operation o WHERE o.kind='close' AND o.phase='closed' AND
   ((r.id IS NULL AND o.instance=i.id) OR (r.member_root IS NULL AND o.incarnation=r.close_incarnation AND o.id=r.close_id))) OR
 EXISTS(SELECT 1 FROM participant p WHERE p.phase IN ('closed','observed_ended') AND
   ((r.id IS NULL AND p.instance=i.id) OR (p.instance=r.instance AND p.root=r.member_root AND p.plan_incarnation=r.close_incarnation
     AND p.plan=r.close_id AND p.attempt=r.member_attempt))));
` + recoveryTableIndexes + `CREATE TRIGGER recovery_launch_view AFTER UPDATE OF phase ON operation
 WHEN NEW.phase!=OLD.phase AND NEW.kind='launch' AND json_extract(CAST(NEW.request AS TEXT),'$.kind')='resolve_recovery'
 BEGIN UPDATE meta SET view_revision=view_revision+1; END;
`

const recoveryTableIndexes = `CREATE UNIQUE INDEX recovery_placement ON recovery_session(server,pane) WHERE server<>'';
CREATE TRIGGER recovery_insert AFTER INSERT ON recovery_session BEGIN UPDATE meta SET view_revision=view_revision+1; END;
CREATE TRIGGER recovery_update AFTER UPDATE ON recovery_session BEGIN UPDATE meta SET view_revision=view_revision+1; END;
`

// Server and Pane are the physical keys in the existing layout, shared by
// linked windows. A detached managed session has neither. Settings names an
// immutable verified birth/settings record. An identified chat may lack settings.
type recoveryIntent struct {
	Kind, CWD, Server, Pane    string
	Profile, Provider, Account string
	Settings, SettingsData     string
	AppThread, NativeThread    string
	Evidence, Title, Reason    string
}

type recoverySession struct {
	api.RecoverySlotRef
	Instance                  api.InstanceID
	ObservationRevision       int64
	ObservedAt                int64  // UTC Unix milliseconds
	Origin                    string // digest of the observed incarnation and provider selection revision
	LiveExecutor              string // gateway which verified this runtime
	LiveSurface               api.RecoverySurface
	ManagedOwnerHome          bool // from the admitted binding or its retained settings after a loss
	PaneMissing               bool
	Subject, HostBoot         string
	NativePID                 int
	NativeStart               string
	WaitKey                   string
	Destination               string
	Intent                    recoveryIntent
	Close                     api.OperationKey
	MemberRoot, MemberAttempt string
}

func (i recoveryIntent) valid() bool {
	for _, value := range []string{i.CWD, i.Server, i.Pane, i.Profile, i.Provider, i.Account, i.Reason} {
		if !utf8.ValidString(value) || strings.ContainsAny(value, "\x00\r\n") {
			return false
		}
	}
	if !filepath.IsAbs(i.CWD) && !((i.Kind == "managed" || i.Kind == "unclassified") && i.Reason != "" && i.CWD == "") || len(i.CWD) > 4096 || len(i.Profile) > 256 || len(i.Provider) > 64 || len(i.Reason) > 256 {
		return false
	}
	if i.Server != "" || i.Pane != "" {
		parts := strings.Split(i.Server, ".")
		if len(parts) != 3 || parts[0] == "" || len(i.Server) > 128 || len(i.Pane) > 32 || !tmux.ValidID(i.Pane, '%') {
			return false
		}
		if _, err := tmux.ParseServerIdentity(parts[0], parts[1], parts[2]); err != nil {
			return false
		}
	} else if i.Kind != "managed" {
		return false
	}
	if i.Kind == "shell" || i.Kind == "unclassified" {
		return (i.Kind == "shell") == (i.Reason == "") &&
			i == (recoveryIntent{Kind: i.Kind, CWD: i.CWD, Server: i.Server, Pane: i.Pane, Reason: i.Reason})
	}
	provider := strings.ToLower(i.Provider)
	if strings.TrimSpace(i.Provider) != i.Provider || strings.TrimSpace(i.Profile) != i.Profile || i.Kind != "managed" && (i.Kind != "native" || provider != "codex" && provider != "claude") ||
		i.Account != "" && !api.ValidSHA256(i.Account) || i.Settings != "" && !api.ValidUUID(i.Settings) ||
		i.SettingsData != "" && (len(i.SettingsData) > 32768 || i.SettingsData[0] != '{' || !json.Valid([]byte(i.SettingsData))) {
		return false
	}
	if (i.Evidence == "codex_title") != (i.Title != "") || len([]rune(i.Title)) > 240 {
		return false
	}
	if i.Reason != "" && i.AppThread == "" {
		return i.NativeThread == "" && i.Evidence == ""
	}
	hasSettings := i.Settings != "" || i.SettingsData != ""
	if i.Reason != "" && (i.Kind != "native" || i.Reason != "original_launch_settings_unverified" || hasSettings) ||
		i.Reason == "" && !hasSettings {
		return false
	}
	return i.Profile != "" && i.Provider != "" && i.Account != "" && api.ValidUUID(i.AppThread) && api.ValidUUID(i.NativeThread) &&
		(i.Evidence == "owner_choice" || i.Kind == "managed" && i.Evidence == "managed_peer" ||
			i.Kind == "native" && (provider == "codex" && i.Evidence == "codex_title" || provider == "claude" && i.Evidence == "claude_registry"))
}

func (i recoveryIntent) saved(s *Store) (api.SavedAddress, bool) {
	if i.Reason != "" || i.AppThread == "" {
		return api.SavedAddress{}, false
	}
	return api.SavedAddress{Host: s.host, Enrollment: s.enrollment, Conversation: api.AgentConversation{Provider: i.Provider, Account: i.Account, Thread: i.AppThread}}, true
}

const recoveryIntentColumns = "kind,cwd,server,pane,profile,provider,account,settings,settings_data,app_thread,native_thread,evidence,observed_title,reason"

func (i recoveryIntent) values() []any {
	return []any{i.Kind, i.CWD, i.Server, i.Pane, i.Profile, i.Provider, i.Account, i.Settings, i.SettingsData, i.AppThread, i.NativeThread, i.Evidence, i.Title, i.Reason}
}

var errRecoverySessionChanged = errors.New("the recovery session changed")

// All mutations join the caller's existing closeTx, mutation gate and operation
// reservation. Notify current watchers only after that transaction commits.
func insertRecoverySession(ctx context.Context, tx *sql.Tx, id api.RecoverySessionID, instance api.InstanceID, at int64, origin string, intent recoveryIntent) error {
	if !id.Valid() || instance != "" && !api.ValidUUID(string(instance)) || at <= 0 || !api.ValidSHA256(origin) || !intent.valid() {
		return ErrBinding
	}
	args := append([]any{id, instance, at, origin}, intent.values()...)
	_, err := tx.ExecContext(ctx, `INSERT INTO recovery_session(id,instance,revision,observation_revision,observed_at,origin,`+recoveryIntentColumns+`) VALUES (?,NULLIF(?,''),1,1,?,?, ?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, args...)
	if err != nil {
		return err
	}
	return recordRecoveryInstance(ctx, tx, id, instance)
}

// The current slot pointer can move. Each physical instance belongs to its
// original slot forever, including after another instance takes its place.
func recordRecoveryInstance(ctx context.Context, tx *sql.Tx, slot api.RecoverySessionID, instance api.InstanceID) error {
	if instance == "" {
		return nil
	}
	return changedRecoverySession(tx.ExecContext(ctx, "UPDATE instance SET recovery_slot=? WHERE id=? AND (recovery_slot IS NULL OR recovery_slot=?)", slot, instance, slot))
}

const selectRecoverySession = `SELECT id,revision,coalesce(instance,''),observation_revision,observed_at,origin,live_executor,live_surface,pane_missing,subject,host_boot,native_pid,native_start,wait_key,destination,` + recoveryIntentColumns + `,coalesce(close_incarnation,''),coalesce(close_id,''),coalesce(member_root,''),coalesce(member_attempt,''),
    (kind='managed' AND json_extract(nullif(settings_data,''),'$.activeAntigravity') IS 1)
    OR EXISTS(SELECT 1 FROM instance i WHERE i.id=recovery_session.instance AND i.kind='managed'
           AND json_extract(CAST(i.binding AS TEXT),'$.value.account.kind')='ownerHome') FROM recovery_session`

func scanRecoverySession(row interface{ Scan(...any) error }) (s recoverySession, err error) {
	i := &s.Intent
	err = row.Scan(&s.SessionID, &s.Revision, &s.Instance, &s.ObservationRevision, &s.ObservedAt, &s.Origin, &s.LiveExecutor, &s.LiveSurface, &s.PaneMissing, &s.Subject, &s.HostBoot, &s.NativePID, &s.NativeStart, &s.WaitKey, &s.Destination, &i.Kind, &i.CWD, &i.Server, &i.Pane, &i.Profile, &i.Provider, &i.Account, &i.Settings, &i.SettingsData, &i.AppThread, &i.NativeThread, &i.Evidence, &i.Title, &i.Reason, &s.Close.Incarnation, &s.Close.ID, &s.MemberRoot, &s.MemberAttempt, &s.ManagedOwnerHome)
	if err == nil && (!s.SessionID.Valid() || !i.valid() || s.Close != (api.OperationKey{}) && !s.Close.Valid()) {
		err = ErrBinding
	}
	return
}

func recoverySessions(ctx context.Context, tx *sql.Tx) ([]recoverySession, error) {
	rows, err := tx.QueryContext(ctx, selectRecoverySession+" ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var slots []recoverySession
	for rows.Next() {
		s, err := scanRecoverySession(rows)
		if err != nil {
			return nil, err
		}
		slots = append(slots, s)
	}
	return slots, rows.Err()
}

func recoverySessionAt(ctx context.Context, tx *sql.Tx, id api.RecoverySessionID) (recoverySession, error) {
	return scanRecoverySession(tx.QueryRowContext(ctx, selectRecoverySession+" WHERE id=?", id))
}

func changedRecoverySession(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return errRecoverySessionChanged
	}
	return err
}

const updateRecoveryIntent = `UPDATE recovery_session SET (` + recoveryIntentColumns + `)=(?,?,?,?,?,?,?,?,?,?,?,?,?,?),revision=revision+1`
const matchRecoveryObservation = ` WHERE id=? AND revision=? AND observation_revision=? AND instance IS NULLIF(?,'') AND close_id IS NULL`

// Commit a changed source as unknown before resolving its identity. Recording
// shell here requires a witnessed return to that shell. A failed read that
// cannot prove a change calls neither this function nor settlement.
func invalidateRecoveryObservation(ctx context.Context, tx *sql.Tx, old recoverySession, at int64, origin string, next recoveryIntent) error {
	if at <= 0 || !api.ValidSHA256(origin) || origin == old.Origin || !next.valid() || next.Kind != "shell" && next.Reason == "" {
		return ErrBinding
	}
	args := append(next.values(), at, origin, old.SessionID, old.Revision, old.ObservationRevision, old.Instance)
	return changedRecoverySession(tx.ExecContext(ctx, updateRecoveryIntent+",observed_at=?,origin=?,observation_revision=observation_revision+1"+matchRecoveryObservation, args...))
}

func sameRecoveryScope(old, next recoveryIntent) bool {
	return next.Kind == old.Kind && next.Server == old.Server && next.Pane == old.Pane && next.CWD == old.CWD &&
		strings.EqualFold(old.Provider, next.Provider) && (old.Account == "" || next.Account == old.Account) &&
		(old.Profile == "" || old.Profile == next.Profile) && (old.Settings == "" || old.Settings == next.Settings)
}

// Settle only the invalidation which requested this slow lookup. Accepting an
// owner choice goes through the independently recorded operation below.
func settleRecoveryObservation(ctx context.Context, tx *sql.Tx, old recoverySession, at int64, next recoveryIntent) error {
	if at <= 0 || old.Intent.Reason == "" || !next.valid() || next.AppThread == "" || next.Evidence == "owner_choice" || !sameRecoveryScope(old.Intent, next) {
		return ErrBinding
	}
	args := append(next.values(), at, old.SessionID, old.Revision, old.ObservationRevision, old.Instance, old.Origin)
	return changedRecoverySession(tx.ExecContext(ctx, updateRecoveryIntent+",observed_at=?"+matchRecoveryObservation+" AND origin=?", args...))
}

// The original sealed command binds the owner choice to its host, slot and
// row revision. Its operation and writer reservation must commit with this CAS.
func (s *Store) chooseRecoverySession(ctx context.Context, tx *sql.Tx, key api.OperationKey, old recoverySession, next recoveryIntent) error {
	if !key.Valid() || key.Incarnation != s.incarnation || !next.valid() || next.Evidence != "owner_choice" ||
		old.Intent.Account == "" || old.Intent.Profile == "" || !sameRecoveryScope(old.Intent, next) {
		return ErrBinding
	}
	var body []byte
	if err := tx.QueryRowContext(ctx, `SELECT request FROM operation WHERE incarnation=? AND id=? AND kind='launch' AND phase='reserved'`, key.Incarnation, key.ID).Scan(&body); err != nil {
		return err
	}
	cmd, err := api.DecodeCreateCommand(body)
	c, ok := cmd.(api.ResolveRecoveryCreate)
	if err != nil || !ok || c.SessionID != old.SessionID || c.ExpectedRevision != old.Revision || c.Saved.Host != s.host || c.Saved.Enrollment != s.enrollment ||
		!c.Saved.Conversation.MatchesAccount(next.Provider, next.Account) || c.Saved.Conversation.Thread != next.AppThread && c.Saved.Conversation.Thread != next.NativeThread {
		return ErrBinding
	}
	args := append(next.values(), old.SessionID, old.Revision, old.ObservationRevision, old.Instance, key.Incarnation, key.ID)
	return changedRecoverySession(tx.ExecContext(ctx, updateRecoveryIntent+matchRecoveryObservation+noOtherRecoveryEffect, args...))
}

// A prior unknown effect can still own this physical instance. Pending choices
// and discards never erase its footprint. A slot without an instance has no
// effect; the launch owner binds its successor when reserving a dispatch.
const busyRecoveryOperation = `((busy.kind='launch' AND busy.phase IN ('reserved','dispatching','partial','unresolved')) OR
   (busy.kind='close' AND busy.phase IN ('needs_confirmation','closing','partial','unresolved')))`

const noRecoveryParticipants = ` AND NOT EXISTS(SELECT 1 FROM participant p WHERE p.instance=recovery_session.instance AND p.phase IN ('prepared','dispatching','unresolved'))
 AND NOT EXISTS(SELECT 1 FROM parent_participant p WHERE p.instance=recovery_session.instance AND p.phase IN ('prepared','applied'))`

const noOtherRecoveryEffect = ` AND NOT EXISTS(SELECT 1 FROM operation busy WHERE busy.instance=recovery_session.instance AND (busy.incarnation!=? OR busy.id!=?) AND ` + busyRecoveryOperation + `)` + noRecoveryParticipants

// Both choices and discards require a released physical instance and no
// competing effects. A choice preserves the slot's existing family custody.
const chooseRecoveryGuard = ` AND (recovery_session.instance IS NULL OR EXISTS(SELECT 1 FROM instance i WHERE i.id=recovery_session.instance AND i.phase='ended'))
 AND NOT EXISTS(SELECT 1 FROM operation busy WHERE busy.instance=recovery_session.instance AND ` + busyRecoveryOperation + `)
 AND NOT EXISTS(SELECT 1 FROM writer_claim w WHERE w.instance=recovery_session.instance)` + noRecoveryParticipants

const discardRecoveryGuard = chooseRecoveryGuard + ` AND NOT EXISTS(SELECT 1 FROM recovery_family_custody f WHERE f.slot=recovery_session.id)
 AND NOT EXISTS(SELECT 1 FROM predecessor_family_unresolved f WHERE f.slot=recovery_session.id)`

func recoverySessionAllows(ctx context.Context, tx *sql.Tx, ref api.RecoverySlotRef, guard string) (bool, error) {
	if !ref.Valid() {
		return false, ErrBinding
	}
	var allowed bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM recovery_session WHERE id=? AND revision=? AND close_id IS NULL`+guard+`)`, ref.SessionID, ref.Revision).Scan(&allowed)
	return allowed, err
}

// Reserve/adopt a successor inside the operation owner's transaction. Fences
// every pending sample of the former instance without erasing the last identity.
func bindRecoveryInstance(ctx context.Context, tx *sql.Tx, old recoverySession, next api.InstanceID) error {
	if next != "" && !api.ValidUUID(string(next)) || next == old.Instance {
		return ErrBinding
	}
	if err := changedRecoverySession(tx.ExecContext(ctx, `UPDATE recovery_session SET instance=NULLIF(?,''),revision=revision+1,observation_revision=observation_revision+1,live_executor='',managed_writer=''`+matchRecoveryObservation, next, old.SessionID, old.Revision, old.ObservationRevision, old.Instance)); err != nil {
		return err
	}
	return recordRecoveryInstance(ctx, tx, old.SessionID, next)
}

// Only a matching close operation can fence this slot. A pending-slot discard
// must first exclude competing dispatches in this same transaction.
func closeRecoverySession(ctx context.Context, tx *sql.Tx, ref api.RecoverySlotRef, key api.OperationKey) error {
	if !ref.Valid() || !key.Valid() {
		return ErrBinding
	}
	return changedRecoverySession(tx.ExecContext(ctx, `UPDATE recovery_session SET close_incarnation=?,close_id=?,revision=revision+1 WHERE id=? AND revision=? AND close_id IS NULL AND EXISTS
 (SELECT 1 FROM operation o WHERE o.incarnation=? AND o.id=? AND o.kind='close' AND o.phase IN ('closing','closed') AND
  ((o.instance IS NOT NULL AND o.instance=recovery_session.instance AND json_extract(CAST(o.request AS TEXT),'$.kind')!='discard_recovery') OR
   (o.instance IS NULL AND json_extract(CAST(o.request AS TEXT),'$.kind')='discard_recovery' AND
   json_extract(CAST(o.request AS TEXT),'$.sessionId')=recovery_session.id AND json_extract(CAST(o.request AS TEXT),'$.expectedRevision')=recovery_session.revision`+discardRecoveryGuard+`)))`,
		key.Incarnation, key.ID, ref.SessionID, ref.Revision, key.Incarnation, key.ID))
}

func restoreRefusedRecoveryClose(ctx context.Context, tx *sql.Tx, ref api.RecoverySlotRef, key api.OperationKey) error {
	if !ref.Valid() || !key.Valid() {
		return ErrBinding
	}
	return changedRecoverySession(tx.ExecContext(ctx, `UPDATE recovery_session SET close_incarnation=NULL,close_id=NULL,revision=revision+1 WHERE id=? AND revision=? AND member_root IS NULL AND close_incarnation=? AND close_id=? AND EXISTS
	(SELECT 1 FROM operation o WHERE o.incarnation=recovery_session.close_incarnation AND o.id=recovery_session.close_id AND o.kind='close' AND o.phase='refused')`, ref.SessionID, ref.Revision, key.Incarnation, key.ID))
}

// A remote subtree's decision lives at its root. This host owns the participant
// journal and exit proof. Only a dispatching or settled member fences its slot.
func closeRecoveryMember(ctx context.Context, tx *sql.Tx, ref api.RecoverySlotRef, who api.CloseParticipant) error {
	member, err := readMember(tx.QueryRowContext(ctx, participantQuery, memberKey(who)...), who)
	if err != nil {
		return err
	}
	if !ref.Valid() || !who.Attempt.Plan.Valid() || (member.Phase != "dispatching" && member.Phase != "closed" && member.Phase != "observed_ended") {
		return ErrBinding
	}
	return changedRecoverySession(tx.ExecContext(ctx, `UPDATE recovery_session SET close_incarnation=?,close_id=?,member_root=?,member_attempt=?,revision=revision+1
    WHERE id=? AND revision=? AND close_id IS NULL AND instance=?`, who.Attempt.Plan.Incarnation, who.Attempt.Plan.ID, who.Attempt.Root.Host, who.Attempt.ID, ref.SessionID, ref.Revision, who.Instance))
}

func restoreRefusedRecoveryMember(ctx context.Context, tx *sql.Tx, ref api.RecoverySlotRef, who api.CloseParticipant) error {
	member, err := readMember(tx.QueryRowContext(ctx, participantQuery, memberKey(who)...), who)
	if err != nil {
		return err
	}
	if !ref.Valid() || member.Phase != "refused" || member.Effect == nil || member.Effect.Phase != "refused" {
		return ErrBinding
	}
	return changedRecoverySession(tx.ExecContext(ctx, `UPDATE recovery_session SET close_incarnation=NULL,close_id=NULL,member_root=NULL,member_attempt=NULL,revision=revision+1
    WHERE id=? AND revision=? AND instance=? AND member_root=? AND member_attempt=? AND close_incarnation=? AND close_id=?`, ref.SessionID, ref.Revision, who.Instance, who.Attempt.Root.Host, who.Attempt.ID, who.Attempt.Plan.Incarnation, who.Attempt.Plan.ID))
}
