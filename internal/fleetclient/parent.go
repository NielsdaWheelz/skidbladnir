package fleetclient

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// A committed edit can outlive either destination settlement or former-parent cleanup.
type ParentEditResult struct {
	PendingGrant      *api.ParentGrant
	CleanupFailure    *Failure
	SettlementFailure *Failure
}

func (client *Client) checkBranchWriter(ctx context.Context, machine string) *Failure {
	target, ok := client.peerByMachine(machine)
	if !ok {
		return Failed("machine_unknown", "not_sent").Error
	}
	result := client.call(ctx, target, "branch_capability", "", nil)
	if !result.OK {
		return result.Error
	}
	if result.Value.(int) != api.BranchProtocol {
		return &Failure{Code: "BranchProtocolMismatch", Dispatch: "not_sent", Message: target.Label + " needs an upgrade for session branches."}
	}
	return nil
}

func (client *Client) parentSlot(ctx context.Context, operation string, body any) (api.ParentSlot, *Failure) {
	hub := client.hubTarget()
	var data []byte
	if body != nil {
		data, _ = json.Marshal(body)
	}
	result := client.call(ctx, peer{Target: hub}, operation, "", data)
	if !result.OK {
		return api.ParentSlot{}, result.Error
	}
	return result.Value.(api.ParentSlot), nil
}

// The hub slot serializes nonblank moves. A clear can only shorten an ancestor
// chain, so a walk to a proven root remains sufficient while the grant is held.
func (client *Client) checkAncestors(ctx context.Context, edit api.ParentEdit) *Failure {
	seen := map[api.SessionRef]bool{edit.Child: true}
	hosts := map[string]bool{edit.Child.Machine: true, edit.Parent.Machine: true}
	for next := edit.Parent; next != nil; {
		if !hosts[next.Machine] {
			if failure := client.checkBranchWriter(ctx, next.Machine); failure != nil {
				return failure
			}
			hosts[next.Machine] = true
		}
		result := client.branch(ctx, *next, api.BranchRequest{Action: "inspect"})
		if !result.OK {
			return result.Error
		}
		node := result.Value.(api.BranchNode)
		current := api.SessionRef{Machine: next.Machine, TmuxID: node.Target.TmuxID, IdentityToken: node.Target.IdentityToken}
		if current != *next && !slices.Contains(node.Previous, *next) {
			return Failed("BranchUnresolved", "not_sent").Error
		}
		// The chosen destination must still be the exact lifetime that was reviewed.
		if next == edit.Parent && current != *next {
			return Failed("BranchChanged", "not_sent").Error
		}
		if seen[current] {
			return &Failure{Code: "BranchCycle", Dispatch: "not_sent", Message: "a session cannot be placed beneath itself or its descendants."}
		}
		seen[current] = true
		next = node.Relationship.Parent
	}
	return nil
}

func pendingParentEdit(grant *api.ParentGrant) Result {
	return Result{Error: &Failure{Code: "ParentEditPending", Dispatch: "not_sent", PendingGrant: grant, Message: "another parent change needs settlement."}}
}

func (client *Client) editStatus(ctx context.Context, edit api.ParentEdit) (api.ParentEditReceipt, *Failure) {
	r := client.branch(ctx, edit.Child, api.BranchRequest{Action: "edit-status", ID: edit.ID})
	if !r.OK {
		return api.ParentEditReceipt{}, r.Error
	}
	receipt := r.Value.(api.ParentEditReceipt)
	if receipt.Edit != nil && !receipt.Edit.Equal(edit) {
		return receipt, Failed("BranchChanged", "not_sent").Error
	}
	if receipt.Disposition == api.ParentEditUnresolved {
		return receipt, Failed("BranchUnresolved", "unknown").Error
	}
	return receipt, nil
}

func (client *Client) setParent(ctx context.Context, edit api.ParentEdit) Result {
	if failure := client.checkBranchWriter(ctx, edit.Child.Machine); failure != nil {
		return Result{Error: failure}
	}
	// Read the slot generation before looking up the decision. An earlier
	// client may otherwise settle this edit between the read and a new CAS,
	// acquiring a second grant for a child that already decided the first.
	var slot api.ParentSlot
	var slotFailure *Failure
	if edit.Parent != nil {
		slot, slotFailure = client.parentSlot(ctx, "parent_slot", nil)
	}
	receipt, failure := client.editStatus(ctx, edit)
	if failure != nil {
		return Result{Error: failure}
	}
	if receipt.Disposition != api.ParentEditUnseen {
		return client.finishParentEdit(ctx, edit, receipt, nil)
	}
	var grant *api.ParentGrant
	var reservation *api.BranchReservation
	if edit.Parent != nil {
		if edit.Child.Machine != edit.Parent.Machine {
			if failure := client.checkBranchWriter(ctx, edit.Parent.Machine); failure != nil {
				return Result{Error: failure}
			}
		}
		if slotFailure != nil {
			return Result{Error: slotFailure}
		}
		if slot.Grant == nil {
			wanted := api.ParentGrant{Epoch: slot.Epoch, Generation: slot.Generation, Edit: edit}
			slot, failure = client.parentSlot(ctx, "parent_acquire", wanted)
			if failure != nil {
				// The CAS may have succeeded despite losing its reply, or a
				// different writer won it. Never send the acquisition again.
				current, readFailure := client.parentSlot(ctx, "parent_slot", nil)
				if readFailure != nil || current.Grant == nil || !current.Grant.Edit.Equal(edit) {
					// A competing client can acquire and settle this very edit
					// after our first status read but before this CAS.
					if known, err := client.editStatus(ctx, edit); err == nil && known.Disposition != api.ParentEditUnseen {
						return client.finishParentEdit(ctx, edit, known, nil)
					}
					if readFailure != nil || current.Grant == nil {
						return Result{Error: failure}
					}
				}
				slot = current
			}
		}
		grant = slot.Grant
		if grant == nil {
			return Failed("BranchUnresolved", "not_sent")
		}
		if !grant.Edit.Equal(edit) {
			return pendingParentEdit(grant)
		}
		if failure := client.checkAncestors(ctx, edit); failure != nil {
			return client.abortParentEdit(ctx, edit, grant, failure)
		}
		r := client.branch(ctx, *edit.Parent, api.BranchRequest{Action: "reserve", ID: edit.ID, Machine: edit.Child.Machine, Grant: grant})
		if !r.OK {
			return client.abortParentEdit(ctx, edit, grant, r.Error)
		}
		value := r.Value.(api.BranchReservation)
		reservation = &value
	}
	decided := client.branch(ctx, edit.Child, api.BranchRequest{Action: "set-parent", Edit: &edit, Grant: grant, Reservation: reservation})
	if !decided.OK {
		if grant == nil && decided.Error.Dispatch == "not_sent" {
			return decided
		}
		return client.abortParentEdit(ctx, edit, grant, decided.Error)
	}
	return client.finishParentEdit(ctx, edit, decided.Value.(api.ParentEditReceipt), nil)
}

// A missing reply never proves the child stayed put. Even a request still in
// transit is fenced by a durable abort before its reservation can be canceled.
func (client *Client) abortParentEdit(ctx context.Context, edit api.ParentEdit, grant *api.ParentGrant, cause *Failure) Result {
	decided := client.settleBranch(ctx, edit.Child, api.BranchRequest{Action: "abort-edit", Edit: &edit, Grant: grant})
	if decided.OK {
		return client.finishParentEdit(ctx, edit, decided.Value.(api.ParentEditReceipt), cause)
	}
	receipt, failure := client.editStatus(ctx, edit)
	if failure != nil || receipt.Disposition == api.ParentEditUnseen {
		return Failed("BranchUnresolved", "unknown")
	}
	return client.finishParentEdit(ctx, edit, receipt, cause)
}

// An explicit decision about a named predecessor may fence unseen work. A
// different grant, including a later generation for the same child, is never touched.
func (client *Client) settlePredecessor(ctx context.Context, grant api.ParentGrant) Result {
	slot, failure := client.parentSlot(ctx, "parent_slot", nil)
	if failure != nil {
		return Result{Error: failure}
	}
	if slot.Settles(grant) {
		// The slot acknowledges retirement independently of the edit verdict and former-parent cleanup.
		return success(ParentEditResult{})
	}
	if slot.Grant == nil || !slot.Grant.Equal(grant) {
		return Failed("BranchChanged", "not_sent")
	}
	edit := grant.Edit
	if failure := client.checkBranchWriter(ctx, edit.Child.Machine); failure != nil {
		return Result{Error: failure}
	}
	receipt, failure := client.editStatus(ctx, edit)
	if failure != nil {
		return Result{Error: failure}
	}
	var result Result
	if receipt.Disposition == api.ParentEditUnseen {
		result = client.abortParentEdit(ctx, edit, &grant, nil)
	} else {
		result = client.finishParentEdit(ctx, edit, receipt, nil)
	}
	if !result.OK && result.Error.Code == "ParentEditAborted" {
		return success(ParentEditResult{})
	}
	return result
}

func (client *Client) settleParentGrant(ctx context.Context, grant api.ParentGrant, receipt api.ParentEditReceipt) *Failure {
	slot, failure := client.parentSlot(ctx, "parent_slot", nil)
	if failure != nil {
		return failure
	}
	if slot.Settles(grant) {
		return nil
	}
	if slot.Epoch != grant.Epoch {
		return Failed("BranchUnresolved", "unknown").Error
	}
	if slot.Grant == nil || !slot.Grant.Equal(grant) {
		return Failed("BranchChanged", "not_sent").Error
	}
	if failure := client.checkBranchWriter(ctx, grant.Edit.Parent.Machine); failure != nil {
		return failure
	}
	completed := client.settleBranch(ctx, *grant.Edit.Parent, api.BranchRequest{Action: "complete", ID: grant.Edit.ID, Receipt: &receipt})
	if !completed.OK {
		return completed.Error
	}
	slot, failure = client.parentSlot(ctx, "parent_settle", api.ParentSettlement{Grant: grant, Child: receipt, Destination: completed.Value.(api.BranchReservation)})
	if failure == nil {
		if slot.Settles(grant) {
			return nil
		}
		failure = Failed("BranchUnresolved", "unknown").Error
	}
	if latest, readFailure := client.parentSlot(ctx, "parent_slot", nil); readFailure == nil && latest.Settles(grant) {
		return nil
	}
	return failure
}

func (client *Client) finishParentEdit(ctx context.Context, edit api.ParentEdit, receipt api.ParentEditReceipt, cause *Failure) Result {
	if receipt.Edit == nil || !receipt.Edit.Equal(edit) || receipt.Disposition != api.ParentEditCommitted && receipt.Disposition != api.ParentEditAborted {
		return Failed("BranchUnresolved", "unknown")
	}
	var outcome ParentEditResult
	if edit.Parent != nil {
		if receipt.Grant == nil || !receipt.Grant.Edit.Equal(edit) {
			return Failed("BranchUnresolved", "unknown")
		}
		outcome.SettlementFailure = client.settleParentGrant(ctx, *receipt.Grant, receipt)
		if outcome.SettlementFailure != nil {
			outcome.PendingGrant = receipt.Grant
		}
	}
	if receipt.Disposition == api.ParentEditAborted {
		if outcome.SettlementFailure != nil {
			return Result{Error: &Failure{Code: "ParentEditPending", Dispatch: "not_sent", ParentEditAborted: true, PendingGrant: receipt.Grant, Message: "parent change aborted; settlement is pending."}}
		}
		if cause != nil {
			rejected := *cause
			rejected.Dispatch = "not_sent"
			rejected.ParentEditAborted = true
			return Result{Error: &rejected}
		}
		return Result{Error: &Failure{Code: "ParentEditAborted", Dispatch: "not_sent", ParentEditAborted: true}}
	}
	if edit.Expected.Parent != nil {
		r := client.branch(ctx, edit.Child, api.BranchRequest{Action: "inspect"})
		if !r.OK {
			outcome.CleanupFailure = r.Error
		} else {
			node := r.Value.(api.BranchNode)
			current := api.SessionRef{Machine: edit.Child.Machine, TmuxID: node.Target.TmuxID, IdentityToken: node.Target.IdentityToken}
			if current != edit.Child && !slices.Contains(node.Previous, edit.Child) {
				outcome.CleanupFailure = Failed("BranchUnresolved", "not_sent").Error
			} else {
				node.Relationship = edit.Expected
				outcome.CleanupFailure = client.unlinkFromParent(ctx, current, node)
			}
		}
	}
	return success(outcome)
}
