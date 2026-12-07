package sessions

import (
	"context"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
)

func validBranchRevision(revision string) bool {
	return revision == api.BaseParentRevision || ValidBranchID(revision)
}

func ValidBranchRelationship(relation api.Relationship) bool {
	return validBranchRevision(relation.Revision) && (relation.Parent == nil || ValidSessionRef(*relation.Parent))
}

func ValidParentEdit(edit api.ParentEdit) bool {
	return ValidBranchID(edit.ID) && ValidSessionRef(edit.Child) && ValidBranchRelationship(edit.Expected) &&
		(edit.Parent == nil || ValidSessionRef(*edit.Parent) && *edit.Parent != edit.Child)
}

func ValidParentGrant(grant api.ParentGrant) bool {
	return ValidBranchID(grant.Epoch) && grant.Generation > 0 && grant.Edit.Parent != nil && ValidParentEdit(grant.Edit)
}

func ValidParentEditReceipt(receipt api.ParentEditReceipt) bool {
	return (receipt.Disposition == api.ParentEditCommitted || receipt.Disposition == api.ParentEditAborted) &&
		receipt.Edit != nil && ValidParentEdit(*receipt.Edit) &&
		(receipt.Edit.Parent == nil && receipt.Grant == nil ||
			receipt.Grant != nil && ValidParentGrant(*receipt.Grant) && receipt.Grant.Edit.Equal(*receipt.Edit))
}

func ValidBranchRegistration(edge api.BranchRegistration) bool {
	return ValidSessionRef(edge.Child) && validBranchRevision(edge.Revision)
}

func ValidBranchReservation(reservation api.BranchReservation) bool {
	if _, err := machine.Parse(reservation.Machine); err != nil ||
		!ValidBranchID(reservation.ID) || !ValidSessionRef(reservation.Parent) {
		return false
	}
	if grant := reservation.Grant; grant != nil {
		if !ValidParentGrant(*grant) || grant.Edit.ID != reservation.ID ||
			*grant.Edit.Parent != reservation.Parent || grant.Edit.Child.Machine != reservation.Machine ||
			reservation.BirthRevision != "" {
			return false
		}
	}
	revision := reservation.ID
	if reservation.BirthRevision != "" {
		if reservation.BirthRevision != api.BaseParentRevision {
			return false
		}
		revision = reservation.BirthRevision
	}
	switch reservation.Disposition {
	case api.BranchReserved, api.BranchCanceled:
		return reservation.Registration == nil
	case api.BranchCompleted:
		edge := reservation.Registration
		return edge != nil && ValidBranchRegistration(*edge) && edge.Revision == revision &&
			edge.Child.Machine == reservation.Machine &&
			(reservation.Grant == nil || edge.Child == reservation.Grant.Edit.Child)
	default:
		return false
	}
}

func equalGrant(a, b *api.ParentGrant) bool {
	return a == nil && b == nil || a != nil && b != nil && a.Equal(*b)
}

func (store branchStore) current(ref api.SessionRef) api.SessionRef {
	if ref.Machine != "" {
		if current, ok := store.Restored[ref.IdentityToken]; ok && current.Machine == ref.Machine {
			return current
		}
	}
	return ref
}

// A once-verified grant may reach this gate after other work has finished.
// A new epoch requires recovery of uninterrupted authority, not a new token.
func (store *branchStore) admitGrant(grant *api.ParentGrant) bool {
	if grant == nil {
		return true
	}
	if last := store.GrantFence; last != nil {
		if last.Epoch != grant.Epoch || last.Generation > grant.Generation ||
			last.Generation == grant.Generation && (last.ID != grant.Edit.ID || !last.Edit.Equal(grant.Edit)) {
			return false
		}
	}
	store.GrantFence = &branchGrantFence{Epoch: grant.Epoch, Generation: grant.Generation, ID: grant.Edit.ID, Edit: &grant.Edit}
	return true
}

func (manager *Manager) decideParentEdit(ctx context.Context, store branchStore, claims *branchClaims, self api.SessionRef, request api.BranchRequest, grantFailure error) (any, error) {
	edit := request.Edit
	if edit.Child != self && (request.Action != "abort-edit" || store.current(edit.Child) != self) {
		return nil, branchChanged()
	}
	for _, node := range store.Nodes {
		if receipt, ok := node.Edits[edit.ID]; ok {
			if receipt.Edit.Equal(*edit) && equalGrant(receipt.Grant, request.Grant) {
				return receipt, nil
			}
			return nil, branchChanged()
		}
	}
	receipt := api.ParentEditReceipt{Disposition: api.ParentEditAborted, Edit: edit, Grant: request.Grant}
	if request.Action == "set-parent" {
		if grantFailure != nil {
			return nil, grantFailure
		}
		if !store.admitGrant(request.Grant) || claims.Fence != nil {
			return nil, branchChanged()
		}
		observed, err := manager.inspectBranch(ctx, self.Address(), self.IdentityToken, store)
		if err != nil {
			return nil, err
		}
		if !observed.Relationship.Equal(edit.Expected) || api.SameParent(edit.Parent, observed.Relationship.Parent) {
			return nil, branchChanged()
		}
		if edit.Parent != nil {
			reservation := request.Reservation
			if reservation == nil || reservation.Disposition != api.BranchReserved || reservation.ID != edit.ID ||
				reservation.Parent != *edit.Parent || reservation.Machine != self.Machine ||
				!equalGrant(reservation.Grant, request.Grant) {
				return nil, branchChanged()
			}
		}
		claims.Relationship = &api.Relationship{Parent: edit.Parent, Revision: edit.ID}
		receipt.Disposition = api.ParentEditCommitted
	}
	if claims.Edits == nil {
		claims.Edits = map[string]api.ParentEditReceipt{}
	}
	claims.Edits[edit.ID] = receipt
	if err := manager.saveBranches(store); err != nil {
		return nil, err
	}
	return receipt, nil
}

func (manager *Manager) completeBranch(store branchStore, claims *branchClaims, self api.SessionRef, request api.BranchRequest) (any, error) {
	reservation, found := claims.Reservations[request.ID]
	edge := request.Registration
	disposition := api.BranchCanceled
	if receipt := request.Receipt; receipt != nil {
		grant := receipt.Grant
		parent := *grant.Edit.Parent
		if store.current(parent) != self || found && !equalGrant(reservation.Grant, grant) {
			return nil, branchChanged()
		}
		if receipt.Disposition == api.ParentEditCommitted {
			edge = &api.BranchRegistration{Child: grant.Edit.Child, Revision: grant.Edit.ID}
		} else if !found {
			// An abort fences even a reservation that has not arrived yet.
			reservation = api.BranchReservation{ID: request.ID, Parent: parent, Machine: grant.Edit.Child.Machine, Grant: grant}
			found = true
		}
	} else if reservation.Grant != nil {
		return nil, branchChanged()
	}
	if !found {
		if edge == nil && request.Receipt == nil {
			return nil, manager.cancelUndelivered(store, claims, request.ID)
		}
		return nil, branchChanged()
	}
	if reservation.BirthRevision != "" {
		proof := request.Expected
		if proof == nil || edge == nil || edge.Revision != reservation.BirthRevision ||
			proof.BirthAdmission != reservation.ID || proof.Relationship.Revision != reservation.BirthRevision ||
			proof.Relationship.Parent == nil || store.current(*proof.Relationship.Parent) != self ||
			proof.Target.TmuxID != edge.Child.TmuxID || proof.Target.IdentityToken != edge.Child.IdentityToken {
			return nil, branchUnresolved()
		}
	} else if edge != nil && edge.Revision != reservation.ID {
		return nil, branchChanged()
	}
	if edge != nil {
		if edge.Child.Machine != reservation.Machine || store.current(edge.Child) == self {
			return nil, branchChanged()
		}
		disposition = api.BranchCompleted
	}
	if reservation.Disposition == api.BranchCompleted || reservation.Disposition == api.BranchCanceled {
		if reservation.Disposition != disposition ||
			(edge != nil && (reservation.Registration == nil || *edge != *reservation.Registration)) {
			return nil, branchChanged()
		}
	} else {
		reservation.Disposition = disposition
		reservation.Registration = edge
		if claims.Reservations == nil {
			claims.Reservations = map[string]api.BranchReservation{}
		}
		claims.Reservations[request.ID] = reservation
		if edge != nil {
			current := api.BranchRegistration{Child: store.current(edge.Child), Revision: edge.Revision}
			if !slices.Contains(claims.Retiring, current) && !slices.Contains(claims.Children, current) {
				claims.Children = append(claims.Children, current)
			}
		}
		claims.Retiring = slices.DeleteFunc(claims.Retiring, func(edge api.BranchRegistration) bool {
			return !canRegister(store, claims, edge)
		})
		if err := manager.saveBranches(store); err != nil {
			return nil, err
		}
	}
	if request.Receipt != nil {
		return reservation, nil
	}
	return nil, nil
}

func (manager *Manager) retireBranchRegistration(store branchStore, claims *branchClaims, generation api.BranchRegistration) error {
	index := slices.Index(claims.Children, generation)
	if index >= 0 {
		claims.Children = slices.Delete(claims.Children, index, index+1)
	}
	// A child can clear a committed edge before the destination has recorded
	// completion. Remember this exact retirement until that reservation settles.
	generation.Child = store.current(generation.Child)
	pending := canRegister(store, claims, generation) && !slices.Contains(claims.Retiring, generation)
	if pending {
		claims.Retiring = append(claims.Retiring, generation)
	}
	if index >= 0 || pending {
		return manager.saveBranches(store)
	}
	return nil
}

func canRegister(store branchStore, claims *branchClaims, generation api.BranchRegistration) bool {
	for _, reservation := range claims.Reservations {
		if reservation.Disposition != api.BranchReserved || reservation.Machine != generation.Child.Machine {
			continue
		}
		revision := reservation.ID
		if reservation.BirthRevision != "" {
			revision = reservation.BirthRevision
		}
		if revision == generation.Revision &&
			(reservation.Grant == nil || store.current(reservation.Grant.Edit.Child) == generation.Child) {
			return true
		}
	}
	return false
}
