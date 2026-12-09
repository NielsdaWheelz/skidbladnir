package lifecycle

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// The provider can receive this launch's frozen brief only through its original
// writer and derived input key. Commit the attempt before calling the worker.
// A lost reply can then be resolved from the delivery owner's receipt.
func (s LaunchService) ClaimFirstInput(ctx context.Context, owner string, key api.OperationKey) (api.LifecycleLaunchReceipt, string, bool, error) {
	var brief string
	var selectedLogin bool
	receipt, err := s.updateFirstInput(ctx, owner, key, func(record launchRecord, v *api.LifecycleLaunchReceipt) (bool, error) {
		if v.FirstInput.Admission.Kind() != "reserved" {
			return false, nil
		}
		command, err := api.DecodeCreateCommand(record.request)
		if err != nil {
			return false, err
		}
		selection, err := selectCreate(command)
		if err != nil || selection.options.ManagedBrief == "" {
			return false, ErrLaunchCommand
		}
		brief, selectedLogin = selection.options.ManagedBrief, selection.options.RunAs.UsesSelectedLogin()
		v.FirstInput.Admission = api.UncertainAdmission("awaiting_first_input_receipt")
		return true, nil
	})
	return receipt, brief, selectedLogin, err
}

func (s LaunchService) FinishFirstInput(ctx context.Context, owner string, key api.OperationKey, input api.OrchestrationReceipt) (api.LifecycleLaunchReceipt, error) {
	return s.updateFirstInput(ctx, owner, key, func(_ launchRecord, v *api.LifecycleLaunchReceipt) (bool, error) {
		if v.FirstInput.Subject != input.Subject {
			return false, ErrLaunchConflict
		}
		if v.FirstInput.Admission.Reason() != "awaiting_first_input_receipt" {
			return false, nil
		}
		v.FirstInput = &input
		return true, nil
	})
}

func (s LaunchService) updateFirstInput(ctx context.Context, owner string, key api.OperationKey, change func(launchRecord, *api.LifecycleLaunchReceipt) (bool, error)) (out api.LifecycleLaunchReceipt, err error) {
	err = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		if err := s.Store.checkMutation(ctx, tx, key.Incarnation); err != nil {
			return err
		}
		row, err := readLaunch(tx.QueryRowContext(ctx, selectLaunch, key.Incarnation, key.ID))
		if err != nil {
			return err
		}
		if row.owner != owner {
			return ErrLaunchOwner
		}
		out, err = launchReceipt(key, row)
		if err != nil || out.Phase != api.LaunchOpened || out.FirstInput == nil {
			return err
		}
		changed, err := change(row, &out)
		if err != nil || !changed {
			return err
		}
		encoded, err := api.EncodeJSON(out)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE operation SET receipt=?,revision=revision+1 WHERE incarnation=? AND id=?", encoded, key.Incarnation, key.ID)
		return err
	})
	return out, err
}

// FirstInput observes the launch's own refusal or reservation before a delivery
// exists. Match the full saved address and original claimant at this boundary.
func (s LaunchService) FirstInput(ctx context.Context, subject api.OrchestrationSubject, claimant string) (api.OrchestrationAdmission, error) {
	var none api.OrchestrationAdmission
	if subject.Kind() != "input" || !subject.Valid() {
		return none, sql.ErrNoRows
	}
	var owner string
	var body []byte
	err := s.Store.db.QueryRowContext(ctx, `SELECT owner,receipt FROM operation
		WHERE incarnation=? AND kind='launch' AND json_extract(CAST(receipt AS TEXT), '$.firstInput.subject.key.id')=?`,
		subject.Key().Incarnation, subject.Key().ID).Scan(&owner, &body)
	if err != nil {
		return none, err
	}
	var receipt api.LifecycleLaunchReceipt
	if err := json.Unmarshal(body, &receipt); err != nil {
		return none, err
	}
	if receipt.FirstInput == nil || receipt.FirstInput.Subject != subject || api.ManagedLaunchInputKey(receipt.Operation) != subject.Key() {
		return none, sql.ErrNoRows
	}
	if claimant == "" || owner != claimant {
		return none, ErrLaunchOwner
	}
	return receipt.FirstInput.Admission, nil
}
