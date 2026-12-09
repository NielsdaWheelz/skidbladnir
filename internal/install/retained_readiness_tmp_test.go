package install

import (
	"errors"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalservice"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func TestLiveUpgradeRetainsOnlyTheSelectedTerminalSource(t *testing.T) {
	server := tmux.ServerObservation{Identity: tmux.ServerIdentity{Epoch: "v1-" + strings.Repeat("a", 32), PID: "9", StartTime: "12"}}
	a := (terminalservice.Observation{Server: process.Observation{StartIdentity: "33"}}).Source(server)
	b := (terminalservice.Observation{Server: process.Observation{StartIdentity: "34"}}).Source(server)
	for _, trial := range []struct {
		name, version string
		observed      terminalservice.Source
		retained      *retainedTerminal
		pass, changed bool
	}{
		{"new strict", tmux.PinnedVersion, a, nil, true, false},
		{"old strict", "3.8-skid3", a, nil, false, false},
		{"old same live source", "3.8-skid3", a, &retainedTerminal{a, "3.8-skid3"}, true, false},
		{"public predecessor same live source", "3.8-skid1", a, &retainedTerminal{a, "3.8-skid1"}, true, false},
		{"format three cannot borrow public predecessor pin", "3.8-skid1", a, &retainedTerminal{a, "3.8-skid3"}, false, false},
		{"unknown same live source", "3.8-skid2", a, &retainedTerminal{a, "3.8-skid3"}, false, false},
		{"old replacement", "3.8-skid3", b, &retainedTerminal{a, "3.8-skid3"}, false, true},
		{"new replacement", tmux.PinnedVersion, b, &retainedTerminal{a, "3.8-skid3"}, false, true},
	} {
		t.Run(trial.name, func(t *testing.T) {
			err := checkTerminalReadiness(trial.version, trial.observed, trial.retained)
			if (err == nil) != trial.pass || errors.Is(err, tmux.WorkspaceSourceChanged) != trial.changed {
				t.Fatalf("unexpected admission: %v", err)
			}
		})
	}
}
