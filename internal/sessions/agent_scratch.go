package sessions

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// Inspection and creation select the same canonical directory for this id.
func (manager *Manager) scratchPath(launchID string) (string, error) {
	if !api.ValidUUID(launchID) {
		return "", ErrWorkspaceTrustInvalid
	}
	state, err := filepath.EvalSymlinks(filepath.Dir(manager.recovery.path))
	if err != nil {
		return "", err
	}
	root := filepath.Join(state, "scratch")
	if _, err := os.Lstat(root); err == nil {
		root, err = filepath.EvalSymlinks(root)
		if err != nil {
			return "", err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	path := filepath.Join(root, launchID)
	if info, err := os.Lstat(path); err == nil {
		if !info.IsDir() {
			return "", ErrWorkspaceTrustInvalid
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	for dir := path; ; dir = filepath.Dir(dir) {
		_, err := os.Lstat(filepath.Join(dir, ".git"))
		if err == nil {
			return "", errors.New("scratch folders require a skid data directory outside a git checkout")
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	return path, nil
}

// A scratch session keeps this directory if it becomes a named project.
func (manager *Manager) newScratch(launchID, expected string) (string, error) {
	path, err := manager.scratchPath(launchID)
	if err != nil {
		return "", err
	}
	if expected != "" && path != expected {
		return "", ErrWorkspaceTrustConflict
	}
	return path, os.MkdirAll(path, 0700)
}
