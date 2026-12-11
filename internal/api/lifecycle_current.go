package api

import (
	"errors"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

const (
	CurrentProtocolHeader = "X-Skid-Current"
	CurrentProtocol       = "current/4"
	CurrentPageRows       = 128
	CurrentPageBytes      = 1 << 20
)

type CurrentRevision struct {
	Epoch    string `json:"epoch"`
	Revision uint64 `json:"revision"`
}

// RecoveryCandidate identifies the saved thread observed in a native terminal.
// It is display and reopen evidence. Only the live target addresses the pane.
type RecoveryCandidate struct {
	Thread       string `json:"thread" required:"true"`
	NativeThread string `json:"nativeThread" required:"true"`
	Evidence     string `json:"evidence" required:"true"`
}

// CurrentRow describes one open-intent slot. Only an open state carries a live action.
type CurrentRow struct {
	Slot             RecoverySlotRef      `json:"slot" required:"true"`
	State            RecoveryCurrentState `json:"state" required:"true"`
	Candidate        *RecoveryCandidate   `json:"candidate,omitempty"`
	Scope            *RecoveryScope       `json:"scope,omitempty"`
	Detached         bool                 `json:"detached,omitempty"`
	Name             string               `json:"name" required:"true"`
	Group            string               `json:"group,omitempty"`
	Workspace        string               `json:"workspace,omitempty"`
	StatusThread     string               `json:"statusThread,omitempty"`
	StatusObservedAt time.Time            `json:"statusObservedAt,omitzero"`
	ObservedAt       time.Time            `json:"observed_at" required:"true"`
	Display          *Session             `json:"display,omitempty"` // cached metadata, never an admission witness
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
	if r.StatusThread != "" && (!ValidUUID(r.StatusThread) || r.StatusObservedAt.IsZero()) {
		return false
	}
	if !r.StatusObservedAt.IsZero() && (r.Display == nil || !r.Display.TerminalStatus.Valid()) {
		return false
	}
	if !r.Slot.Valid() || !r.State.Valid() || r.ObservedAt.IsZero() || r.Scope != nil && !r.Scope.Valid() {
		return false
	}
	if c := r.Candidate; c != nil {
		if r.Scope == nil || !ValidUUID(c.Thread) || !ValidUUID(c.NativeThread) {
			return false
		}
		switch c.Evidence {
		case "codex_title":
			if r.Scope.Provider != "Codex" {
				return false
			}
		case "claude_registry":
			if r.Scope.Provider != "Claude" {
				return false
			}
		case "owner_choice":
			if r.Scope.Provider != "Codex" && r.Scope.Provider != "Claude" {
				return false
			}
		default:
			return false
		}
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
	return !r.Detached && r.Display == nil && r.Parent == nil && r.ParentRevision == "" && !r.ParentUnresolved && r.Family == nil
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
	CurrentProtocol string             `json:"currentProtocol,omitempty"` // first page
	ObservedAt      time.Time          `json:"observed_at"`
	ExpiresAt       time.Time          `json:"expires_at"`
	Rows            []CurrentRow       `json:"rows"`
	Next            string             `json:"next,omitempty"`
	Authority       *HostAdvertisement `json:"authority,omitempty"` // first page only
	Profiles        []Profile          `json:"profiles,omitempty"`  // loaded host settings, first page only
}
