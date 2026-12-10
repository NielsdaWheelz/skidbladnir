package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

// CloseAuthority records an explicit selected-login action. Its zero value
// leaves provider retirement subject to the existing subscriber requirement.
type CloseAuthority bool

const CloseSelectedLogin CloseAuthority = true

func (a CloseAuthority) MarshalJSON() ([]byte, error) {
	if a != CloseSelectedLogin {
		return nil, errors.New("invalid close authority")
	}
	return encodeLifecycleVariant("selectedLogin", struct{}{})
}

func (a *CloseAuthority) UnmarshalJSON(data []byte) error {
	var tagged lifecycleVariant
	if err := strictjson.Decode(data, &tagged); err != nil {
		return err
	}
	if tagged.Kind != "selectedLogin" || strictjson.Decode(tagged.Value, &struct{}{}) != nil {
		return errors.New("invalid close authority")
	}
	*a = CloseSelectedLogin
	return nil
}

// Each command addresses the store incarnation which issued its operation key.
// The containing target or plan supplies the authenticated destination.
type CloseCommand struct {
	Kind    string           `json:"kind"`
	Target  *LiveTarget      `json:"target,omitempty"`
	Mode    string           `json:"mode,omitempty"`
	Plan    string           `json:"plan,omitempty"`
	Digest  string           `json:"digest,omitempty"`
	RunAs   CloseAuthority   `json:"runAs,omitempty"`
	Pending *RecoverySlotRef `json:"-"`
}

type pendingRecoveryClose struct {
	Kind             string            `json:"kind" required:"true"`
	SessionID        RecoverySessionID `json:"sessionId" required:"true"`
	ExpectedRevision int64             `json:"expectedRevision" required:"true"`
}

const (
	CloseSingle     = "single"
	CloseGroup      = "group"
	DiscardRecovery = "discard_recovery"
)

func (c CloseCommand) MarshalJSON() ([]byte, error) {
	if c.Kind != DiscardRecovery && c.Pending == nil {
		type ordinary CloseCommand
		return json.Marshal(ordinary(c))
	}
	if c.Kind != DiscardRecovery || c.Pending == nil || !c.Pending.Valid() ||
		c.Target != nil || c.Mode != "" || c.Plan != "" || c.Digest != "" || c.RunAs == CloseSelectedLogin {
		return nil, errors.New("invalid pending recovery discard")
	}
	return json.Marshal(pendingRecoveryClose{
		Kind: DiscardRecovery, SessionID: c.Pending.SessionID, ExpectedRevision: c.Pending.Revision,
	})
}

// Decode the selected variant separately so even an empty field from another
// variant is rejected. The gateway's strict decoder rejects duplicate keys.
func (c *CloseCommand) UnmarshalJSON(data []byte) error {
	var tag struct{ Kind string }
	if err := json.Unmarshal(data, &tag); err != nil {
		return err
	}
	switch tag.Kind {
	case "leaf", "preview", CloseSingle, CloseGroup:
		var v struct {
			Kind   string         `json:"kind" required:"true"`
			Target LiveTarget     `json:"target" required:"true"`
			Mode   string         `json:"mode" required:"true"`
			RunAs  CloseAuthority `json:"runAs,omitempty"`
		}
		if err := strictjson.Decode(data, &v); err != nil {
			return err
		}
		if v.Kind == "preview" && v.RunAs != CloseSelectedLogin {
			return errors.New("preview requires explicit selected login")
		}
		if v.Kind == CloseSingle && (v.Mode != "terminal" || v.RunAs == CloseSelectedLogin) {
			return errors.New("single close requires terminal mode")
		}
		*c = CloseCommand{Kind: v.Kind, Target: &v.Target, Mode: v.Mode, RunAs: v.RunAs}
	case "confirm":
		var v struct {
			Kind   string         `json:"kind" required:"true"`
			Plan   string         `json:"plan" required:"true"`
			Digest string         `json:"digest" required:"true"`
			RunAs  CloseAuthority `json:"runAs,omitempty"`
		}
		if err := strictjson.Decode(data, &v); err != nil {
			return err
		}
		if !ValidUUID(v.Plan) || !ValidSHA256(v.Digest) {
			return errors.New("invalid close confirmation")
		}
		*c = CloseCommand{Kind: v.Kind, Plan: v.Plan, Digest: v.Digest, RunAs: v.RunAs}
	case DiscardRecovery:
		var wire pendingRecoveryClose
		if err := strictjson.Decode(data, &wire); err != nil {
			return err
		}
		slot := RecoverySlotRef{SessionID: wire.SessionID, Revision: wire.ExpectedRevision}
		if !slot.Valid() {
			return errors.New("invalid pending recovery discard")
		}
		*c = CloseCommand{Kind: DiscardRecovery, Pending: &slot}
	default:
		return errors.New("invalid close command")
	}
	return nil
}

type ChildAdmission struct {
	ID                    string           `json:"id"`
	Parent                LiveTarget       `json:"parent"`
	ParentIncarnation     StoreIncarnation `json:"parentIncarnation"`
	DestinationHost       string           `json:"destinationHost"`
	DestinationEnrollment string           `json:"destinationEnrollment"`
	Launch                OperationKey     `json:"launch"`
}

type ChildDisposition struct {
	// The original birth's logical endpoints, when confirmed by each owner.
	// Neither address grants authority over a current runtime.
	ParentSession *SessionAddress `json:"parentSession,omitempty"`
	ChildSession  *SessionAddress `json:"childSession,omitempty"`
	// The birth host observed the terminal logical close for this ended child.
	CanRetire  bool           `json:"canRetire,omitempty"`
	Historical bool           `json:"historical,omitempty"`
	Admission  ChildAdmission `json:"admission"`
	Phase      string         `json:"phase"`
	Child      *LiveTarget    `json:"child,omitempty"`
}

// Membership is the owning host's logical snapshot. Children on a sealed
// member are the exact executions resolved from it, in the same order.
type CloseMember struct {
	Name        string           `json:"name"`
	Target      LiveTarget       `json:"target"`
	Incarnation StoreIncarnation `json:"incarnation"`
	Revision    int64            `json:"revision"`
	Children    []LiveTarget     `json:"children"`
	Mode        string           `json:"mode"`
	Membership  *CloseMembership `json:"membership,omitempty"`
}

type CloseMembership struct {
	Session        SessionAddress `json:"session"`
	Parent         *FamilyLink    `json:"parent,omitempty"`
	ParentRevision string         `json:"parentRevision"`
	Children       []FamilyLink   `json:"children,omitempty"`
	Historical     int            `json:"historical,omitempty"`
}

type CloseOmissionReason string

const (
	HistoricalFamily CloseOmissionReason = "historical"
	UnverifiedFamily CloseOmissionReason = "unverified"
)

type CloseOmission struct {
	At     SessionAddress      `json:"at"`
	Reason CloseOmissionReason `json:"reason"`
	Count  int                 `json:"count"`
}

type ClosePlan struct {
	ID           string          `json:"id"`
	Digest       string          `json:"digest"`
	Members      []CloseMember   `json:"members"` // parent first
	RunAs        CloseAuthority  `json:"runAs,omitempty"`
	VerifiedOnly bool            `json:"verifiedOnly,omitempty"`
	Omitted      []CloseOmission `json:"omitted,omitempty"`
}

func (p *ClosePlan) OmittedCount() (count int) {
	if p != nil {
		for _, item := range p.Omitted {
			count += item.Count
		}
	}
	return count
}

// ScopeDigest binds the displayed members, their exact lifetimes and edges, the
// proposal ID, and the selected authority to the later confirmation.
func (p ClosePlan) ScopeDigest() (string, error) {
	p.Digest = ""
	wire, err := EncodeJSON(p)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(wire)
	return hex.EncodeToString(sum[:]), nil
}

type CloseAttempt struct {
	Root   LiveAddress  `json:"root"`
	Plan   OperationKey `json:"plan"`
	ID     string       `json:"id"`
	Digest string       `json:"digest"`
}

type CloseDecision struct {
	Historical bool         `json:"historical,omitempty"`
	Attempt    CloseAttempt `json:"attempt"`
	Plan       ClosePlan    `json:"plan"`
	Decision   string       `json:"decision"`
}

type CloseParticipant struct {
	Attempt     CloseAttempt     `json:"attempt"`
	Instance    InstanceID       `json:"instance"`
	Incarnation StoreIncarnation `json:"incarnation"`
}

type CloseEffectPhase string

const (
	// EffectPending is runtime evidence. The receipt exposes it as CloseClosing or MemberDispatching.
	EffectPending    CloseEffectPhase = "pending"
	EffectClosed     CloseEffectPhase = "closed"
	EffectRefused    CloseEffectPhase = "refused"
	EffectUnresolved CloseEffectPhase = "unresolved"
)

type CloseEffect struct {
	Phase     CloseEffectPhase `json:"phase"`
	Reason    string           `json:"reason,omitempty"`
	Interrupt string           `json:"interrupt,omitempty"`
	Terminal  string           `json:"terminal,omitempty"`
	Writer    string           `json:"writer,omitempty"`
	ExitProof string           `json:"exitProof,omitempty"`
}

type CloseMemberPhase string

const (
	MemberPrepared    CloseMemberPhase = "prepared"
	MemberAborted     CloseMemberPhase = "aborted"
	MemberDispatching CloseMemberPhase = "dispatching"
	MemberRefused     CloseMemberPhase = "refused"
	MemberUnresolved  CloseMemberPhase = "unresolved"
	MemberClosed      CloseMemberPhase = "closed"
	MemberUnavailable CloseMemberPhase = "unavailable"
)

type MemberReceipt struct {
	ParentCleanup string           `json:"parentCleanup,omitempty"`
	Historical    bool             `json:"historical,omitempty"`
	Participant   CloseParticipant `json:"participant"`
	Phase         CloseMemberPhase `json:"phase"`
	Effect        *CloseEffect     `json:"effect,omitempty"`
}

type ClosePhase string

const (
	CloseNeedsConfirmation ClosePhase = "needs_confirmation"
	CloseClosing           ClosePhase = "closing"
	CloseRefused           ClosePhase = "refused"
	CloseUnresolved        ClosePhase = "unresolved"
	CloseClosed            ClosePhase = "closed"
)

type LifecycleCloseResult struct {
	Historical    bool            `json:"historical,omitempty"`
	Root          LiveAddress     `json:"root,omitzero"`
	Phase         ClosePhase      `json:"phase"`
	Reason        string          `json:"reason,omitempty"`
	Plan          *ClosePlan      `json:"plan,omitempty"`
	Attempt       *CloseAttempt   `json:"attempt,omitempty"`
	Members       []MemberReceipt `json:"members,omitempty"`
	Effect        *CloseEffect    `json:"effect,omitempty"`
	ParentCleanup string          `json:"parentCleanup,omitempty"`
}
