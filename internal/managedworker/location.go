package managedworker

import (
	"encoding/base64"
	"errors"
	"path/filepath"
)

var ErrSocketUnavailable = errors.New("managed worker socket unavailable")

// SocketPath uses the short directory and binary id to fit Darwin's Unix socket address.
func SocketPath(stateDir string, key []byte) string {
	return filepath.Join(stateDir, "j", base64.RawURLEncoding.EncodeToString(key))
}

func ResultDirectory(stateDir string) string { return filepath.Join(stateDir, "jobs") }
