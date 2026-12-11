package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

const LifecycleProtocol = "lifecycle/4"
const LifecycleProtocolHeader = "Skidbladnir-Lifecycle-Protocol"

type InstanceID string
type StoreIncarnation string

type OperationKey struct {
	Incarnation StoreIncarnation `json:"storeIncarnation" required:"true"`
	ID          string           `json:"id" required:"true"`
}

func (k OperationKey) Valid() bool    { return ValidUUID(string(k.Incarnation)) && ValidUUID(k.ID) }
func (k OperationKey) String() string { return string(k.Incarnation) + "." + k.ID }

func ParseOperationKey(value string) (OperationKey, bool) {
	incarnation, id, found := strings.Cut(value, ".")
	key := OperationKey{Incarnation: StoreIncarnation(incarnation), ID: id}
	return key, found && key.Valid()
}

// HostIdentity identifies one enrolled lifecycle store. It is compared with ==
// and persisted. Advertisement fields belong on HostAdvertisement.
type HostIdentity struct {
	Protocol         string           `json:"protocol" required:"true"`
	Host             string           `json:"host" required:"true"`
	Enrollment       string           `json:"enrollment" required:"true"`
	StoreIncarnation StoreIncarnation `json:"storeIncarnation" required:"true"`
}

// HostAdvertisement preserves the historical JSON member order.
type HostAdvertisement struct {
	Checkout string `json:"checkout,omitempty"`
	HostIdentity
	ManagedOrchestration string                     `json:"managedOrchestration,omitempty"`
	Requests             string                     `json:"requests,omitempty"`
	CurrentProtocol      string                     `json:"currentProtocol,omitempty"`
	LaunchProfiles       map[string]EnrollmentScope `json:"launchProfiles,omitempty"`
}

type LiveAddress struct {
	Enrollment string     `json:"enrollment" required:"true"`
	Host       string     `json:"host" required:"true"`
	Instance   InstanceID `json:"instance" required:"true"`
}

func (a LiveAddress) Valid() bool {
	return validHostAddress(a.Enrollment, a.Host) && ValidUUID(string(a.Instance))
}

// SessionAddress names a session across changes of its runtime instance.
type SessionAddress struct {
	Host       string            `json:"host" required:"true"`
	Enrollment string            `json:"enrollment" required:"true"`
	SessionID  RecoverySessionID `json:"sessionId" required:"true"`
}

func (a SessionAddress) Valid() bool {
	return validHostAddress(a.Enrollment, a.Host) && a.SessionID.Valid()
}

type SavedAddress struct {
	Enrollment   string             `json:"enrollment" required:"true"`
	Host         string             `json:"host" required:"true"`
	Conversation ReviewConversation `json:"conversation" required:"true"`
}

func (a SavedAddress) Valid() bool {
	c := a.Conversation
	return validHostAddress(a.Enrollment, a.Host) && validLifecycleField(c.Provider) && validLifecycleField(c.Account) &&
		utf8.ValidString(c.Thread) && ValidAgentThread(c.Thread)
}

func validLifecycleField(value string) bool {
	return value != "" && utf8.ValidString(value) && strings.TrimSpace(value) == value
}

func ValidEnrollment(value string) bool {
	return len(value) == 34 && strings.HasPrefix(value, "d-") && strings.Trim(value[2:], "0123456789abcdef") == ""
}

func validHostAddress(enrollment, host string) bool {
	_, err := machine.Parse(host)
	return err == nil && ValidEnrollment(enrollment)
}

type SessionBinding interface {
	sessionBinding()
}

type OwnedBinding struct {
	Server     string `json:"server" required:"true"`
	Session    string `json:"session" required:"true"`
	Pane       string `json:"pane" required:"true"`
	Generation string `json:"generation" required:"true"`
}

type ImportedBinding struct {
	Server  string `json:"server" required:"true"`
	Session string `json:"session" required:"true"`
	Pane    string `json:"pane" required:"true"`
	Birth   string `json:"birth" required:"true"`
}

type ManagedBinding struct {
	Conversation string         `json:"conversation" required:"true"`
	Account      AccountBinding `json:"account" required:"true"`
	Epoch        string         `json:"epoch" required:"true"`
}

func (OwnedBinding) sessionBinding()    {}
func (ImportedBinding) sessionBinding() {}
func (ManagedBinding) sessionBinding()  {}

type LiveTarget struct {
	Address LiveAddress
	Binding SessionBinding
}

func (t LiveTarget) Valid() bool {
	return t.Address.Valid() && validBinding(t.Binding)
}

func (t LiveTarget) BindingTarget() (Target, bool) {
	switch b := t.Binding.(type) {
	case OwnedBinding:
		return nativeBindingTarget(b.Session, b.Pane), validBinding(b)
	case ImportedBinding:
		target := nativeBindingTarget(b.Session, b.Pane)
		target.Root = b.Birth
		return target, validBinding(b)
	default:
		return Target{}, false
	}
}

func nativeBindingTarget(session, pane string) Target {
	return Target{TmuxID: "$" + session[strings.LastIndexByte(session, '.')+1:], IdentityToken: session, PaneID: pane}
}

func NewOwnedBinding(target Target, generation string) OwnedBinding {
	server := strings.TrimSuffix(target.IdentityToken, "."+strings.TrimPrefix(target.TmuxID, "$"))
	return OwnedBinding{Server: server, Session: target.IdentityToken, Pane: target.PaneID, Generation: generation}
}

func validBinding(binding SessionBinding) bool {
	switch b := binding.(type) {
	case OwnedBinding:
		return validNativeBinding(b.Server, b.Session, b.Pane) && ValidUUID(b.Generation)
	case ImportedBinding:
		pid, birth, ok := strings.Cut(b.Birth, ".")
		return ok && validNativeBinding(b.Server, b.Session, b.Pane) && digits(pid) && digits(birth) && pid[0] != '0' && birth[0] != '0'
	case ManagedBinding:
		return ValidUUID(b.Conversation) && b.Account.valid() && ValidUUID(b.Epoch)
	default:
		return false
	}
}

func validNativeBinding(server, session, pane string) bool {
	fields := strings.Split(server, ".")
	index, ok := strings.CutPrefix(session, server+".")
	return len(fields) == 3 && len(fields[0]) == 35 && strings.HasPrefix(fields[0], "v1-") &&
		strings.Trim(fields[0][3:], "0123456789abcdef") == "" && digits(fields[1]) && fields[1][0] != '0' &&
		digits(fields[2]) && fields[2][0] != '0' && ok && digits(index) &&
		strings.HasPrefix(pane, "%") && digits(pane[1:])
}

func digits(value string) bool { return value != "" && strings.Trim(value, "0123456789") == "" }

type lifecycleVariant struct {
	Kind  string          `json:"kind" required:"true"`
	Value json.RawMessage `json:"value" required:"true"`
}

func encodeLifecycleVariant(kind string, value any) ([]byte, error) {
	body, err := EncodeJSON(value)
	if err != nil {
		return nil, err
	}
	return EncodeJSON(lifecycleVariant{Kind: kind, Value: body})
}

func EncodeSessionBinding(binding SessionBinding) ([]byte, error) {
	switch b := binding.(type) {
	case OwnedBinding:
		if validBinding(b) {
			return encodeLifecycleVariant("owned", b)
		}
	case ImportedBinding:
		if validBinding(b) {
			return encodeLifecycleVariant("imported", b)
		}
	case ManagedBinding:
		if validBinding(b) {
			return encodeLifecycleVariant("managed", b)
		}
	}
	return nil, errors.New("invalid session binding")
}

func DecodeSessionBinding(data []byte) (SessionBinding, error) {
	var variant lifecycleVariant
	if err := strictjson.Decode(data, &variant); err != nil {
		return nil, err
	}
	var binding SessionBinding
	switch variant.Kind {
	case "owned":
		var value OwnedBinding
		if err := strictjson.Decode(variant.Value, &value); err != nil {
			return nil, err
		}
		binding = value
	case "imported":
		var value ImportedBinding
		if err := strictjson.Decode(variant.Value, &value); err != nil {
			return nil, err
		}
		binding = value
	case "managed":
		var value ManagedBinding
		if err := strictjson.Decode(variant.Value, &value); err != nil {
			return nil, err
		}
		binding = value
	}
	if !validBinding(binding) {
		return nil, errors.New("invalid session binding")
	}
	return binding, nil
}

type liveTargetDocument struct {
	Address LiveAddress     `json:"address" required:"true"`
	Binding json.RawMessage `json:"binding" required:"true"`
}

func (t LiveTarget) MarshalJSON() ([]byte, error) {
	if !t.Address.Valid() {
		return nil, errors.New("invalid live address")
	}
	binding, err := EncodeSessionBinding(t.Binding)
	if err != nil {
		return nil, err
	}
	return EncodeJSON(liveTargetDocument{Address: t.Address, Binding: binding})
}

func (t *LiveTarget) UnmarshalJSON(data []byte) error {
	var wire liveTargetDocument
	if err := strictjson.Decode(data, &wire); err != nil {
		return err
	}
	if !wire.Address.Valid() {
		return errors.New("invalid live address")
	}
	binding, err := DecodeSessionBinding(wire.Binding)
	if err != nil {
		return err
	}
	*t = LiveTarget{Address: wire.Address, Binding: binding}
	return nil
}

type LifecycleReference interface {
	lifecycleReference()
}

func (LiveTarget) lifecycleReference()   {}
func (SavedAddress) lifecycleReference() {}

const SessionReferenceLimit = 4096
const lifecycleRefPrefix = "s2."

func EncodeLifecycleReference(ref LifecycleReference) (string, error) {
	var data []byte
	var err error
	switch v := ref.(type) {
	case LiveTarget:
		data, err = encodeLifecycleVariant("live", v)
	case SavedAddress:
		if !v.Valid() {
			return "", errors.New("invalid saved address")
		}
		data, err = encodeLifecycleVariant("saved", v)
	default:
		return "", errors.New("invalid session reference")
	}
	if err != nil {
		return "", err
	}
	encoded := lifecycleRefPrefix + base64.RawURLEncoding.EncodeToString(data)
	if len(encoded) > SessionReferenceLimit {
		return "", errors.New("session reference exceeds limit")
	}
	return encoded, nil
}

func DecodeLifecycleReference(value string) (LifecycleReference, error) {
	encoded, ok := strings.CutPrefix(value, lifecycleRefPrefix)
	if !ok || len(value) > SessionReferenceLimit {
		return nil, errors.New("select the session again")
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return nil, err
	}
	var variant lifecycleVariant
	if err := strictjson.Decode(data, &variant); err != nil {
		return nil, err
	}
	var ref LifecycleReference
	switch variant.Kind {
	case "live":
		var target LiveTarget
		if err := target.UnmarshalJSON(variant.Value); err != nil {
			return nil, err
		}
		ref = target
	case "saved":
		var target SavedAddress
		if err := strictjson.Decode(variant.Value, &target); err != nil {
			return nil, err
		}
		ref = target
	}
	canonical, err := EncodeLifecycleReference(ref)
	if err != nil || canonical != value {
		return nil, errors.New("invalid session reference")
	}
	return ref, nil
}
