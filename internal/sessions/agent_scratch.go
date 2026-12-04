package sessions

import (
	"errors"
	"os"
	"path/filepath"
)

// A scratch session owns an ordinary folder. All sessions and schedules that
// use it keep that same working directory if it becomes a named project.
func (manager *Manager) newScratch(launchID string) (string, error) {
	root := filepath.Join(filepath.Dir(manager.recovery.path), "scratch")
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	for dir := root; ; dir = filepath.Dir(dir) {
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
	dir := filepath.Join(root, launchID)
	return dir, os.MkdirAll(dir, 0700)
}
