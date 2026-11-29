package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

const (
	BranchProtocol       = 2
	BaseParentRevision   = "base"
	ParentEditUnseen     = "unseen"
	ParentEditCommitted  = "committed"
	ParentEditAborted    = "aborted"
	ParentEditUnresolved = "unresolved"
	BranchReserved       = "reserved"
	BranchCompleted      = "completed"
	BranchCanceled       = "canceled"
)

// LegacyPromotionRevision names the pre-cut clear of an exact session lifetime.
// The host and the notification observer convert separate files to this same revision.
func LegacyPromotionRevision(machine, identityToken string) string {
	digest := sha256.Sum256([]byte("skid legacy promotion " + machine + " " + identityToken))
	return hex.EncodeToString(digest[:16])
}

// SessionRef identifies a session across devices and changes to its selected pane.
type SessionRef struct {
	Machine       string `json:"machine"`
	TmuxID        string `json:"tmuxId"`
	IdentityToken string `json:"identityToken"`
}

// Handle names the session lifetime, independently of the selected pane.
func (ref SessionRef) Handle() string {
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode([]string{"skid-terminal-handle", ref.Machine, ref.TmuxID, ref.IdentityToken})
	digest := sha256.Sum256(bytes.TrimSuffix(encoded.Bytes(), []byte{'\n'}))
	return "t-" + hex.EncodeToString(digest[:8])
}

func ValidSessionHandle(handle string) bool {
	return len(handle) == 18 && strings.HasPrefix(handle, "t-") && strings.Trim(handle[2:], "0123456789abcdef") == ""
}

// validText bounds terminal text from argv or stdin: 1-32768 bytes of utf-8 without NUL.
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
