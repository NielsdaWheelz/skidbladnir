package api

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// The managed launch cutover fences old callers before they can reserve a parent.
const BranchProtocol = 3

const (
	BaseParentRevision   = "base"
	ParentEditUnseen     = "unseen"
	ParentEditCommitted  = "committed"
	ParentEditAborted    = "aborted"
	ParentEditUnresolved = "unresolved"
	BranchReserved       = "reserved"
	BranchCompleted      = "completed"
	BranchCanceled       = "canceled"
)

// SessionRef identifies a session across devices and changes to its selected pane.
type SessionRef struct {
	ConversationID string `json:"conversationId,omitempty"`
	Machine        string `json:"machine"`
	TmuxID         string `json:"tmuxId"`
	IdentityToken  string `json:"identityToken"`
}

// SessionRef identifies the lifetime that owns this target, independently of pane selection.
func (target Target) SessionRef(machine string) SessionRef {
	return SessionRef{Machine: machine, ConversationID: target.ConversationID, TmuxID: target.TmuxID, IdentityToken: target.IdentityToken}
}

// Address is the route segment for this reference's session operations.
func (ref SessionRef) Address() string {
	if ref.ConversationID != "" {
		return ref.ConversationID
	}
	return ref.TmuxID
}

// Handle names the session lifetime, independently of the selected pane.
func (ref SessionRef) Handle() string {
	parts := []string{"skid-terminal-handle", ref.Machine, ref.TmuxID, ref.IdentityToken}
	if ref.ConversationID != "" {
		parts = []string{"skid-conversation-handle", ref.Machine, ref.ConversationID}
	}
	encoded, _ := EncodeJSON(parts)
	digest := sha256.Sum256(encoded)
	return "t-" + hex.EncodeToString(digest[:8])
}

func ValidSessionHandle(handle string) bool {
	return len(handle) == 18 && strings.HasPrefix(handle, "t-") && strings.Trim(handle[2:], "0123456789abcdef") == ""
}

type Relationship struct {
	Parent   *SessionRef `json:"parent" required:"true"`
	Revision string      `json:"revision"`
}

func (r Relationship) Equal(other Relationship) bool {
	return r.Revision == other.Revision && SameParent(r.Parent, other.Parent)
}

func SameParent(a, b *SessionRef) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

type BranchRegistration struct {
	Child    SessionRef `json:"child"`
	Revision string     `json:"revision"`
}

type BranchNode struct {
	Target         Target               `json:"target"`
	Name           string               `json:"name"`
	Relationship   Relationship         `json:"relationship"`
	Previous       []SessionRef         `json:"previous,omitempty"`
	BirthAdmission string               `json:"birthAdmission,omitempty"`
	Children       []BranchRegistration `json:"children"`
	Pending        bool                 `json:"pending"` // unresolved direct child admissions
}

type ParentEdit struct {
	ID       string       `json:"id"`
	Child    SessionRef   `json:"child"`
	Expected Relationship `json:"expected"`
	Parent   *SessionRef  `json:"parent" required:"true"`
}

func (e ParentEdit) Equal(other ParentEdit) bool {
	return e.ID == other.ID && e.Child == other.Child && e.Expected.Equal(other.Expected) && SameParent(e.Parent, other.Parent)
}

type ParentGrant struct {
	Epoch      string     `json:"epoch"`
	Generation uint64     `json:"generation"`
	Edit       ParentEdit `json:"edit"`
}

func (g ParentGrant) Equal(other ParentGrant) bool {
	return g.Epoch == other.Epoch && g.Generation == other.Generation && g.Edit.Equal(other.Edit)
}

type ParentEditReceipt struct {
	Disposition string       `json:"disposition"`
	Edit        *ParentEdit  `json:"edit,omitempty"`
	Grant       *ParentGrant `json:"grant,omitempty"`
}

type BranchRequest struct {
	Protocol      int                 `json:"protocol"`
	Action        string              `json:"action"`
	IdentityToken string              `json:"identityToken"`
	ID            string              `json:"id,omitempty"`
	Machine       string              `json:"machine,omitempty"`
	CloseID       string              `json:"closeId,omitempty"`
	Mode          string              `json:"mode,omitempty"`
	Expected      *BranchNode         `json:"expected,omitempty"`
	Registration  *BranchRegistration `json:"registration,omitempty"`
	Edit          *ParentEdit         `json:"edit,omitempty"`
	Grant         *ParentGrant        `json:"grant,omitempty"`
	Reservation   *BranchReservation  `json:"reservation,omitempty"`
	Receipt       *ParentEditReceipt  `json:"receipt,omitempty"`
}

type BranchReservation struct {
	ID            string              `json:"id"`
	Parent        SessionRef          `json:"parent"`
	Machine       string              `json:"machine"`
	Grant         *ParentGrant        `json:"grant,omitempty"`
	Disposition   string              `json:"disposition"`
	Registration  *BranchRegistration `json:"registration,omitempty"`
	BirthRevision string              `json:"birthRevision,omitempty"`
}
