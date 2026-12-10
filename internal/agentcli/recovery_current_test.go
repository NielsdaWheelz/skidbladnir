package agentcli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func TestColdRecoveryListChoiceAndDiscard(t *testing.T) {
	const host = "mh-0123456789abcdef0123456789abcdef"
	const device = "d-0123456789abcdef0123456789abcdef"
	caps := api.HostIdentity{Protocol: api.LifecycleProtocol, Host: host, Enrollment: device, StoreIncarnation: api.StoreIncarnation(api.NewUUID())}
	slot := api.RecoverySlotRef{SessionID: api.RecoverySessionID(api.NewUUID()), Revision: 4}
	conversation := api.ReviewConversation{Provider: "Codex", Account: strings.Repeat("a", 64), Thread: api.NewUUID()}
	key := api.OperationKey{Incarnation: caps.StoreIncarnation, ID: api.NewUUID()}
	settingsKey := api.OperationKey{Incarnation: caps.StoreIncarnation, ID: api.NewUUID()}
	submissions := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get(api.CurrentProtocolHeader) != api.CurrentProtocol {
			t.Errorf("missing current capability on %s", r.URL.Path)
		}
		out := json.NewEncoder(w)
		switch r.URL.Path {
		case "/v2/current":
			now := time.Now()
			out.Encode(api.CurrentPage{CurrentProtocol: api.CurrentProtocol, Authority: &api.HostAdvertisement{HostIdentity: caps}, CurrentRevision: api.CurrentRevision{Epoch: api.NewUUID(), Revision: 3}, ObservedAt: now, ExpiresAt: now.Add(time.Minute), Rows: []api.CurrentRow{{Slot: slot, State: api.RecoveryCurrentState{Kind: "choose", Reason: "title_ambiguous"}, Scope: &api.RecoveryScope{Profile: "work", Provider: "Codex", Account: conversation.Account}, Name: "work", ObservedAt: now}}})
		case "/v2/capabilities":
			out.Encode(api.HostAdvertisement{HostIdentity: caps, Checkout: api.CheckoutProtocol,
				ManagedOrchestration: api.ManagedOrchestrationProtocol, CurrentProtocol: api.CurrentProtocol,
				LaunchProfiles: map[string]api.EnrollmentScope{"work": "scope"}})
		case "/v2/launches/" + key.String(), "/v2/launches/" + settingsKey.String():
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				return
			}
			c, err := api.DecodeCreateCommand(body)
			want := api.ResolveRecoveryCreate{SessionID: slot.SessionID, ExpectedRevision: slot.Revision, Saved: api.SavedAddress{Host: host, Enrollment: device, Conversation: conversation}}
			operation := key
			if r.URL.Path == "/v2/launches/"+settingsKey.String() {
				want.UseProfileSettings = true
				operation = settingsKey
			}
			if r.Method != "PUT" || err != nil || c != want {
				t.Errorf("wrong resolution %v %s %v", c, body, err)
			}
			submissions++
			out.Encode(api.LifecycleLaunchReceipt{Operation: operation, Phase: api.LaunchRefused, Reason: "recovery_changed"})
		case "/v2/closes/" + key.String():
			var close api.CloseCommand
			if err := json.NewDecoder(r.Body).Decode(&close); r.Method != "PUT" || err != nil || close.Kind != api.DiscardRecovery || close.Pending == nil || *close.Pending != slot {
				t.Errorf("wrong discard %+v %v", close, err)
			}
			submissions++
			out.Encode(api.LifecycleCloseResult{Phase: "closed", Reason: "recovery_discarded"})
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	config := fmt.Sprintf(`{"machine":{"id":"mh-11111111111111111111111111111111","lifecycle_generation":"%s"},"fleet":{"deviceId":"d-11111111111111111111111111111111","state":{"machines":[{"machine":"%s","name":"test","origin":"%s"}],"members":[{"kind":"computer","machine":"%s","deviceId":"%s"}]}}}`, caps.StoreIncarnation, host, server.URL, host, device)
	if err := os.WriteFile(filepath.Join(dir, "fleet.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, int) {
		var out bytes.Buffer
		code := Run(t.Context(), append(args, "--json", "--config", dir), strings.NewReader(""), &out, &out)
		return out.String(), code
	}
	text, code := run("capabilities", "--machine-id", host)
	want := fmt.Sprintf(`{"ok":true,"result":{"checkout":"checkout/2","protocol":"lifecycle/4","host":%q,"enrollment":%q,"storeIncarnation":%q,"managedOrchestration":"managed-orchestration/1"}}`+"\n", host, device, caps.StoreIncarnation)
	if code != 0 || text != want {
		t.Fatalf("capabilities exit %d\ngot  %s\nwant %s", code, text, want)
	}
	text, code = run("list")
	if code != 0 || !strings.Contains(text, string(slot.SessionID)) || !strings.Contains(text, `"outstanding":1`) || !strings.Contains(text, `"sessions":[]`) || strings.Contains(text, `"terminalHandle"`) {
		t.Fatalf("cold list %d %s", code, text)
	}
	flags := []string{"--machine-id", host, "--id", key.String(), "--recover-session", string(slot.SessionID), "--if-revision", "4"}
	saved, _ := json.Marshal(conversation)
	text, code = run(append(append([]string{"start", "--conversation", string(saved)}, flags...), "--cwd", "/wrong")...)
	if code == 0 || submissions != 0 {
		t.Fatalf("accepted extraneous launch settings %s", text)
	}
	text, code = run(append([]string{"start", "--conversation", string(saved)}, flags...)...)
	if code == 0 || !strings.Contains(text, "recovery_changed") || submissions != 1 {
		t.Fatalf("missing stale refusal %d %s", code, text)
	}
	explicit := append([]string(nil), flags...)
	explicit[3] = settingsKey.String()
	text, code = run(append([]string{"start", "--use-profile-settings", "--conversation", string(saved)}, explicit...)...)
	if code == 0 || !strings.Contains(text, "recovery_changed") || submissions != 2 {
		t.Fatalf("explicit current profile settings %d %s", code, text)
	}
	text, code = run(append([]string{"close"}, flags...)...)
	if code != 0 || !strings.Contains(text, "recovery_discarded") || submissions != 3 {
		t.Fatalf("discard %d %s", code, text)
	}
}
