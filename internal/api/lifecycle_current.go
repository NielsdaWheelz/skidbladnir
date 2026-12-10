package api

import (
	"errors"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

const (
	CurrentProtocolHeader = "X-Skid-Current"
	CurrentProtocol       = "current/2"
	CurrentPageRows       = 128
	CurrentPageBytes      = 1 << 20
)

type CurrentRevision struct {
	Epoch    string `json:"epoch"`
	Revision uint64 `json:"revision"`
}

// CurrentRow describes one open-intent slot. Only an open state carries a live action.
type CurrentRow struct {
	Slot             RecoverySlotRef      `json:"slot" required:"true"`
	State            RecoveryCurrentState `json:"state" required:"true"`
	Scope            *RecoveryScope       `json:"scope,omitempty"`
	Detached         bool                 `json:"detached,omitempty"`
	Name             string               `json:"name" required:"true"`
	Group            string               `json:"group,omitempty"`
	Workspace        string               `json:"workspace,omitempty"`
	Status           *TerminalStatus      `json:"status,omitempty"`
	ObservedAt       time.Time            `json:"observed_at" required:"true"`
	Display          *Session             `json:"display,omitempty"` // cached metadata, never an admission witness
	ManagedAgent     *Agent               `json:"agent,omitempty"`   // observed writer, outside the durable display
	Parent           *LiveTarget          `json:"parent,omitempty"`
	ParentRevision   string               `json:"parentRevision,omitempty"`
	ParentUnresolved bool                 `json:"parentUnresolved,omitempty"`
	Family           *CurrentFamily       `json:"family,omitempty"`
}

// A snapshot supplies only the local owner's side of each relationship.
type CurrentFamily struct {
	Parent   *FamilyLink  `json:"parent,omitempty"`
	Children []FamilyLink `json:"children,omitempty"`
}

type currentRowWire CurrentRow

func (r CurrentRow) Valid() bool {
	if !r.Slot.Valid() || !r.State.Valid() || r.ObservedAt.IsZero() || r.Scope != nil && !r.Scope.Valid() {
		return false
	}
	if r.State.Kind == "open" {
		if _, owned := r.State.Target.Binding.(OwnedBinding); r.Detached && !owned {
			return false
		}
		if r.Family != nil {
			self := SessionAddress{Host: r.State.Target.Address.Host, Enrollment: r.State.Target.Address.Enrollment, SessionID: r.Slot.SessionID}
			check := func(link FamilyLink) bool { return link.Session != self && link.Session.Valid() && link.Revision != "" }
			if r.Family.Parent != nil && !check(*r.Family.Parent) {
				return false
			}
			for _, child := range r.Family.Children {
				if !check(child) {
					return false
				}
			}
		}
		return true
	}
	return !r.Detached && r.Display == nil && r.ManagedAgent == nil && r.Parent == nil && r.ParentRevision == "" && !r.ParentUnresolved && r.Status == nil && r.Family == nil
}

func (r CurrentRow) MarshalJSON() ([]byte, error) {
	if !r.Valid() {
		return nil, errors.New("invalid current recovery row")
	}
	return EncodeJSON(currentRowWire(r))
}

func (r *CurrentRow) UnmarshalJSON(data []byte) error {
	var wire currentRowWire
	if err := strictjson.Decode(data, &wire); err != nil {
		return err
	}
	if !CurrentRow(wire).Valid() {
		return errors.New("invalid current recovery row")
	}
	*r = CurrentRow(wire)
	return nil
}

type CurrentPage struct {
	CurrentRevision
	CurrentProtocol string                  `json:"currentProtocol,omitempty"` // first page
	ObservedAt      time.Time               `json:"observed_at"`
	ExpiresAt       time.Time               `json:"expires_at"`
	Rows            []CurrentRow            `json:"rows"`
	Next            string                  `json:"next,omitempty"`
	Authority       *LaunchHostCapabilities `json:"authority,omitempty"` // first page only
	Profiles        []Profile               `json:"profiles,omitempty"`  // loaded host settings, first page only
}
