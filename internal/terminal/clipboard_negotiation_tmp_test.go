package terminal

import "testing"

func TestRetainedDesktopHelloDisclosesClipboardUnavailable(t *testing.T) {
	for _, unavailable := range []bool{false, true} {
		if got := ParseServerText(EncodeHello(0, unavailable)); got != (Hello{ClipboardUnavailable: unavailable}) {
			t.Fatalf("unavailable %t: %#v", unavailable, got)
		}
	}
	for _, invalid := range []string{
		`{"kind":"Presence","attachedClients":1,"clipboardUnavailable":true}`,
		`{"kind":"Presence","attachedClients":1,"clipboardUnavailable":null}`,
		`{"kind":"Hello","attachedClients":1,"clipboardUnavailable":false}`,
		`{"kind":"Hello","attachedClients":1,"clipboardUnavailable":null}`,
	} {
		if got := ParseServerText([]byte(invalid)); got != nil {
			t.Errorf("accepted impossible capability: %#v", got)
		}
	}
}
