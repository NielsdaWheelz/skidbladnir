package lifecycle

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

// Each value is an exact predecessor instance. An empty id means that the
// checkpoint's session was durably ended and must be omitted.
func (s *Store) BeginWorkspaceRestore(ctx context.Context, operation string, sources map[string]sessions.WorkspacePaneSource) (map[string]api.InstanceID, error) {
	source := make(map[string]api.InstanceID, len(sources))
	if !api.ValidUUID(operation) || len(sources) == 0 {
		return nil, ErrFamilyChanged
	}
	err := closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := s.checkMutation(ctx, tx, s.incarnation); err != nil {
			return err
		}
		var pending bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM instance WHERE phase IN ('reserved','dispatching','unresolved') AND binding IS NULL) OR EXISTS(SELECT 1 FROM parent_participant WHERE phase IN ('prepared','applied'))`).Scan(&pending); err != nil {
			return err
		}
		if pending {
			return ErrFamilyPending
		}
		for pane, saved := range sources {
			tokens := saved.Sessions
			if len(tokens) == 0 {
				return ErrFamilyChanged
			}
			tokenServer := func(token string) string {
				n := strings.LastIndexByte(token, '.')
				if n < 1 {
					return ""
				}
				return token[:n]
			}
			server := tokenServer(tokens[0])
			if server == "" {
				return ErrFamilyChanged
			}
			for _, token := range tokens {
				if tokenServer(token) != server {
					return ErrFamilyChanged
				}
			}
			rows, err := tx.QueryContext(ctx, `SELECT id,phase,exit_proof,kind,json_extract(CAST(binding AS TEXT),'$.value.session') FROM instance WHERE pane_id=? AND server_lifetime=?`, pane, server)
			if err != nil {
				return err
			}
			var found bool
			var token string
			var id api.InstanceID
			for rows.Next() {
				var current api.InstanceID
				var phase, kind string
				var proof sql.NullString
				if err := rows.Scan(&current, &phase, &proof, &kind, &token); err != nil {
					rows.Close()
					return err
				}
				if (kind == "owned") != saved.Owned {
					rows.Close()
					return fmt.Errorf("checkpoint pane %s changed custody kind: %w", pane, ErrFamilyPending)
				}
				if found {
					rows.Close()
					return fmt.Errorf("checkpoint %s has multiple instance generations: %w", token, ErrFamilyPending)
				}
				found = true
				switch {
				case phase == "active":
					id = current
				case phase == "ended" && proof.Valid && proof.String != "":
				default:
					rows.Close()
					return ErrFamilyPending
				}
			}
			if err := errors.Join(rows.Err(), rows.Close()); err != nil {
				return err
			}
			if !found {
				return fmt.Errorf("checkpoint pane %s is not registered: %w", pane, ErrFamilyPending)
			}
			if id != "" {
				if err := checkUnfenced(ctx, tx, id); err != nil {
					return err
				}
				var linked bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM edge WHERE parent=? AND state IN ('reserved','linked')) OR
                    EXISTS(SELECT 1 FROM birth_admission WHERE child_instance=? AND phase='opened') OR
                    EXISTS(SELECT 1 FROM predecessor_parent WHERE child=?) OR EXISTS(SELECT 1 FROM moved_parent WHERE child=? AND parent IS NOT NULL) OR EXISTS(SELECT 1 FROM writer_claim WHERE instance=?) OR EXISTS(SELECT 1 FROM instance WHERE id=? AND profile!='')`, id, id, id, id, id, id).Scan(&linked); err != nil {
					return err
				}
				if linked {
					return fmt.Errorf("checkpoint instance %s still owns a family or writer claim: %w", id, ErrFamilyPending)
				}
			}
			// A moved window retains its physical pane. If its registering
			// session no longer links it, preserve the pane under a saved link.
			if !slices.Contains(tokens, token) {
				token = slices.Min(tokens)
			}
			source[token+"/"+pane] = id
		}
		plan, err := api.EncodeJSON(source)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO workspace_restore(singleton,operation,incarnation,plan) VALUES(1,?,?,?)", operation, s.incarnation, plan)
		return err
	})
	return source, err
}

// FinishWorkspaceRestore records all reopened births and retires all source
// lifetimes before releasing this operation's permit. An interrupted restore
// retains the separate workspace gate across restart.
func (s *Store) FinishWorkspaceRestore(ctx context.Context, operation string, bindings map[string]api.SessionBinding) error {
	err := closeTx(ctx, s.db, func(tx *sql.Tx) error {
		var data []byte
		if err := tx.QueryRowContext(ctx, "SELECT plan FROM workspace_restore WHERE operation=? AND incarnation=?", operation, s.incarnation).Scan(&data); err != nil {
			return err
		}
		source := map[string]api.InstanceID{}
		if err := json.Unmarshal(data, &source); err != nil {
			return err
		}
		remaining := len(bindings)
		for token, id := range source {
			if id == "" {
				continue
			}
			b, ok := bindings[token]
			if !ok {
				return ErrFamilyPending
			}
			priorSession, _, _ := strings.Cut(token, "/") // previously committed single-pane plans used a bare session token.
			switch v := b.(type) {
			case api.OwnedBinding:
				if v.Session == priorSession {
					return ErrFamilyChanged
				}
			case api.ImportedBinding:
				if v.Session == priorSession {
					return ErrFamilyChanged
				}
			default:
				return ErrFamilyChanged
			}
			data, err := api.EncodeSessionBinding(b)
			if err != nil {
				return err
			}
			res, err := tx.ExecContext(ctx, "UPDATE instance SET phase='ended',exit_proof=? WHERE id=? AND phase='active'", "workspace_source_exited/"+operation, id)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return ErrFamilyChanged
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO instance(id,phase,binding,profile,name,group_name,workspace) SELECT ?,'active',?,profile,name,group_name,workspace FROM instance WHERE id=?`, api.NewUUID(), data, id)
			if err != nil {
				return err
			}
			remaining--
		}
		if remaining != 0 {
			return ErrFamilyChanged
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM workspace_restore WHERE operation=? AND incarnation=?", operation, s.incarnation)
		return err
	})
	if err == nil {
		s.publishCurrent(ctx)
	}
	return err
}

// A failed preflight is known not to have launched a workspace or worker.
// The caller must retain the permit after the durable attempted checkpoint.
func (s *Store) CancelWorkspaceRestore(ctx context.Context, operation string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM workspace_restore WHERE operation=? AND incarnation=?", operation, s.incarnation)
	return err
}

// PrepareWorkspaceCommit saves independently verifiable bindings and the
// successor checkpoint before the external checkpoint file is replaced.
func (s *Store) PrepareWorkspaceCommit(ctx context.Context, operation string, bindings map[string]api.SessionBinding, checkpoint []byte) error {
	bound := map[string]json.RawMessage{}
	for source, b := range bindings {
		raw, err := api.EncodeSessionBinding(b)
		if err != nil {
			return err
		}
		bound[source] = raw
	}
	raw, err := api.EncodeJSON(bound)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE workspace_restore SET bindings=?,checkpoint=? WHERE operation=? AND incarnation=? AND (bindings IS NULL OR (bindings=? AND checkpoint=?))`, raw, checkpoint, operation, s.incarnation, raw, checkpoint)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return ErrCloseConflict
	}
	return err
}

func (s *Store) PendingWorkspaceCommit(ctx context.Context) (string, map[string]api.SessionBinding, []byte, error) {
	var op string
	var raw, checkpoint []byte
	err := s.db.QueryRowContext(ctx, "SELECT operation,bindings,checkpoint FROM workspace_restore WHERE singleton=1 AND incarnation=?", s.incarnation).Scan(&op, &raw, &checkpoint)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, nil, nil
	}
	if err != nil || len(raw) == 0 {
		return op, nil, nil, err
	}
	var bound map[string]json.RawMessage
	if err := json.Unmarshal(raw, &bound); err != nil {
		return op, nil, nil, err
	}
	result := map[string]api.SessionBinding{}
	for key, encoded := range bound {
		b, err := api.DecodeSessionBinding(encoded)
		if err != nil {
			return op, nil, nil, err
		}
		result[key] = b
	}
	return op, result, checkpoint, nil
}
