package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"

	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

// Result custody belongs to Subject. A task's bytes originate from its winning
// Input, which may live on a different host. The owner proves this association.
type OrchestrationManifest struct {
	Subject OrchestrationSubject `json:"subject" required:"true"`
	Input   OrchestrationSubject `json:"input" required:"true"`
	Binding OrchestrationBinding `json:"binding" required:"true"`
	Digest  string               `json:"digest" required:"true"`
	Result  ReviewAsideResult    `json:"result" required:"true"`
}

func (m OrchestrationManifest) Valid() bool {
	return m.Subject.Valid() && m.Input.Valid() && m.Input.Kind() == "input" &&
		(m.Subject.Kind() == "task" || m.Subject == m.Input) && m.Binding.valid() && m.Input.Address() == m.Binding.Conversation &&
		ValidSHA256(m.Digest) && m.Result.ActualRoot == m.Binding.ReceivingTurn &&
		m.Result.State.Terminal() && m.Result.State != ReviewResultUnknown && m.Result.Length >= 0 && m.Result.Length <= ReviewResultLimit && ValidSHA256(m.Result.SHA256)
}

type manifestDocument OrchestrationManifest

func (m OrchestrationManifest) MarshalJSON() ([]byte, error) {
	if !m.Valid() {
		return nil, errOrchestration
	}
	return EncodeJSON(manifestDocument(m))
}
func (m *OrchestrationManifest) UnmarshalJSON(data []byte) error {
	var doc manifestDocument
	if err := strictjson.Decode(data, &doc); err != nil {
		return err
	}
	if !OrchestrationManifest(doc).Valid() {
		return errOrchestration
	}
	*m = OrchestrationManifest(doc)
	return nil
}

// The error ref is a printable subject, question, launch or stop recovery
// reference. Its owner defines that operation's syntax.
type OrchestrationError struct {
	Code     string `json:"code" required:"true"`
	Dispatch string `json:"dispatch" required:"true"`
	Ref      string `json:"ref,omitempty"`
}

func (e OrchestrationError) valid() bool {
	return validLifecycleField(e.Code) && (e.Dispatch == "not_sent" || e.Dispatch == "unknown" && e.Ref != "") && (e.Ref == "" || validLifecycleField(e.Ref))
}

type OrchestrationEnvelope[T any] struct {
	result  *T
	failure *OrchestrationError
}

func OrchestrationOK[T any](value T) OrchestrationEnvelope[T] {
	return OrchestrationEnvelope[T]{result: &value}
}
func OrchestrationFailure[T any](code, dispatch, ref string) OrchestrationEnvelope[T] {
	return OrchestrationEnvelope[T]{failure: &OrchestrationError{code, dispatch, ref}}
}
func (e OrchestrationEnvelope[T]) Result() (T, bool) {
	if e.result != nil {
		return *e.result, true
	}
	var zero T
	return zero, false
}
func (e OrchestrationEnvelope[T]) Error() *OrchestrationError { return e.failure }

type resultEnvelope struct {
	OK     bool            `json:"ok" required:"true"`
	Result json.RawMessage `json:"result" required:"true"`
}
type failureEnvelope struct {
	OK    bool               `json:"ok" required:"true"`
	Error OrchestrationError `json:"error" required:"true"`
}

func (e OrchestrationEnvelope[T]) MarshalJSON() ([]byte, error) {
	if e.result != nil && e.failure == nil {
		value, err := EncodeJSON(*e.result)
		if err != nil {
			return nil, err
		}
		if bytes.Equal(value, []byte("null")) {
			return nil, errOrchestration
		}
		return EncodeJSON(resultEnvelope{true, value})
	}
	if e.result == nil && e.failure != nil && e.failure.valid() {
		return EncodeJSON(failureEnvelope{false, *e.failure})
	}
	return nil, errOrchestration
}
func (e *OrchestrationEnvelope[T]) UnmarshalJSON(data []byte) error {
	var members map[string]json.RawMessage
	if err := strictjson.Decode(data, &members); err != nil {
		return err
	}
	if len(members) != 2 {
		return errOrchestration
	}
	switch string(members["ok"]) {
	case "true":
		var value T
		raw := members["result"]
		if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
			return errOrchestration
		}
		if err := strictjson.Decode(raw, &value); err != nil {
			return err
		}
		*e = OrchestrationOK(value)
	case "false":
		var raw map[string]json.RawMessage
		if err := strictjson.Decode(members["error"], &raw); err != nil {
			return err
		}
		if ref, present := raw["ref"]; present && (bytes.Equal(ref, []byte("null")) || bytes.Equal(ref, []byte(`""`))) {
			return errOrchestration
		}
		var failure OrchestrationError
		if err := strictjson.Decode(members["error"], &failure); err != nil {
			return err
		}
		if !failure.valid() {
			return errOrchestration
		}
		*e = OrchestrationEnvelope[T]{failure: &failure}
	default:
		return errOrchestration
	}
	return nil
}

// Page holds exactly one existing result chunk. The reader checks that every
// page repeats the first manifest and verifies the digest over the whole result.
type OrchestrationResultPage struct {
	Manifest OrchestrationManifest `json:"manifest" required:"true"`
	Offset   int                   `json:"offset" required:"true"`
	Page     string                `json:"page" required:"true"`
}

func (p OrchestrationResultPage) Valid() bool {
	if !p.Manifest.Valid() || p.Offset < 0 || p.Offset%ReviewPageSize != 0 || p.Offset > p.Manifest.Result.Length {
		return false
	}
	size := min(ReviewPageSize, p.Manifest.Result.Length-p.Offset)
	if len(p.Page) != base64.StdEncoding.EncodedLen(size) {
		return false
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(p.Page)
	return err == nil && len(decoded) == size
}

type resultPageDocument OrchestrationResultPage

func (p OrchestrationResultPage) MarshalJSON() ([]byte, error) {
	if !p.Valid() {
		return nil, errOrchestration
	}
	return EncodeJSON(resultPageDocument(p))
}
func (p *OrchestrationResultPage) UnmarshalJSON(data []byte) error {
	var doc resultPageDocument
	if err := strictjson.Decode(data, &doc); err != nil {
		return err
	}
	if !OrchestrationResultPage(doc).Valid() {
		return errOrchestration
	}
	*p = OrchestrationResultPage(doc)
	return nil
}
