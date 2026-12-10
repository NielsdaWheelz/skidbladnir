package lifecycle

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// Runtime calls this only after proving loss of the source server. The
// workspace operation owns layout admission, not provider custody.
func (s *Store) BeginWorkspaceRestore(ctx context.Context, operation string, sources map[string]sessions.WorkspacePaneSource) (map[string]sessions.WorkspacePanePlan, error) {
	if !api.ValidUUID(operation) || len(sources) == 0 {
		return nil, ErrFamilyChanged
	}
	plan := make(map[string]sessions.WorkspacePanePlan, len(sources))
	err := closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := s.checkMutation(ctx, tx, s.incarnation); err != nil {
			return err
		}
		for pane, source := range sources {
			if len(source.Sessions) == 0 {
				return ErrBinding
			}
			token := slices.Min(source.Sessions)
			dot := strings.LastIndexByte(token, '.')
			if dot < 1 {
				return ErrBinding
			}
			server := token[:dot]
			for _, link := range source.Sessions {
				if dot := strings.LastIndexByte(link, '.'); dot < 1 || link[:dot] != server {
					return ErrBinding
				}
			}
			slot, err := scanRecoverySession(tx.QueryRowContext(ctx, selectRecoverySession+" WHERE server=? AND pane=?", server, pane))
			if errors.Is(err, sql.ErrNoRows) {
				// The layout proves a pane existed, not what ran in it.
				// Preserve this cell without guessing or stopping its siblings.
				id := api.InstanceID(api.NewUUID())
				if _, err := tx.ExecContext(ctx, "INSERT INTO instance(id,phase,exit_proof) VALUES(?,'ended',?)", id, "workspace_source_exited/"+operation); err != nil {
					return err
				}
				ref := api.RecoverySessionID(api.NewUUID())
				intent := recoveryIntent{Kind: "unclassified", Server: server, Pane: pane, Reason: "checkpoint_slot_unidentified"}
				if err := insertRecoverySession(ctx, tx, ref, id, time.Now().UnixMilli(), closeDigest([]byte(id)), intent); err != nil {
					return err
				}
				plan[token+"/"+pane] = sessions.WorkspacePanePlan{Instance: id, Reservation: api.NewUUID()}
				continue
			}
			if err != nil {
				return err
			}
			if slot.Close.Valid() {
				plan[token+"/"+pane] = sessions.WorkspacePanePlan{}
				continue
			}
			if slot.Instance == "" {
				return ErrBinding
			}
			if slot.Destination != "" {
				// A pane id and a local nonce survive manual reswap. Only
				// the exact empty birth can carry stale pending intent on.
				var old tmux.RecoveryDestination
				err := strictjson.Decode([]byte(slot.Destination), &old)
				if err != nil || !old.Valid() || old.Server != source.Origin.Server || old.Window != source.Window ||
					old.Pane != pane || old.Serial != source.EmptySerial || old.Nonce != source.Nonce ||
					!slices.Contains(source.Sessions, old.Server.SessionToken(old.Session)) {
					next := slot.Intent
					next.AppThread, next.NativeThread, next.Evidence, next.Title, next.Reason = "", "", "", "", "reservation_replaced"
					origin := closeDigest([]byte(operation + "/" + pane))
					if err := invalidateRecoveryObservation(ctx, tx, slot, time.Now().UnixMilli(), origin, next); err != nil {
						return err
					}
				}
			}
			var original, phase, generation string
			if err := tx.QueryRowContext(ctx, `SELECT coalesce(json_extract(CAST(binding AS TEXT),'$.value.session'),''),phase,
				CASE WHEN kind='owned' THEN coalesce(json_extract(CAST(binding AS TEXT),'$.value.generation'),'') ELSE '' END FROM instance WHERE id=?`, slot.Instance).Scan(&original, &phase, &generation); err != nil {
				return err
			}
			if slices.Contains(source.Sessions, original) {
				token = original
				if phase == "active" && generation != "" && slices.Contains(source.RawGenerations, generation) {
					plan[token+"/"+pane] = sessions.WorkspacePanePlan{}
					continue
				}
			}
			entry := sessions.WorkspacePanePlan{Instance: slot.Instance}
			if slot.Intent.Kind != "shell" {
				entry.Reservation = api.NewUUID()
			}
			plan[token+"/"+pane] = entry
		}
		body, err := api.EncodeJSON(plan)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO workspace_restore(singleton,operation,incarnation,plan) VALUES(1,?,?,?)", operation, s.incarnation, body)
		return err
	})
	return plan, err
}

type workspaceCommit struct {
	Bindings     map[string]json.RawMessage          `json:"bindings" required:"true"`
	Destinations map[string]tmux.RecoveryDestination `json:"destinations" required:"true"`
}

func encodeWorkspaceCommit(bindings map[string]api.SessionBinding, destinations map[string]tmux.RecoveryDestination) ([]byte, error) {
	bound := workspaceCommit{
		Bindings:     make(map[string]json.RawMessage, len(bindings)),
		Destinations: make(map[string]tmux.RecoveryDestination, len(destinations)),
	}
	for source, binding := range bindings {
		body, err := api.EncodeSessionBinding(binding)
		if err != nil {
			return nil, err
		}
		bound.Bindings[source] = body
	}
	for source, to := range destinations {
		if !to.Valid() {
			return nil, ErrBinding
		}
		bound.Destinations[source] = to
	}
	return api.EncodeJSON(bound)
}

// Commit verified shell bindings and inert reservations together.
func (s *Store) FinishWorkspaceRestore(ctx context.Context, operation string, bindings map[string]api.SessionBinding, destinations map[string]tmux.RecoveryDestination) error {
	actual, err := encodeWorkspaceCommit(bindings, destinations)
	if err != nil {
		return err
	}
	err = closeTx(ctx, s.db, func(tx *sql.Tx) error {
		var encoded, prepared []byte
		if err := tx.QueryRowContext(ctx, "SELECT plan,bindings FROM workspace_restore WHERE operation=? AND incarnation=?", operation, s.incarnation).Scan(&encoded, &prepared); err != nil {
			return err
		}
		if !bytes.Equal(actual, prepared) {
			return ErrBinding
		}
		var plan map[string]sessions.WorkspacePanePlan
		if err := strictjson.Decode(encoded, &plan); err != nil {
			return err
		}
		left := len(bindings) + len(destinations)
		for source, entry := range plan {
			if entry.Instance == "" {
				continue
			}
			slot, err := scanRecoverySession(tx.QueryRowContext(ctx, selectRecoverySession+" WHERE instance=?", entry.Instance))
			if err != nil {
				return err
			}
			session, pane, ok := strings.Cut(source, "/")
			if slot.Close.Valid() || !ok || pane != slot.Intent.Pane || !strings.HasPrefix(session, slot.Intent.Server+".") {
				return ErrBinding
			}
			if err := changedRecoverySession(tx.ExecContext(ctx, `UPDATE instance SET phase='ended',exit_proof=coalesce(exit_proof,?)
				WHERE id=? AND phase IN ('active','ended')`, "workspace_source_exited/"+operation, entry.Instance)); err != nil {
				return err
			}
			if err := s.bindWorkspacePane(ctx, tx, source, entry, slot, bindings, destinations); err != nil {
				return err
			}
			left--
		}
		if left != 0 {
			return ErrBinding
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM workspace_restore WHERE operation=? AND incarnation=?", operation, s.incarnation)
		return err
	})
	if err == nil {
		s.publishCurrent(ctx)
	}
	return err
}

func (s *Store) bindWorkspacePane(ctx context.Context, tx *sql.Tx, source string, entry sessions.WorkspacePanePlan, slot recoverySession, bindings map[string]api.SessionBinding, destinations map[string]tmux.RecoveryDestination) error {
	if entry.Reservation != "" {
		to, ok := destinations[source]
		if !ok || to.Nonce != entry.Reservation || slot.Intent.Kind == "shell" {
			return ErrBinding
		}
		server := strings.TrimSuffix(to.Server.SessionToken("$0"), ".0")
		if server == slot.Intent.Server {
			return ErrBinding
		}
		data, err := api.EncodeJSON(to)
		if err != nil {
			return err
		}
		return changedRecoverySession(tx.ExecContext(ctx, `UPDATE recovery_session SET server=?,pane=?,destination=?,
			revision=revision+1,observation_revision=observation_revision+1,live_executor='' WHERE id=? AND revision=? AND close_id IS NULL`,
			server, to.Pane, string(data), slot.SessionID, slot.Revision))
	}
	b := bindings[source]
	var server, pane string
	switch target := b.(type) {
	case api.OwnedBinding:
		server, pane = target.Server, target.Pane
	case api.ImportedBinding:
		server, pane = target.Server, target.Pane
	}
	if server == "" || server == slot.Intent.Server || slot.Intent.Kind != "shell" {
		return ErrBinding
	}
	data, err := api.EncodeSessionBinding(b)
	if err != nil {
		return err
	}
	id := api.InstanceID(api.NewUUID())
	if _, err := tx.ExecContext(ctx, `INSERT INTO instance(id,phase,binding,profile,name,group_name,workspace)
		SELECT ?,'active',?,profile,name,group_name,workspace FROM instance WHERE id=?`, id, data, slot.Instance); err != nil {
		return err
	}
	if err := bindRecoveryInstance(ctx, tx, slot, id); err != nil {
		return err
	}
	return changedRecoverySession(tx.ExecContext(ctx, `UPDATE recovery_session SET server=?,pane=?,destination='',live_executor=?,live_surface='shell' WHERE id=?`,
		server, pane, s.executor, slot.SessionID))
}

func (s *Store) CancelWorkspaceRestore(ctx context.Context, operation string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM workspace_restore WHERE operation=? AND incarnation=? AND bindings IS NULL", operation, s.incarnation)
	return err
}

func (s *Store) PrepareWorkspaceCommit(ctx context.Context, operation string, bindings map[string]api.SessionBinding, destinations map[string]tmux.RecoveryDestination, checkpoint []byte) error {
	body, err := encodeWorkspaceCommit(bindings, destinations)
	if err != nil {
		return err
	}
	return changedRecoverySession(s.db.ExecContext(ctx, `UPDATE workspace_restore SET bindings=?,checkpoint=?
		WHERE operation=? AND incarnation=? AND (bindings IS NULL OR (bindings=? AND checkpoint=?))`, body, checkpoint, operation, s.incarnation, body, checkpoint))
}

func (s *Store) PendingWorkspaceCommit(ctx context.Context) (string, map[string]api.SessionBinding, map[string]tmux.RecoveryDestination, []byte, error) {
	var op string
	var raw, checkpoint []byte
	err := s.db.QueryRowContext(ctx, "SELECT operation,bindings,checkpoint FROM workspace_restore WHERE singleton=1 AND incarnation=?", s.incarnation).Scan(&op, &raw, &checkpoint)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, nil, nil, nil
	}
	if err != nil || len(raw) == 0 {
		return op, nil, nil, nil, err
	}
	var prepared workspaceCommit
	if err := strictjson.Decode(raw, &prepared); err != nil {
		return op, nil, nil, nil, err
	}
	bindings := make(map[string]api.SessionBinding, len(prepared.Bindings))
	for key, encoded := range prepared.Bindings {
		b, err := api.DecodeSessionBinding(encoded)
		if err != nil {
			return op, nil, nil, nil, err
		}
		bindings[key] = b
	}
	return op, bindings, prepared.Destinations, checkpoint, nil
}
