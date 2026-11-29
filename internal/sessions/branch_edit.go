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
	return (receipt.Disposition == "committed" || receipt.Disposition == "aborted") &&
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
			*grant.Edit.Parent != reservation.Parent || grant.Edit.Child.Machine != reservation.Machine {
			return false
		}
	}
	switch reservation.Disposition {
	case "reserved", "canceled":
		return reservation.Registration == nil
	case "completed":
		edge := reservation.Registration
		return edge != nil && ValidBranchRegistration(*edge) && edge.Revision == reservation.ID &&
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
	if last := store.LastGrant; last != nil {
		if last.Epoch != grant.Epoch || last.Generation > grant.Generation ||
			last.Generation == grant.Generation && !last.Equal(*grant) {
			return false
		}
	}
	store.LastGrant = grant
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
	if grantFailure != nil {
		return nil, grantFailure
	}
	if !store.admitGrant(request.Grant) {
		return nil, branchChanged()
	}
	receipt := api.ParentEditReceipt{Disposition: "aborted", Edit: edit, Grant: request.Grant}
	if request.Action == "set-parent" {
		if claims.Fence != nil {
			return nil, branchChanged()
		}
		observed, err := manager.inspectBranch(ctx, self, store, false)
		if err != nil {
			return nil, err
		}
		if !observed.Relationship.Equal(edit.Expected) || api.SameParent(edit.Parent, observed.Relationship.Parent) {
			return nil, branchChanged()
		}
		if edit.Parent != nil {
			reservation := request.Reservation
			if reservation == nil || reservation.Disposition != "reserved" || reservation.ID != edit.ID ||
				reservation.Parent != *edit.Parent || reservation.Machine != self.Machine ||
				!equalGrant(reservation.Grant, request.Grant) {
				return nil, branchChanged()
			}
		}
		claims.Relationship = &api.Relationship{Parent: edit.Parent, Revision: edit.ID}
		receipt.Disposition = "committed"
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
	disposition := "canceled"
	if receipt := request.Receipt; receipt != nil {
		grant := receipt.Grant
		parent := *grant.Edit.Parent
		if store.current(parent) != self || found && !equalGrant(reservation.Grant, grant) {
			return nil, branchChanged()
		}
		if receipt.Disposition == "committed" {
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
	if edge != nil {
		if edge.Child.Machine != reservation.Machine || store.current(edge.Child) == self {
			return nil, branchChanged()
		}
		disposition = "completed"
	}
	if reservation.Disposition == "completed" || reservation.Disposition == "canceled" {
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
			if !slices.Contains(claims.Children, current) {
				claims.Children = append(claims.Children, current)
			}
		}
		if err := manager.saveBranches(store); err != nil {
			return nil, err
		}
	}
	if request.Receipt != nil {
		return reservation, nil
	}
	return nil, nil
}
