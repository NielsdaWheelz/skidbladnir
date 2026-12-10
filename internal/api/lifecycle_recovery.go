package api

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

// A host keeps this identity when the session's runtime instance changes.
type RecoverySessionID string

func (id RecoverySessionID) Valid() bool { return ValidUUID(string(id)) }

func (id RecoverySessionID) MarshalJSON() ([]byte, error) {
	if !id.Valid() {
		return nil, errors.New("invalid recovery session id")
	}
	return EncodeJSON(string(id))
}

func (id *RecoverySessionID) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil || !ValidUUID(value) {
		return errors.New("invalid recovery session id")
	}
	*id = RecoverySessionID(value)
	return nil
}

// RecoverySlotRef is the row the owner saw when choosing or discarding a slot.
type RecoverySlotRef struct {
	SessionID RecoverySessionID `json:"sessionId" required:"true"`
	Revision  int64             `json:"revision" required:"true"`
}

func (r RecoverySlotRef) Valid() bool { return r.SessionID.Valid() && r.Revision > 0 }

type recoverySlotWire RecoverySlotRef

func (r RecoverySlotRef) MarshalJSON() ([]byte, error) {
	if !r.Valid() {
		return nil, errors.New("invalid recovery slot reference")
	}
	return EncodeJSON(recoverySlotWire(r))
}

func (r *RecoverySlotRef) UnmarshalJSON(data []byte) error {
	var wire recoverySlotWire
	if err := strictjson.Decode(data, &wire); err != nil {
		return err
	}
	if !RecoverySlotRef(wire).Valid() {
		return errors.New("invalid recovery slot reference")
	}
	*r = RecoverySlotRef(wire)
	return nil
}

// RecoveryScope selects the host's catalog to display. Opening a chosen id
// requires the host to revalidate the slot and its saved launch settings.
type RecoveryScope struct {
	Profile  string `json:"profile" required:"true"`
	Provider string `json:"provider" required:"true"`
	Account  string `json:"account" required:"true"`
}

func (s RecoveryScope) Valid() bool {
	return validLifecycleField(s.Profile) && validLifecycleField(s.Provider) && ValidSHA256(s.Account)
}

type recoveryScopeWire RecoveryScope

func (s RecoveryScope) MarshalJSON() ([]byte, error) {
	if !s.Valid() {
		return nil, errors.New("invalid recovery catalog scope")
	}
	return EncodeJSON(recoveryScopeWire(s))
}

func (s *RecoveryScope) UnmarshalJSON(data []byte) error {
	var wire recoveryScopeWire
	if err := strictjson.Decode(data, &wire); err != nil {
		return err
	}
	if !RecoveryScope(wire).Valid() {
		return errors.New("invalid recovery catalog scope")
	}
	*s = RecoveryScope(wire)
	return nil
}

type RecoverySurface string

const (
	RecoveryShell    RecoverySurface = "shell"
	RecoveryChat     RecoverySurface = "chat"
	RecoveryTerminal RecoverySurface = "terminal"
)

func (s RecoverySurface) Valid() bool {
	return s == RecoveryShell || s == RecoveryChat || s == RecoveryTerminal
}

type RecoveryReadiness string

const (
	RecoveryReady       RecoveryReadiness = "ready"
	RecoveryNeedsChoice RecoveryReadiness = "choose"
	RecoveryCannotOpen  RecoveryReadiness = "blocked"
)

func (r RecoveryReadiness) Valid() bool {
	return r == RecoveryReady || r == RecoveryNeedsChoice || r == RecoveryCannotOpen
}

// Only an open row carries a live action. Readiness describes what could
// happen after that runtime is lost.
type RecoveryCurrentState struct {
	Kind      string            `json:"-"`
	Surface   RecoverySurface   `json:"surface,omitempty"`
	Target    *LiveTarget       `json:"target,omitempty"`
	Readiness RecoveryReadiness `json:"readiness,omitempty"`
	Operation *OperationKey     `json:"operation,omitempty"`
	Reason    string            `json:"reason,omitempty"`
}

func (s RecoveryCurrentState) Valid() bool {
	reason := validLifecycleField(s.Reason) && !strings.ContainsFunc(s.Reason, displaytext.IsControl)
	if s.Kind == "open" {
		return s.Target != nil && s.Target.Valid() && s.Surface.Valid() && s.Readiness.Valid() && s.Operation == nil && (s.Reason == "" || s.Readiness != RecoveryReady && reason)
	}
	if s.Target != nil || s.Readiness != "" || s.Surface != "" {
		return false
	}
	switch s.Kind {
	case "opening":
		return s.Operation != nil && s.Operation.Valid() && s.Reason == ""
	case "choose", "blocked":
		return s.Operation == nil && reason
	case "unverified":
		return s.Operation != nil && s.Operation.Valid() && reason
	}
	return false
}

func (s RecoveryCurrentState) MarshalJSON() ([]byte, error) {
	if !s.Valid() {
		return nil, errors.New("invalid current recovery state")
	}
	type value RecoveryCurrentState
	return encodeLifecycleVariant(s.Kind, value(s))
}

func (s *RecoveryCurrentState) UnmarshalJSON(data []byte) error {
	var tag struct {
		Kind  string                     `json:"kind" required:"true"`
		Value map[string]json.RawMessage `json:"value" required:"true"`
	}
	if err := strictjson.Decode(data, &tag); err != nil {
		return err
	}
	next := RecoveryCurrentState{Kind: tag.Kind}
	// Count keys as well as checking the required payload. An extra null field
	// is still a member of the wrong variant.
	v := tag.Value
	var validFields bool
	switch tag.Kind {
	case "open":
		hasReason := len(v) == 4 && strictjson.Decode(v["reason"], &next.Reason) == nil && next.Reason != ""
		validFields = (len(v) == 3 || hasReason) && strictjson.Decode(v["surface"], &next.Surface) == nil && strictjson.Decode(v["target"], &next.Target) == nil &&
			strictjson.Decode(v["readiness"], &next.Readiness) == nil
	case "opening":
		validFields = len(v) == 1 && strictjson.Decode(v["operation"], &next.Operation) == nil
	case "choose", "blocked":
		validFields = len(v) == 1 && strictjson.Decode(v["reason"], &next.Reason) == nil
	case "unverified":
		validFields = len(v) == 2 && strictjson.Decode(v["operation"], &next.Operation) == nil &&
			strictjson.Decode(v["reason"], &next.Reason) == nil
	}
	if !validFields || !next.Valid() {
		return errors.New("invalid current recovery state")
	}
	*s = next
	return nil
}
