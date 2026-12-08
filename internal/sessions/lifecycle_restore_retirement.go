package sessions

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

// The authenticated worker can stay alive after committing a provider drain.
// Its native disposition survives a lost reply and can veto active adoption.
func (m *Manager) CheckRestoreRetirements(q LegacyLaunchQualification) error {
	for _, w := range q.Writers {
		b, managed := w.Binding.(api.ManagedBinding)
		if w.Phase != "active" || !managed {
			continue
		}
		path := filepath.Join(managedworker.ResultDirectory(filepath.Dir(m.recovery.path)), "managed-"+filepath.Base(w.Socket)+".retired.json")
		raw, err := privatefile.Read(path, 4096)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		var r retirementReceipt
		if err = strictjson.Decode(raw, &r); err != nil || !api.ValidUUID(r.ID) || !api.ValidUUID(r.Epoch) || !api.ValidAgentThread(r.Thread) {
			return errors.New("unverifiable managed retirement journal")
		}
		switch r.State {
		case "blocked":
		case "retired":
			if r.Thread == b.Conversation && r.Epoch == b.Epoch {
				return fmt.Errorf("retirement %s remains live after provider disposition", r.ID)
			}
		default:
			return fmt.Errorf("retirement %s has unresolved provider custody (%s)", r.ID, r.State)
		}
	}
	return nil
}
