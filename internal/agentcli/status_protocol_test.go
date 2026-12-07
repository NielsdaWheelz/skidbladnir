package agentcli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func TestSessionListNegotiatesScreenStatus(t *testing.T) {
	const machine = "mh-0123456789abcdef0123456789abcdef"
	var header atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sessions" {
			http.NotFound(w, r)
			return
		}
		header.Store(r.Header.Get(api.StatusProtocolHeader))
		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(api.Inventory{
			Machine: api.Machine{Handle: machine}, Sessions: []api.Session{},
			Recovery: api.InventoryRecovery{Recovery: api.Recovery{State: api.RecoveryTracking}},
		})
		if err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	config := fmt.Sprintf(`{"fleet":{"state":{"machines":[{"machine":"%s","name":"test","origin":"%s"}]}}}`, machine, server.URL)
	if err := os.WriteFile(filepath.Join(dir, "fleet.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ option, protocol string }{
		{"", api.ScreenStatusProtocol}, {"--json", ""}, {"--json=screen/1", api.ScreenStatusProtocol},
	} {
		args := []string{"list", "--config", dir}
		if test.option != "" {
			args = append(args, test.option)
		}
		var out bytes.Buffer
		header.Store("unobserved")
		if code := Run(t.Context(), args, strings.NewReader(""), &out, &out); code != 0 {
			t.Fatalf("list %s: exit %d: %s", test.option, code, out.String())
		}
		if got := header.Load(); got != test.protocol {
			t.Errorf("list %s: requested protocol %q, want %q", test.option, got, test.protocol)
		}
	}
}
