package api

// ParentSlot identifies the one fleet-wide generation that can change an
// existing edge to a nonblank parent. Settlement advances the generation.
type ParentSlot struct {
	Epoch      string       `json:"epoch"`
	Generation uint64       `json:"generation"`
	Grant      *ParentGrant `json:"grant"`
}

type ParentSettlement struct {
	Grant       ParentGrant       `json:"grant"`
	Child       ParentEditReceipt `json:"child"`
	Destination BranchReservation `json:"destination"`
}
