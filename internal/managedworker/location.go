package managedworker

import (
	"encoding/base64"
	"errors"
	"path/filepath"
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
