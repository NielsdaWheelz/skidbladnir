// Package appdir resolves skid's application directories on the local host.
package appdir

import (
	"errors"
	"os"
	"path/filepath"
)

type Directories struct{ Home, Config, Data, State, Bin string }

// All resolves the installer and gateway layout in diagnostic order.
func All() (Directories, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Directories{}, err
	}
	config, err := directory("XDG_CONFIG_HOME", ".config")
	if err != nil {
		return Directories{}, err
	}
	data, err := directory("XDG_DATA_HOME", ".local/share")
	if err != nil {
		return Directories{}, err
	}
	state, err := State()
	if err != nil {
		return Directories{}, err
	}
	return Directories{Home: home, Config: config, Data: data, State: state, Bin: filepath.Join(home, ".local", "bin")}, nil
}

// State resolves only the private state location. An explicit root needs no home.
func State() (string, error) { return directory("XDG_STATE_HOME", ".local/state") }

func directory(key, fallback string) (string, error) {
	root := os.Getenv(key)
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(home, fallback)
	}
	if !filepath.IsAbs(root) {
		return "", errors.New(key + " must be absolute")
	}
	return filepath.Join(root, "skidbladnir"), nil
}
