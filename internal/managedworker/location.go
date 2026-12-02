package managedworker

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/auth"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

var ErrSocketUnavailable = errors.New("managed worker socket unavailable")

// SocketPath uses the short directory and binary id to fit Darwin's Unix socket address.
func SocketPath(stateDir string, key []byte) string {
	return filepath.Join(stateDir, "j", base64.RawURLEncoding.EncodeToString(key))
}

func ResultDirectory(stateDir string) string { return filepath.Join(stateDir, "jobs") }

// InputKeyPath accepts only one of this installation's managed sockets.
func InputKeyPath(stateDir, socket string) (string, error) {
	key, err := base64.RawURLEncoding.DecodeString(filepath.Base(socket))
	if err != nil || len(key) != 16 || socket != SocketPath(stateDir, key) {
		return "", ErrSocketUnavailable
	}
	return filepath.Join(stateDir, "passage-input-keys", filepath.Base(socket)), nil
}

// PrepareInputKey runs inside the session creation queue. A relaunched worker
// with the same socket keeps its existing credential.
func PrepareInputKey(stateDir, socket string) (string, error) {
	path, err := InputKeyPath(stateDir, socket)
	if err != nil {
		return "", err
	}
	data, err := privatefile.Read(path, 43)
	if errors.Is(err, os.ErrNotExist) {
		credential, err := auth.NewCredential()
		if err != nil {
			return "", err
		}
		return path, privatefile.WriteFile(path, []byte(credential.CanonicalBearer()))
	}
	if err != nil {
		return "", err
	}
	if _, err := auth.ParseCredential(string(data)); err != nil {
		return "", ErrSocketUnavailable
	}
	return path, nil
}
