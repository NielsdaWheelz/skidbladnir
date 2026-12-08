package fleetclient

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
)

func TestMixedInventoryKeepsRowsAndGrantsOnlyKnownActions(t *testing.T) {
	data, err := os.ReadFile("testdata/agy-inventory.json")
	if err != nil {
		t.Fatal(err)
	}
	host := peer{Label: "fixture", Target: fleet.Target{Machine: "mh-0123456789abcdef0123456789abcdef"}}
	value, ok := decodeResponse("list", data, host)
	if !ok {
		t.Fatal("mixed inventory rejected")
	}
	observed := value.(Peer)
	want := []struct {
		key   string
		modes []api.LaunchMode
	}{
		{"shell", []api.LaunchMode{api.LaunchNative}},
		{"codex", []api.LaunchMode{api.LaunchNative, api.LaunchManaged}},
		{"claude", []api.LaunchMode{api.LaunchManaged}},
		{"agy", []api.LaunchMode{api.LaunchNative}},
		{"future", nil},
		{"pending", nil},
	}
	if len(observed.Profiles) != len(want) {
		t.Fatalf("profiles = %+v", observed.Profiles)
	}
	for i, expected := range want {
		actual := observed.Profiles[i]
		if actual.Key != expected.key || !slices.Equal(actual.Interfaces, expected.modes) {
			t.Errorf("profile %d = %+v, want %+v", i, actual, expected)
		}
	}
	if observed.Profiles[3].Unavailable[api.LaunchManaged] != "settings_missing" || observed.Profiles[4].Label != "Future agent" {
		t.Fatalf("profile metadata was lost: %+v", observed.Profiles)
	}
	expected := map[string]string{"shell": "external", "codex": "managed", "future": "unsupported", "future surface": "unsupported"}
	for _, row := range observed.Sessions {
		if row.Open.Kind != expected[row.Name] {
			t.Fatalf("session %s opens as %s", row.Name, row.Open.Kind)
		}
		if row.Open.Kind == "unsupported" {
			if _, failure := row.controlForeground(true); failure == nil {
				t.Fatal("unsupported session granted terminal control")
			}
		}
	}
	if len(observed.Sessions) != 4 {
		t.Fatalf("sessions = %+v", observed.Sessions)
	}
	var invalid api.Inventory
	if err := json.Unmarshal(data, &invalid); err != nil {
		t.Fatal(err)
	}
	invalid.Sessions[2].Open.Target.PaneID = "%9"
	data, err = json.Marshal(invalid)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := decodeResponse("list", data, host); ok {
		t.Fatal("accepted an unsupported provider with a mismatched target")
	}
}
