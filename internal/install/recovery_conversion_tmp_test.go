package install

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func TestOfflineRecoveryPublicationKeepsOriginalOnSourceChange(t *testing.T) {
	for _, when := range []string{"same source", "before fence", "during layout"} {
		t.Run(when, func(t *testing.T) {
			dir := t.TempDir()
			host, enrollment := "mh-"+strings.Repeat("a", 32), "d-"+strings.Repeat("b", 32)
			from, to := api.NewUUID(), api.NewUUID()
			fleetPath, handlePath := filepath.Join(dir, "fleet.json"), filepath.Join(dir, "machine-handle")
			original := []byte(fmt.Sprintf(`{"machine":{"id":%q,"lifecycle_generation":%q},"fleet":{"deviceId":%q,"state":{"members":[{"deviceId":%q,"kind":"computer","machine":%q}]}}}`, host, from, enrollment, enrollment, host))
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(privatefile.WriteAuthority(fleetPath, original))
			must(privatefile.WriteAuthority(handlePath, []byte(fmt.Sprintf(`{"id":%q,"minimum_store_format":2,"bootstrap_generation":%q}`, host, from))))
			old, err := fleet.ReadRecoveryAuthority(dir, handlePath)
			must(err)
			must(old.BackupForRecovery(filepath.Join(dir, "lifecycle-before-"+to)))

			changed := when == "before fence"
			layoutCalls := 0
			publishing, err := publishStagedRecovery(old, to, func() error {
				layoutCalls++
				changed = when == "during layout"
				return nil
			}, func() error {
				if changed {
					return tmux.WorkspaceSourceChanged
				}
				return nil
			})
			current, readErr := fleet.ReadRecoveryAuthority(dir, handlePath)
			must(readErr)
			switch when {
			case "same source":
				if err != nil || !publishing || layoutCalls != 1 || current.Local.LifecycleGeneration != to {
					t.Fatalf("same source did not publish: %v, %+v", err, current)
				}
			case "before fence":
				if !errors.Is(err, tmux.WorkspaceSourceChanged) || publishing || layoutCalls != 0 || current.Fenced || current.Local.LifecycleGeneration != from {
					t.Fatalf("source changed before fence: %v, %+v", err, current)
				}
			case "during layout":
				if !errors.Is(err, tmux.WorkspaceSourceChanged) || !publishing || layoutCalls != 1 || !current.Fenced || !current.Upgrade || current.Local.LifecycleGeneration != from {
					t.Fatalf("source changed before publication: %v, %+v", err, current)
				}
			}
			if when != "same source" {
				body, err := privatefile.ReadAll(fleetPath)
				must(err)
				if string(body) != string(original) {
					t.Fatal("published the staged authority from the wrong source")
				}
			}
		})
	}
}
