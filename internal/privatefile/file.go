// Package privatefile owns private local state files: 0600 regular files, read
// with an optional size bound, and durable replacement and removal. A missing
// parent directory is created 0700; callers own an existing directory's mode.
// No other package syncs a directory.
package privatefile

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Open opens a private regular file. Callers own the directory and access it
// only through private file producers.
func Open(path string) (*os.File, error) {
	return open(path, false)
}

// OpenSealed also accepts an owned attachment sealed read-only for the provider.
func OpenSealed(path string) (*os.File, error) {
	return open(path, true)
}

func open(path string, sealed bool) (*os.File, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	mode := info.Mode().Perm()
	if !info.Mode().IsRegular() || (mode != 0600 && !(sealed && mode == 0400)) {
		return nil, errors.New("private state must be a private regular file")
	}
	return os.Open(path)
}

// ReadAll reads an owned document whose writer does not impose a size limit.
func ReadAll(path string) ([]byte, error) {
	file, err := Open(path)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(file)
	return data, errors.Join(err, file.Close())
}

// Read returns one private (0600) regular file of at most limit bytes. A missing
// file reports an error that matches os.ErrNotExist.
func Read(path string, limit int) ([]byte, error) {
	file, err := Open(path)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err = errors.Join(err, file.Close()); err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, errors.New("private state too large")
	}
	return data, nil
}

// WriteFile replaces one private file. The caller serializes competing writes.
// An error may follow rename: callers must never interpret it as proof that the
// replacement did not happen (in particular, when fencing an authority).
func WriteFile(path string, data []byte) error {
	return WriteStream(path, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

// WriteStream provides the same durable replacement for data too large to buffer.
func WriteStream(path string, write func(io.Writer) error) error {
	return writeStream(path, write, (*os.File).Sync, nil)
}

func writeStream(path string, write func(io.Writer) error, syncFile func(*os.File) error, after func() error) (result error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("create private directory: %w", err)
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".skid-*")
	if err != nil {
		return fmt.Errorf("create private file: %w", err)
	}
	temporary := file.Name()
	defer func() {
		if err := os.Remove(temporary); err != nil && !errors.Is(err, os.ErrNotExist) {
			result = errors.Join(result, fmt.Errorf("remove temporary private file: %w", err))
		}
	}()
	if err := write(file); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := syncFile(file); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		return err
	}
	if err := SyncDirectory(filepath.Dir(path)); err != nil {
		return err
	}
	if after != nil {
		return after()
	}
	return nil
}

// Remove durably deletes one private file; a missing file is already deleted.
func Remove(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return SyncDirectory(filepath.Dir(path))
}

// Sync makes a reopened, visible replacement durable without changing its bytes.
// The caller excludes competing writers.
func Sync(path string) error {
	file, err := Open(path)
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close(), SyncDirectory(filepath.Dir(path)))
}

// SyncDirectory makes a new directory entry, rename or unlink in path durable.
func SyncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}
