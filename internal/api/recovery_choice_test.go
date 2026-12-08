package api

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

func TestRecoveryChoiceOnlySuppliesExactScopedAddress(t *testing.T) {
	command := ResolveRecoveryCreate{
		SessionID:        RecoverySessionID("72096e09-d6b4-4897-962e-da975dbcde9c"),
		ExpectedRevision: 7,
		Saved: SavedAddress{
			Host: "mh-" + strings.Repeat("a", 32), Enrollment: "d-" + strings.Repeat("b", 32),
			Conversation: AgentConversation{
				Provider: "Codex", Account: strings.Repeat("c", 64), Thread: "78b47308-f2e9-42b2-86a7-a55f094723cd",
			},
		},
	}
	data, err := EncodeCreateCommand(command)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeCreateCommand(data)
	if err != nil || !reflect.DeepEqual(got, command) {
		t.Fatalf("round trip = %#v, %v", got, err)
	}
	for _, invalid := range [][]byte{
		bytes.Replace(data, []byte(`"expectedRevision":7`), []byte(`"expectedRevision":0`), 1),
		bytes.Replace(data, []byte(`"expectedRevision":7`), []byte(`"expectedRevision":null`), 1),
		bytes.Replace(data, []byte(`"saved":`), []byte(`"profile":"work2","saved":`), 1),
		bytes.Replace(data, []byte(`"saved":`), []byte(`"runAs":{"kind":"selectedLogin","value":{}},"saved":`), 1),
	} {
		if _, err := DecodeCreateCommand(invalid); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
}
