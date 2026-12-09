package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

func TestFamilyRoutesFollowPublishedPeerEnrollment(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	remote := "mh-" + strings.Repeat("b", 32)
	enrollment := "d-" + strings.Repeat("b", 32)
	server := "v1-" + strings.Repeat("1", 32) + ".10.20"
	target := api.LiveTarget{Address: api.LiveAddress{Host: remote, Enrollment: enrollment, Instance: api.InstanceID(api.NewUUID())},
		Binding: api.OwnedBinding{Server: server, Session: server + ".1", Pane: "%0", Generation: api.NewUUID()}}
	expected := api.ParentBinding{Child: api.ParentEndpoint{Target: target, SessionID: api.RecoverySessionID(api.NewUUID()), Incarnation: api.StoreIncarnation(api.NewUUID())}, Revision: api.BaseParentRevision}
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/v2/instances/"+string(target.Address.Instance)+"/parent" || r.Header.Get("Skidbladnir-Machine") != remote || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("wrong enrolled peer request")
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(expected); err != nil {
			t.Error(err)
		}
	}))
	defer peer.Close()
	local := fleet.Local{Bearer: "fixture"}
	routes := fleetclient.New(dir, local)
	g := New(t.Context(), Config{StateDir: dir, Peers: routes})
	if g.peers == nil {
		t.Fatal("gateway failed to retain the published roster")
	}
	read := func(want bool) {
		t.Helper()
		before := calls.Load()
		got, err := g.ReadLifecycleParent(t.Context(), target)
		if want {
			if err != nil || got.Child != expected.Child || got.Revision != expected.Revision || calls.Load() != before+1 {
				t.Fatalf("published enrollment failed to route: %v", err)
			}
		} else if err == nil || calls.Load() != before {
			t.Fatal("called an unregistered peer")
		}
	}
	read(false)
	local.Machines = []fleet.Machine{{Machine: remote, Origin: peer.URL}}
	local.Members = []fleet.Member{{Kind: "computer", Machine: remote, DeviceID: enrollment}}
	routes.Adopt(local)
	read(true)
	local.Members[0].DeviceID = "d-" + strings.Repeat("c", 32)
	routes.Adopt(local)
	read(false)
}
