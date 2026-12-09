package privatefile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
)

// WriteAuthority persists contents before rename, then persists the name and
// completes a device barrier. Errors after rename leave publication uncertain.
func WriteAuthority(path string, data []byte) error {
	return writeStream(path, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	}, deviceBarrier, func() error { return barrierPath(path) })
}

// SealAuthority syncs an already closed file and its name on a supported local filesystem.
func SealAuthority(path string) error {
	if err := barrierPath(path); err != nil {
		return err
	}
	if err := SyncDirectory(filepath.Dir(path)); err != nil {
		return err
	}
	return barrierPath(path)
}

func barrierPath(path string) error {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	return errors.Join(deviceBarrier(file), file.Close())
}
