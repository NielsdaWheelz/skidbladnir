package fleetclient

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
)

func TestCurrentImportedDisplayKeepsObservationWithoutDirectOpen(t *testing.T) {
	const server = "v1-0123456789abcdef0123456789abcdef.42.84"
	binding := api.ImportedBinding{Server: server, Session: server + ".1", Pane: "%1", Birth: "42.68"}
	target := api.LiveTarget{Address: api.LiveAddress{Host: "mh-0123456789abcdef0123456789abcdef",
		Enrollment: "d-0123456789abcdef0123456789abcdef", Instance: api.InstanceID(api.NewUUID())}, Binding: binding}
	display := api.Session{TmuxID: "$1", ActivePaneID: binding.Pane, IdentityToken: binding.Session, NameMode: api.NameAutomatic,
		Open: api.SessionOpen{Kind: "external"}, TerminalStatus: api.UnknownStatus(api.ReasonProcessFailed), ForegroundUnknown: true}
	row := api.CurrentRow{Display: &display}
	session, ok := decodeCurrentDisplay(row, target)
	if !ok || !session.ForegroundUnknown || session.Open.Kind != "external" || session.Ref.Root != binding.Birth {
		t.Fatalf("imported display = %+v, ok = %t", session, ok)
	}
	display.ActivePaneID = "%2"
	if _, ok := decodeCurrentDisplay(row, target); ok {
		t.Fatal("accepted a display for another pane")
	}
}

func TestCurrentRecoveryKeepsCheckoutAuthoritySeparate(t *testing.T) {
	caps := api.HostCapabilities{
		Host: "mh-0123456789abcdef0123456789abcdef", Enrollment: "d-0123456789abcdef0123456789abcdef",
		Protocol: api.LifecycleProtocol, Checkout: api.CheckoutProtocol, StoreIncarnation: api.StoreIncarnation(api.NewUUID()),
	}
	now := time.Now()
	rev := api.CurrentRevision{Epoch: api.NewUUID(), Revision: 4}
	for _, tc := range []struct {
		name, protocol string
		repeat         bool
		failure        string
	}{
		{name: "same snapshot", protocol: api.CurrentProtocol},
		{name: "older host", failure: "LifecycleProtocolMismatch"},
		{name: "repeated authority", protocol: api.CurrentProtocol, repeat: true, failure: "protocol_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v2/current" || r.Header.Get(api.CurrentProtocolHeader) != api.CurrentProtocol {
					t.Error("missing current protocol on inventory request")
				}
				row := api.CurrentRow{
					Slot:  api.RecoverySlotRef{SessionID: "00000000-0000-4000-8000-000000000001", Revision: 1},
					State: api.RecoveryCurrentState{Kind: "choose", Reason: "title_ambiguous"},
					Name:  "choose", ObservedAt: now,
				}
				page := api.CurrentPage{CurrentRevision: rev, ObservedAt: now, Rows: []api.CurrentRow{row}}
				if r.URL.Query().Get("cursor") == "" {
					page.CurrentProtocol, page.Authority, page.Next = tc.protocol, &caps, "next"
				} else {
					page.Rows[0].Slot.SessionID = "00000000-0000-4000-8000-000000000002"
					if tc.repeat {
						page.Authority = &caps
					}
				}
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(page); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			client := Client{http: server.Client()}
			got, failure := client.readCurrentPeer(t.Context(), peer{Target: fleet.Target{Origin: server.URL, Machine: caps.Host}}, caps.Enrollment)
			if tc.failure != "" {
				if failure == nil || failure.Code != tc.failure {
					t.Fatalf("got %v, want %s", failure, tc.failure)
				}
				return
			}
			if failure != nil || got.LifecycleAuthority == nil || got.LifecycleAuthority.Checkout != api.CheckoutProtocol ||
				len(got.Pending) != 2 || len(got.Sessions) != 0 {
				t.Fatalf("wrong authority or actionable rows: %+v, %v", got, failure)
			}
		})
	}
}
