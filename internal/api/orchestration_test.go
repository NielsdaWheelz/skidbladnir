package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func orchestrationSample(kind string) any {
	switch kind {
	case "subject":
		return new(OrchestrationSubject)
	case "admission":
		return new(OrchestrationAdmission)
	case "outcome":
		return new(OrchestrationOutcome)
	case "scope":
		return new(OrchestrationScope)
	case "wait":
		return new(OrchestrationWait)
	case "stop":
		return new(OrchestrationStop)
	case "receipt":
		return new(OrchestrationReceipt)
	case "start":
		return new(OrchestrationStart)
	case "row":
		return new(OrchestrationRow)
	case "page":
		return new(OrchestrationPage)
	}
	panic("unknown wire vector")
}

func TestOrchestrationWireVectors(t *testing.T) {
	data, err := os.ReadFile("testdata/orchestration-valid.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var sample struct {
			Type string
			Wire json.RawMessage
		}
		if err := json.Unmarshal(line, &sample); err != nil {
			t.Fatal(err)
		}
		var want map[string]any
		if err := json.Unmarshal(sample.Wire, &want); err != nil {
			t.Fatal(err)
		}
		name, _ := want["kind"].(string)
		t.Run(sample.Type+"/"+name, func(t *testing.T) {
			dst := orchestrationSample(sample.Type)
			if err := json.Unmarshal(sample.Wire, dst); err != nil {
				t.Fatal(err)
			}
			got, err := EncodeJSON(dst)
			if err != nil {
				t.Fatal(err)
			}
			var decoded map[string]any
			if err = json.Unmarshal(got, &decoded); err != nil || !reflect.DeepEqual(decoded, want) {
				t.Fatalf("roundtrip %s did not match %s", got, sample.Wire)
			}
			for _, bad := range [][]byte{append([]byte(`{"extraneous":0,`), sample.Wire[1:]...), append([]byte(`{"kind":"invalid",`), sample.Wire[1:]...), []byte(`{}`), []byte(`null`)} {
				if err := json.Unmarshal(bad, dst); err == nil {
					t.Fatalf("accepted %s", bad)
				}
			}
		})
	}
}

func TestOrchestrationSubjectRef(t *testing.T) {
	data, err := os.ReadFile("testdata/orchestration-subject-ref.txt")
	if err != nil {
		t.Fatal(err)
	}
	original := strings.TrimSuffix(string(data), "\n")
	subject, err := ParseOrchestrationSubject(original)
	if err != nil {
		t.Fatal(err)
	}
	if ref, err := subject.Ref(); ref != original || err != nil {
		t.Fatalf("ref = %q, %v", ref, err)
	}
	for _, bad := range []string{original + "/other", strings.Replace(original, "in/", "input/", 1), original[:len(original)-1], strings.ToUpper(original), strings.Replace(original, "/s2.", "//s2.", 1)} {
		if _, err := ParseOrchestrationSubject(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestOrchestrationEnvelopeRejectsContradictions(t *testing.T) {
	for _, body := range []string{
		`{"ok":true,"error":{"code":"lost","dispatch":"unknown","ref":"x"}}`,
		`{"ok":true,"result":null}`,
		`{"ok":true,"result":{"kind":"reserved"},"error":null}`,
		`{"ok":true,"result":{"kind":"reserved","queueId":"q"}}`,
		`{"ok":false,"error":{"code":"lost","dispatch":"unknown"}}`,
		`{"ok":false,"error":{"code":"lost","dispatch":"unknown","ref":" "}}`,
		`{"ok":false,"error":{"code":"bad","dispatch":"guessed"}}`,
		`{"ok":false,"error":{"code":"bad","dispatch":"not_sent","ref":null}}`,
	} {
		var response OrchestrationEnvelope[OrchestrationAdmission]
		if json.Unmarshal([]byte(body), &response) == nil {
			t.Errorf("accepted %s", body)
		}
	}
	for _, expected := range []OrchestrationEnvelope[OrchestrationAdmission]{OrchestrationOK(ReservedAdmission()), OrchestrationFailure[OrchestrationAdmission]("stale", "not_sent", "")} {
		body, err := EncodeJSON(expected)
		if err != nil {
			t.Fatal(err)
		}
		var response OrchestrationEnvelope[OrchestrationAdmission]
		if err := json.Unmarshal(body, &response); err != nil {
			t.Fatal(err)
		}
		_, ok := response.Result()
		if ok != (response.Error() == nil) {
			t.Fatalf("ambiguous envelope %s", body)
		}
	}
}

func TestOrchestrationManifestPinsClaimAndBinding(t *testing.T) {
	b, err := os.ReadFile("testdata/orchestration-subject-ref.txt")
	if err != nil {
		t.Fatal(err)
	}
	subject, err := ParseOrchestrationSubject(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	m := OrchestrationManifest{
		Subject: subject, Input: subject,
		Binding: OrchestrationBinding{subject.Address(), subject.Key().ID, "item", "turn"},
		Digest:  strings.Repeat("d", 64),
		Result:  ReviewAsideResult{ActualRoot: "turn", State: ReviewResultAnswered, Length: 10, SHA256: strings.Repeat("f", 64)},
	}
	if _, err := EncodeJSON(m); err != nil {
		t.Fatal(err)
	}
	other := subject.Key()
	other.ID = string(other.Incarnation)
	for _, change := range []func(*OrchestrationManifest){
		func(x *OrchestrationManifest) { x.Input = InputSubject(subject.Address(), other) },
		func(x *OrchestrationManifest) { x.Result.ActualRoot = "another turn" },
		func(x *OrchestrationManifest) { x.Binding.AcceptedItem = "" },
		func(x *OrchestrationManifest) { x.Result.State = ReviewResultUnknown },
		func(x *OrchestrationManifest) { x.Result.Length = -1 },
		func(x *OrchestrationManifest) { x.Result.SHA256 = "f" },
	} {
		bad := m
		change(&bad)
		if _, err := EncodeJSON(bad); err == nil {
			t.Fatalf("encoded invalid manifest %+v", bad)
		}
	}
}

func TestOrchestrationResultPageAndRecoveryAddress(t *testing.T) {
	data, err := os.ReadFile("testdata/orchestration-subject-ref.txt")
	if err != nil {
		t.Fatal(err)
	}
	s, err := ParseOrchestrationSubject(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	base := OrchestrationResultPage{Manifest: OrchestrationManifest{
		Subject: s, Input: s, Binding: OrchestrationBinding{s.Address(), s.Key().ID, "accepted", "receiving"},
		Digest: strings.Repeat("d", 64), Result: ReviewAsideResult{State: ReviewResultAnswered, ActualRoot: "receiving", Length: 1, SHA256: strings.Repeat("e", 64)},
	}, Page: "IA=="}
	encoded, err := EncodeJSON(base)
	if err != nil {
		t.Fatal(err)
	}
	var decoded OrchestrationResultPage
	if err = json.Unmarshal(encoded, &decoded); err != nil || decoded != base {
		t.Fatalf("page roundtrip failed: %v", err)
	}
	for _, bad := range []string{"", "IB==", "AA=\n", "%%=="} {
		p := base
		p.Page = bad
		if p.Valid() {
			t.Errorf("accepted page %q", bad)
		}
	}
	body := bytes.ReplaceAll(encoded, []byte(`"offset":0,`), nil)
	if err = json.Unmarshal(body, &decoded); err == nil {
		t.Fatal("accepted missing offset")
	}
	a := s.Address()
	a.Conversation.Account = strings.Repeat("oversize", SessionReferenceLimit)
	if _, err := EncodeJSON(InputSubject(a, s.Key())); err == nil {
		t.Fatal("accepted unprintable subject")
	}
}

func TestOrchestrationWireContradictionVectors(t *testing.T) {
	data, err := os.ReadFile("testdata/orchestration-invalid.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var sample struct {
			Type string
			Wire json.RawMessage
		}
		if err := json.Unmarshal(line, &sample); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(sample.Wire, orchestrationSample(sample.Type)); err == nil {
			t.Errorf("accepted %s", line)
		}
	}
}

func TestOrchestrationControlRefs(t *testing.T) {
	b, err := os.ReadFile("testdata/orchestration-subject-ref.txt")
	if err != nil {
		t.Fatal(err)
	}
	subject, err := ParseOrchestrationSubject(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	turn := OrchestrationTurn{subject.Address(), subject.Key().ID, "a/real.δ turn"}
	q := OrchestrationQuestion{subject.Address(), subject.Key().ID, string(subject.Key().Incarnation)}
	tr, err := turn.Ref()
	if err != nil {
		t.Fatal(err)
	}
	qr, err := q.Ref()
	if err != nil {
		t.Fatal(err)
	}
	if got, e := ParseOrchestrationTurn(tr); e != nil || got != turn {
		t.Fatal("turn roundtrip", e)
	}
	boundary := turn
	boundary.ReceivingTurn = strings.Repeat("δ", 128)
	ref, err := boundary.Ref()
	if err != nil {
		t.Fatal("256-byte native turn id", err)
	}
	if got, err := ParseOrchestrationTurn(ref); err != nil || got != boundary {
		t.Fatal("256-byte native turn roundtrip", err)
	}
	for _, invalid := range []struct{ name, id string }{
		{"over 256 bytes", boundary.ReceivingTurn + "a"},
		{"embedded NUL", "a\x00turn"},
	} {
		bad := turn
		bad.ReceivingTurn = invalid.id
		if _, err := bad.Ref(); err == nil {
			t.Errorf("emitted turn with %s", invalid.name)
		}
		forged := tr[:strings.LastIndexByte(tr, '/')+1] + base64.RawURLEncoding.EncodeToString([]byte(invalid.id))
		if _, err := ParseOrchestrationTurn(forged); err == nil {
			t.Errorf("parsed turn with %s", invalid.name)
		}
	}
	if got, e := ParseOrchestrationQuestion(qr); e != nil || got != q {
		t.Fatal("question roundtrip", e)
	}
	for _, ref := range []string{tr + "=", tr + "/extra", qr, strings.Replace(tr, "/s2.", "/a2.", 1)} {
		if _, err := ParseOrchestrationTurn(ref); err == nil {
			t.Fatalf("accepted turn %q", ref)
		}
	}
}

func TestProviderReceiptRequiresExactReceivingTurn(t *testing.T) {
	address := SavedAddress{Enrollment: "d-" + strings.Repeat("1", 32), Host: "mh-" + strings.Repeat("2", 32),
		Conversation: ReviewConversation{Thread: NewUUID(), Account: "test", Provider: "Codex"}}
	for _, state := range []string{"accepted", "steered"} {
		receipt := ReviewReceipt{State: state, DispatchEpoch: NewUUID(), AcceptedItem: "item"}
		for _, id := range []string{strings.Repeat("δ", 128), "with/δ space", strings.Repeat("δ", 129), "a\x00b", " padded ", "\xff"} {
			receipt.ActualRoot = id
			turn := OrchestrationTurn{address, receipt.DispatchEpoch, id}
			admission := receipt.OrchestrationAdmission(address)
			if _, err := turn.Ref(); err != nil {
				if admission.Kind() != "uncertain" || admission.Reason() != "receiving_binding_unproved" {
					t.Errorf("%s with invalid turn %q produced %s", state, id, admission.Kind())
				}
				binding := OrchestrationBinding{address, receipt.DispatchEpoch, receipt.AcceptedItem, id}
				if _, err := EncodeJSON(AcceptedAdmission(binding)); err == nil {
					t.Errorf("encoded confirmed binding for invalid turn %q", id)
				}
			} else if binding, ok := admission.Binding(); !ok || admission.Kind() != state || binding.ReceivingTurn != id {
				t.Errorf("%s lost valid provider turn %q", state, id)
			}
		}
	}
}
