package lifecycle

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// Project one store revision without probing processes, catalogs or peers.
// A surviving surface remains attachable even when its recovery is unknown.
func (s *Store) ReadCurrent(ctx context.Context) (uint64, []api.CurrentRow, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback()
	var revision uint64
	if err := tx.QueryRowContext(ctx, "SELECT view_revision FROM meta WHERE singleton=1").Scan(&revision); err != nil {
		return 0, nil, err
	}
	slots, err := recoverySessions(ctx, tx)
	if err != nil {
		return 0, nil, err
	}
	live, err := s.readLiveRows(ctx, tx)
	if err != nil {
		return 0, nil, err
	}
	byInstance := make(map[api.InstanceID]LiveRow, len(live))
	for _, row := range live {
		byInstance[row.Target.Address.Instance] = row
	}
	rows := make([]api.CurrentRow, 0, len(slots))
	familyRows := make(map[api.RecoverySessionID]int)
	for _, slot := range slots {
		active, ok := byInstance[slot.Instance]
		if slot.Close.Valid() {
			if ok {
				rows = append(rows, api.CurrentRow{
					Slot: slot.RecoverySlotRef, Name: cmp.Or(active.Name, "terminal"), Workspace: active.Workspace, Group: active.Group,
					ObservedAt: time.UnixMilli(slot.ObservedAt).UTC(),
					State:      api.RecoveryCurrentState{Kind: "unverified", Operation: &slot.Close, Reason: "close_unverified"},
				})
			}
			continue
		}
		row := active.CurrentRow
		intent := slot.Intent
		if !ok || active.Phase != "active" || slot.LiveExecutor != s.executor {
			name := filepath.Base(intent.CWD)
			if intent.CWD == "" {
				name = "session"
			}
			row = api.CurrentRow{Name: name, Workspace: intent.CWD}
			if slot.Instance != "" {
				err := tx.QueryRowContext(ctx, `SELECT coalesce(nullif(name,''),?),group_name FROM instance WHERE id=?`,
					row.Name, slot.Instance).Scan(&row.Name, &row.Group)
				if err != nil {
					return 0, nil, err
				}
			}
			state, err := pendingRecoveryState(ctx, tx, slot)
			if err != nil {
				return 0, nil, err
			}
			row.State = state
		} else {
			readiness := api.RecoveryNeedsChoice
			switch {
			case intent.Kind == "shell":
				readiness = api.RecoveryReady
			case intent.Reason == "" && intent.AppThread != "":
				readiness = api.RecoveryReady
			case slot.canChooseProfileSettings():
				readiness = api.RecoveryNeedsChoice
			case slot.ManagedOwnerHome || intent.SettingsData == "":
				readiness = api.RecoveryCannotOpen
			}
			row.State = api.RecoveryCurrentState{Kind: "open", Target: &active.Target, Surface: slot.LiveSurface, Readiness: readiness, Reason: intent.Reason}
			family, err := s.familyMembership(ctx, tx, active.Target)
			switch {
			case errors.Is(err, ErrFamilyPending), errors.Is(err, ErrFamilyChanged):
				row.ParentUnresolved = true
			case err != nil:
				return 0, nil, err
			default:
				row.Family = &api.CurrentFamily{Parent: family.Parent, Children: family.Children}
				if family.Parent == nil {
					row.ParentRevision = family.Revision
				} else {
					row.ParentUnresolved = true
				}
				familyRows[slot.SessionID] = len(rows)
			}
		}
		row.Slot = slot.RecoverySlotRef
		row.ObservedAt = time.UnixMilli(slot.ObservedAt).UTC()
		scope := api.RecoveryScope{Profile: intent.Profile, Provider: intent.Provider, Account: intent.Account}
		if scope.Valid() {
			row.Scope = &scope
			if intent.Kind == "native" && intent.AppThread != "" {
				row.Candidate = &api.RecoveryCandidate{Thread: intent.AppThread, NativeThread: intent.NativeThread, Evidence: intent.Evidence}
			}
		}
		rows = append(rows, row)
	}
	for i := range rows {
		row := &rows[i]
		if row.Family == nil || row.Family.Parent == nil {
			continue
		}
		link := *row.Family.Parent
		j, ok := familyRows[link.Session.SessionID]
		if !ok || link.Session.Host != s.host || link.Session.Enrollment != s.enrollment {
			continue
		}
		parent := &rows[j]
		child := api.SessionAddress{Host: s.host, Enrollment: s.enrollment, SessionID: row.Slot.SessionID}
		if slices.Contains(parent.Family.Children, api.FamilyLink{Session: child, Revision: link.Revision}) {
			row.Parent, row.ParentRevision, row.ParentUnresolved = parent.State.Target, link.Revision, false
		}
	}
	return revision, rows, nil
}

// The public offer needs a captured process identity. Actual dispatch checks
// its exit and the exact reserved destination again.
func (slot recoverySession) canChooseProfileSettings() bool {
	i := slot.Intent
	return i.Kind == "native" && i.Reason != "" && i.SettingsData == "" && i.Profile != "" && i.Account != "" &&
		slot.NativePID > 0 && slot.NativeStart != "" && slot.HostBoot != ""
}

func pendingRecoveryState(ctx context.Context, tx *sql.Tx, slot recoverySession) (api.RecoveryCurrentState, error) {
	var key api.OperationKey
	var phase api.LaunchPhase
	err := tx.QueryRowContext(ctx, `SELECT o.incarnation,o.id,o.phase FROM recovery_session r JOIN operation o ON
		o.kind='launch' AND (o.instance=r.instance OR o.phase='refused' AND `+recoveryChoiceForSlot+`)
		WHERE r.id=? AND o.phase IN ('reserved','dispatching','unresolved','partial','refused','canceled')
		ORDER BY o.instance=r.instance DESC,o.revision DESC,o.id LIMIT 1`, slot.SessionID).Scan(&key.Incarnation, &key.ID, &phase)
	if err == nil && !key.Valid() {
		return api.RecoveryCurrentState{}, ErrBinding
	}
	refused := false
	if err == nil {
		switch phase {
		case api.LaunchReserved, api.LaunchDispatching:
			return api.RecoveryCurrentState{Kind: "opening", Operation: &key}, nil
		case api.LaunchRefused, api.LaunchCanceled:
			refused = true
		default:
			return api.RecoveryCurrentState{Kind: "unverified", Operation: &key, Reason: "conversation_or_writer_unverified"}, nil
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return api.RecoveryCurrentState{}, err
	}
	if slot.canChooseProfileSettings() && slot.Destination != "" {
		allowed, err := recoverySessionAllows(ctx, tx, slot.RecoverySlotRef, chooseRecoveryGuard)
		if err != nil {
			return api.RecoveryCurrentState{}, err
		}
		if allowed {
			return api.RecoveryCurrentState{Kind: "choose", Reason: "choose_reopen_settings"}, nil
		}
	}
	if refused {
		if slot.Intent.SettingsData != "" && !slot.ManagedOwnerHome {
			return api.RecoveryCurrentState{Kind: "choose", Reason: "reopen_not_admitted"}, nil
		}
		return api.RecoveryCurrentState{Kind: "blocked", Reason: "reopen_not_admitted"}, nil
	}
	if slot.PaneMissing && slot.Destination == "" {
		return api.RecoveryCurrentState{Kind: "choose", Reason: "pane_disappeared_without_removal_proof"}, nil
	}
	if slot.Intent.Reason != "" {
		if slot.Intent.Kind != "unclassified" && slot.Intent.Settings == "" && slot.Intent.SettingsData == "" {
			return api.RecoveryCurrentState{Kind: "blocked", Reason: "original_launch_settings_unverified"}, nil
		}
		if slot.ManagedOwnerHome {
			return api.RecoveryCurrentState{Kind: "blocked", Reason: slot.Intent.Reason}, nil
		}
		return api.RecoveryCurrentState{Kind: "choose", Reason: slot.Intent.Reason}, nil
	}
	if slot.Intent.Kind == "native" && slot.Instance != "" && slot.Destination == "" {
		var ended bool
		if err := tx.QueryRowContext(ctx, `SELECT phase='ended' AND coalesce(exit_proof,'')<>'' FROM instance WHERE id=?`, slot.Instance).Scan(&ended); err != nil {
			return api.RecoveryCurrentState{}, err
		}
		if ended {
			return api.RecoveryCurrentState{Kind: "blocked", Reason: "recovery_layout_unavailable"}, nil
		}
	}
	return api.RecoveryCurrentState{Kind: "blocked", Reason: "checking_session_custody"}, nil
}
