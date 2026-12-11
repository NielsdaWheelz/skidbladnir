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
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func TestSessionListNegotiatesScreenStatus(t *testing.T) {
	const machine = "mh-0123456789abcdef0123456789abcdef"
	const enrolled = "d-0123456789abcdef0123456789abcdef"
	const generation api.StoreIncarnation = "01234567-89ab-4def-89ab-0123456789ab"
	var header atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/current" || r.Header.Get(api.LifecycleProtocolHeader) != api.LifecycleProtocol || r.Header.Get(api.CurrentProtocolHeader) != api.CurrentProtocol {
			http.NotFound(w, r)
			return
		}
		header.Store(r.Header.Get(api.StatusProtocolHeader))
		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(api.CurrentPage{
			CurrentProtocol: api.CurrentProtocol,
			Authority:       &api.HostAdvertisement{HostIdentity: api.HostIdentity{Protocol: api.LifecycleProtocol, Host: machine, Enrollment: enrolled, StoreIncarnation: generation}},
			CurrentRevision: api.CurrentRevision{Epoch: string(generation)},
			ObservedAt:      time.Now(),
			Rows:            []api.CurrentRow{},
		})
		if err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	config := fmt.Sprintf(`{"machine":{"id":"mh-11111111111111111111111111111111","lifecycle_generation":"%s"},"fleet":{"deviceId":"d-11111111111111111111111111111111","state":{"machines":[{"machine":"%s","name":"test","origin":"%s"}],"members":[{"kind":"computer","machine":"%s","deviceId":"%s"}]}}}`, generation, machine, server.URL, machine, enrolled)
	if err := os.WriteFile(filepath.Join(dir, "fleet.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ option, protocol string }{
		{"", api.ScreenStatusProtocol}, {"--json", api.ScreenStatusProtocol}, {"--json=screen/2", api.ScreenStatusProtocol},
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
