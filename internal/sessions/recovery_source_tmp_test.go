//go:build linux

package sessions

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalservice"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func TestOfflineRecoveryCensusRejectsDifferentSource(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	p, err := process.Observe(process.PID(os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	a := tmux.ServerIdentity{Epoch: "v1-" + strings.Repeat("a", 32), PID: strconv.Itoa(int(p.PID)), StartTime: "1"}
	empty := a
	empty.Epoch = ""
	b := a
	b.Epoch = "v1-" + strings.Repeat("b", 32)
	exact := (terminalservice.Observation{Server: p}).Source(tmux.ServerObservation{Identity: a})
	emptyExact := (terminalservice.Observation{Server: p}).Source(tmux.ServerObservation{Identity: empty})
	badStart := p
	badStart.StartIdentity += "0"
	reused := (terminalservice.Observation{Server: badStart}).Source(tmux.ServerObservation{Identity: a})
	var absent terminalservice.Source
	for _, trial := range []struct {
		name     string
		expected terminalservice.Source
		actual   tmux.ServerIdentity
		changed  bool
	}{
		{"same unstamped empty", emptyExact, empty, false},
		{"same stamped empty", exact, a, false},
		{"same absent", absent, tmux.ServerIdentity{}, false},
		{"replacement empty", exact, b, true},
		{"lost", exact, tmux.ServerIdentity{}, true},
		{"appeared empty", absent, b, true},
		{"same tmux pid and epoch but different kernel birth", reused, a, true},
	} {
		t.Run(trial.name, func(t *testing.T) {
			a := trial.actual
			script := "#!/bin/sh\n" + fmt.Sprintf(`
if [ "$3" = "-L" ]; then
  printf 'error connecting to /fixture-raw (No such file or directory)\n' >&2
  exit 1
fi
case "$3" in
  display-message) printf '%%s|%%s|%%s|0\n' %q %q %q ;;
  source-file) printf 'B%%s|%%s|%%s|\nE%%s|%%s|%%s|\n' %q %q %q %q %q %q ;;
  *) exit 17 ;;
esac
`, a.Epoch, a.PID, a.StartTime, a.Epoch, a.PID, a.StartTime, a.Epoch, a.PID, a.StartTime)
			if a == (tmux.ServerIdentity{}) {
				script = "#!/bin/sh\nprintf 'error connecting to /fixture (No such file or directory)\\n' >&2\nexit 1\n"
			}
			binary := filepath.Join(dir, "tmux")
			if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(fmt.Sprintf("#!/bin/sh\nprintf 'MainPID=%d\\n'\n", p.PID)), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir)
			client, err := tmux.New(binary, "")
			if err != nil {
				t.Fatal(err)
			}
			batch, err := (&Manager{tmux: client}).ObserveRecoverySelectionsFrom(ctx, trial.expected)
			if trial.changed && !errors.Is(err, tmux.WorkspaceSourceChanged) || !trial.changed && err != nil || len(batch.Selections) != 0 {
				t.Fatalf("wanted changed=%t, got %d selections, %v", trial.changed, len(batch.Selections), err)
			}
		})
	}
}
