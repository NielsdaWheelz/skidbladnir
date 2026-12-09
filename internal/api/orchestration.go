// Managed orchestration subjects outlive both the caller and the current worker.
package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

const ManagedOrchestrationProtocol = "managed-orchestration/1"
const ManagedOrchestrationHeader = "Skidbladnir-Orchestration-Protocol"

var errOrchestration = errors.New("invalid managed orchestration document")

// Each wire kind selects one concrete payload. The kind is carried beside
// its payload fields on the wire; callers can construct only named variants.
type orchestrationPayload interface{ valid() bool }
type emptyFields struct{}

func (emptyFields) valid() bool { return true }

type orchestrationValue struct {
	tag    string
	fields orchestrationPayload
}

func (v orchestrationValue) Kind() string { return v.tag }

func (v orchestrationValue) MarshalJSON() ([]byte, error) {
	if v.tag == "" || v.fields == nil {
		return nil, errOrchestration
	}
	if !v.fields.valid() {
		return nil, errOrchestration
	}
	fields, err := EncodeJSON(v.fields)
	if err != nil {
		return nil, err
	}
	kind, err := EncodeJSON(v.tag)
	if err != nil {
		return nil, err
	}
	result := append([]byte(`{"kind":`), kind...)
	if bytes.Equal(fields, []byte("{}")) {
		return append(result, '}'), nil
	}
	return append(append(result, ','), fields[1:]...), nil
}

// Decode first as a strict object to catch duplicate fields, including nested
// ones. Then check the exact schema for this kind, including required members.
func decodeOrchestration(data []byte, schema func(string) orchestrationPayload) (orchestrationValue, error) {
	var members map[string]json.RawMessage
	if err := strictjson.Decode(data, &members); err != nil {
		return orchestrationValue{}, err
	}
	var kind string
	if err := strictjson.Decode(members["kind"], &kind); err != nil {
		return orchestrationValue{}, err
	}
	fields := schema(kind)
	if fields == nil {
		return orchestrationValue{}, errOrchestration
	}
	delete(members, "kind")
	for _, member := range members {
		if bytes.Equal(member, []byte("null")) {
			return orchestrationValue{}, errOrchestration
		}
	}
	body, err := EncodeJSON(members)
	if err == nil {
		err = strictjson.Decode(body, fields)
	}
	if err != nil {
		return orchestrationValue{}, err
	}
	if !fields.valid() {
		return orchestrationValue{}, errOrchestration
	}
	return orchestrationValue{kind, fields}, nil
}

func (v *orchestrationValue) read(data []byte, schema func(string) orchestrationPayload) error {
	next, err := decodeOrchestration(data, schema)
	if err == nil {
		*v = next
	}
	return err
}

type OrchestrationSubject struct {
	kind    string
	address SavedAddress
	key     OperationKey
}
type inputIdentity struct {
	Conversation SavedAddress `json:"conversation" required:"true"`
	Key          OperationKey `json:"key" required:"true"`
}
type taskIdentity struct {
	Parent SavedAddress `json:"parent" required:"true"`
	Key    OperationKey `json:"key" required:"true"`
}

func (p inputIdentity) valid() bool { return InputSubject(p.Conversation, p.Key).Valid() }
func (p taskIdentity) valid() bool  { return TaskSubject(p.Parent, p.Key).Valid() }
func InputSubject(saved SavedAddress, key OperationKey) OrchestrationSubject {
	return OrchestrationSubject{"input", saved, key}
}
func TaskSubject(saved SavedAddress, key OperationKey) OrchestrationSubject {
	return OrchestrationSubject{"task", saved, key}
}
func (s OrchestrationSubject) Kind() string          { return s.kind }
func (s OrchestrationSubject) Address() SavedAddress { return s.address }
func (s OrchestrationSubject) Key() OperationKey     { return s.key }
func (s OrchestrationSubject) Valid() bool {
	_, err := s.Ref()
	return err == nil
}
func (s OrchestrationSubject) Matches(other OrchestrationSubject) bool {
	return s.Valid() && s == other
}
func (s OrchestrationSubject) MarshalJSON() ([]byte, error) {
	switch s.kind {
	case "input":
		return (orchestrationValue{s.kind, &inputIdentity{s.address, s.key}}).MarshalJSON()
	case "task":
		return (orchestrationValue{s.kind, &taskIdentity{s.address, s.key}}).MarshalJSON()
	default:
		return nil, errOrchestration
	}
}
func (s OrchestrationSubject) Ref() (string, error) {
	if (s.kind != "input" && s.kind != "task") || !s.key.Valid() {
		return "", errOrchestration
	}
	address, err := EncodeLifecycleReference(s.Address())
	if err != nil {
		return "", err
	}
	prefix := "in"
	if s.Kind() == "task" {
		prefix = "task"
	}
	return prefix + "/" + address + "/" + s.Key().String(), nil
}
func ParseOrchestrationSubject(text string) (OrchestrationSubject, error) {
	kind, tail, first := strings.Cut(text, "/")
	address, keyText, second := strings.Cut(tail, "/")
	key, ok := ParseOperationKey(keyText)
	if !first || !second || !ok {
		return OrchestrationSubject{}, errOrchestration
	}
	ref, err := DecodeLifecycleReference(address)
	if err != nil {
		return OrchestrationSubject{}, err
	}
	saved, ok := ref.(SavedAddress)
	if !ok {
		return OrchestrationSubject{}, errOrchestration
	}
	switch kind {
	case "in":
		return InputSubject(saved, key), nil
	case "task":
		return TaskSubject(saved, key), nil
	default:
		return OrchestrationSubject{}, errOrchestration
	}
}
func (s *OrchestrationSubject) UnmarshalJSON(data []byte) error {
	v, err := decodeOrchestration(data, func(tag string) orchestrationPayload {
		switch tag {
		case "input":
			return new(inputIdentity)
		case "task":
			return new(taskIdentity)
		default:
			return nil
		}
	})
	if err != nil {
		return err
	}
	switch p := v.fields.(type) {
	case *inputIdentity:
		*s = InputSubject(p.Conversation, p.Key)
	case *taskIdentity:
		*s = TaskSubject(p.Parent, p.Key)
	}
	return nil
}

type OrchestrationBinding struct {
	Conversation  SavedAddress `json:"conversation" required:"true"`
	WriterEpoch   string       `json:"writerEpoch" required:"true"`
	AcceptedItem  string       `json:"acceptedItem" required:"true"`
	ReceivingTurn string       `json:"receivingTurn" required:"true"`
}

func (b OrchestrationBinding) valid() bool {
	turn := OrchestrationTurn{b.Conversation, b.WriterEpoch, b.ReceivingTurn}
	return turn.Valid() && validLifecycleField(b.AcceptedItem)
}

type orchestrationReason struct {
	Reason string `json:"reason" required:"true"`
}

func (p orchestrationReason) valid() bool { return validLifecycleField(p.Reason) }

type queueIdentity struct {
	QueueID string `json:"queueId" required:"true"`
}

func (p queueIdentity) valid() bool { return validLifecycleField(p.QueueID) }

type boundInput struct {
	Binding OrchestrationBinding `json:"binding" required:"true"`
}

func (p boundInput) valid() bool { return p.Binding.valid() }

type OrchestrationAdmission struct{ orchestrationValue }

func ReservedAdmission() OrchestrationAdmission {
	return OrchestrationAdmission{orchestrationValue{"reserved", &emptyFields{}}}
}
func QueuedAdmission(id string) OrchestrationAdmission {
	return OrchestrationAdmission{orchestrationValue{"queued", &queueIdentity{id}}}
}
func AcceptedAdmission(b OrchestrationBinding) OrchestrationAdmission {
	return OrchestrationAdmission{orchestrationValue{"accepted", &boundInput{b}}}
}
func SteeredAdmission(b OrchestrationBinding) OrchestrationAdmission {
	return OrchestrationAdmission{orchestrationValue{"steered", &boundInput{b}}}
}
func RefusedAdmission(reason string) OrchestrationAdmission {
	return OrchestrationAdmission{orchestrationValue{"refused", &orchestrationReason{reason}}}
}
func UncertainAdmission(reason string) OrchestrationAdmission {
	return OrchestrationAdmission{orchestrationValue{"uncertain", &orchestrationReason{reason}}}
}
func (a OrchestrationAdmission) Binding() (OrchestrationBinding, bool) {
	if p, ok := a.fields.(*boundInput); ok {
		return p.Binding, true
	}
	return OrchestrationBinding{}, false
}
func (a OrchestrationAdmission) QueueID() string {
	if p, ok := a.fields.(*queueIdentity); ok {
		return p.QueueID
	}
	return ""
}
func (a OrchestrationAdmission) Reason() string {
	if p, ok := a.fields.(*orchestrationReason); ok {
		return p.Reason
	}
	return ""
}
func admissionFields(tag string) orchestrationPayload {
	switch tag {
	case "reserved":
		return new(emptyFields)
	case "queued":
		return new(queueIdentity)
	case "accepted", "steered":
		return new(boundInput)
	case "refused", "uncertain":
		return new(orchestrationReason)
	default:
		return nil
	}
}
func (a *OrchestrationAdmission) UnmarshalJSON(data []byte) error {
	return a.read(data, admissionFields)
}

type OrchestrationReceipt struct {
	Subject   OrchestrationSubject   `json:"subject" required:"true"`
	Admission OrchestrationAdmission `json:"admission" required:"true"`
}

func (p OrchestrationReceipt) valid() bool {
	if !p.Subject.Valid() || p.Admission.Kind() == "" {
		return false
	}
	b, ok := p.Admission.Binding()
	return !ok || p.Subject.Kind() == "task" || p.Subject.Address() == b.Conversation
}

type receiptDocument OrchestrationReceipt

func (p OrchestrationReceipt) MarshalJSON() ([]byte, error) {
	if !p.valid() {
		return nil, errOrchestration
	}
	return EncodeJSON(receiptDocument(p))
}
func (p *OrchestrationReceipt) UnmarshalJSON(data []byte) error {
	var v receiptDocument
	if err := strictjson.Decode(data, &v); err != nil {
		return err
	}
	if !OrchestrationReceipt(v).valid() {
		return errOrchestration
	}
	*p = OrchestrationReceipt(v)
	return nil
}
