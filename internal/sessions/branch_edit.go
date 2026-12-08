package sessions

import (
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
