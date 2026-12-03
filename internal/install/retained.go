package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

// Uninstall keeps the host's state. A v0.37 uninstall removes the entire
// releases directory, so it cannot leave this compatible-uninstall witness.
const retainedHost = ".uninstalled-managed-host"

func (i *installer) retainedHostIdentity() (string, error) {
	path := filepath.Join(i.dirs.State, "fleet.json")
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	id := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%d:%d:%s", id.Dev, id.Ino, path), nil
}

func (i *installer) needsPredecessorCheck(installed releaseManifest) (bool, error) {
	if installed.Version != "" {
		return installed.predecessor(), nil
	}
	if _, err := os.Lstat(filepath.Join(i.dirs.Data, "current")); !errors.Is(err, os.ErrNotExist) {
		return false, errors.New("current release is incomplete; inspect the installed files before replacing them")
	}
	saved, err := privatefile.Read(filepath.Join(i.dirs.Data, "releases", retainedHost), 8192)
	if err == nil {
		actual, err := i.retainedHostIdentity()
		if err == nil && string(saved) == actual {
			return false, nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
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

// Only certify the fleet file selected by this release's installed gateway.
// XDG_DATA_HOME and XDG_STATE_HOME may change independently between invocations.
func (i *installer) recordUninstalledHost() error {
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
	gateway := i.gatewayServices()[0]
	definition, err := os.ReadFile(gateway.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	owned := !manifest.predecessor()
	for _, key := range []struct{ name, path string }{{"XDG_DATA_HOME", i.dirs.Data}, {"XDG_STATE_HOME", i.dirs.State}} {
		value := filepath.Dir(key.path)
		field := "<key>" + key.name + "</key><string>" + xmlText(value) + "</string>"
		if runtime.GOOS == "linux" {
			field = "\nEnvironment=" + systemdQuote(key.name+"="+value) + "\n"
		}
		owned = owned && strings.Contains(string(definition), field)
	}
	identity, err := i.retainedHostIdentity()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !owned || identity == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return privatefile.WriteFile(path, []byte(identity))
}
