package install

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

// Uninstall keeps the host's state. A v0.37 uninstall removes the entire
// releases directory, so it cannot leave this compatible-uninstall witness.
const retainedHost = ".uninstalled-managed-host"

func (i *installer) retainedHostIdentity() (string, error) {
	if _, err := os.Stat(filepath.Join(i.dirs.State, "fleet.json")); err != nil {
		return "", err
	}
	token, err := privatefile.Read(filepath.Join(i.dirs.State, retainedHost), 128)
	if err != nil {
		return "", err
	}
	return i.dirs.State + "\n" + string(token), nil
}

func (i *installer) retainedHostWitness() (string, error) {
	saved, err := privatefile.Read(filepath.Join(i.dirs.Data, "releases", retainedHost), 8192)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	actual, err := i.retainedHostIdentity()
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil || string(saved) != actual {
		return "", err
	}
	return actual, nil
}

// Once the new release owns the state, its next uninstall must issue a new
// pair. Do this even if a running worker requires retention of all payloads.
func (i *installer) clearRetainedHost() error {
	for _, dir := range []string{filepath.Join(i.dirs.Data, "releases"), i.dirs.State} {
		if err := os.Remove(filepath.Join(dir, retainedHost)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (i *installer) needsPredecessorCheck(installed releaseManifest) (bool, error) {
	if installed.Version != "" {
		return installed.predecessor(), nil
	}
	if _, err := os.Lstat(filepath.Join(i.dirs.Data, "current")); !errors.Is(err, os.ErrNotExist) {
		return false, errors.New("current release is incomplete; inspect the installed files before replacing them")
	}
	witness, err := i.retainedHostWitness()
	if witness != "" || err != nil {
		return false, err
	}

	// Client drafts and the installer's own lock do not constitute a host.
	// A partial host without its fleet identity cannot authorize replacement.
	entries, err := os.ReadDir(i.dirs.State)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	for _, entry := range entries {
		switch entry.Name() {
		case "fleet.json", "workspace.json", "jobs", "j", "agent-writers", "passage-actions.json", "parent-edit.json", "parent-edit.format":
			return true, nil
		}
		if strings.HasPrefix(entry.Name(), "session-branches-") {
			return true, nil
		}
	}
	return false, nil
}

// Only certify the state directory selected by this release's installed gateway.
// XDG_DATA_HOME and XDG_STATE_HOME may change independently between invocations.
func (i *installer) recordUninstalledHost(ctx context.Context) error {
	path := filepath.Join(i.dirs.Data, "releases", retainedHost)
	current := filepath.Join(i.dirs.Data, "current")
	manifest, err := readManifest(filepath.Join(current, "release.json"))
	if errors.Is(err, os.ErrNotExist) {
		if _, err := os.Lstat(current); errors.Is(err, os.ErrNotExist) {
			return nil // A retry after unlinking current keeps the earlier witness.
		}
		return errors.New("current release is incomplete; inspect the installed files before removing them")
	}
	if err != nil {
		return err
	}
	_, err = os.Stat(filepath.Join(i.dirs.State, "fleet.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if manifest.predecessor() || err != nil {
		return i.clearRetainedHost()
	}
	// A coherent copy of either store preserves its witness. Restoring an old
	// state directory at exactly the same path cannot inherit this uninstall.
	protocol, err := runtimeProtocol(ctx, filepath.Join(current, "managed", "bin", "skid-managed-worker"), "--session-protocol")
	if err != nil {
		return err
	}
	token := rand.Text() + "\n" + strings.TrimSuffix(protocol, "\n")
	if err := privatefile.WriteFile(filepath.Join(i.dirs.State, retainedHost), []byte(token)); err != nil {
		return err
	}
	return privatefile.WriteFile(path, []byte(i.dirs.State+"\n"+token))
}
