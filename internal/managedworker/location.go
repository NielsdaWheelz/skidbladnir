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
	return filepath.Join(SocketDirectory(stateDir), base64.RawURLEncoding.EncodeToString(key))
}

func SocketDirectory(stateDir string) string { return filepath.Join(stateDir, "j") }

// ResultDirectory retains the existing path for review seals and tombstones.
func ResultDirectory(stateDir string) string { return filepath.Join(stateDir, "jobs") }

// SocketKey accepts only one of this installation's managed sockets.
func SocketKey(stateDir, socket string) ([]byte, error) {
	key, err := base64.RawURLEncoding.DecodeString(filepath.Base(socket))
	if err != nil || len(key) != 16 || socket != SocketPath(stateDir, key) {
		return nil, ErrSocketUnavailable
	}
	return key, nil
}

func InputKeyPath(stateDir, socket string) (string, error) {
	if _, err := SocketKey(stateDir, socket); err != nil {
		return "", err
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
