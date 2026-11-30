//go:build darwin && cgo

package macnotifications

/*
#cgo CFLAGS: -fblocks
#cgo LDFLAGS: -framework CoreFoundation
#include <stdlib.h>
int skid_setup_request(const char *name, double timeout);
*/
import "C"

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"

	"github.com/NielsdaWheelz/skidbladnir/internal/appdir"
	"github.com/NielsdaWheelz/skidbladnir/internal/attention"
)

// Own holds the private file lock for the app's lifetime. The name belongs to
// its open inode and remains stable across directory aliases and renames.
func Own(directory string, run func(string) error) error { return withEndpoint(directory, true, run) }

func withEndpoint(directory string, owner bool, run func(string) error) error {
	flags := os.O_RDONLY
	if owner {
		if err := os.MkdirAll(directory, 0700); err != nil {
			return err
		}
		flags = os.O_CREATE | os.O_RDWR
	}
	file, err := os.OpenFile(filepath.Join(directory, "notifications.sock.lock"), flags, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	if owner {
		if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			return err
		}
	}
	var stat syscall.Stat_t
	if err := syscall.Fstat(int(file.Fd()), &stat); err != nil {
		return err
	}
	if stat.Mode&syscall.S_IFMT != syscall.S_IFREG {
		return attention.ErrUnavailable
	}
	return run(fmt.Sprintf("dev.niels.skidbladnir.setup.%d.%d.%d", os.Getuid(), stat.Dev, stat.Ino))
}

// Setup waits for the running app to present the window for this state directory.
func Setup(ctx context.Context) error {
	directory, err := appdir.State()
	if err != nil {
		return attention.ErrUnavailable
	}
	err = withEndpoint(directory, false, func(name string) error {
		timeout := 3 * time.Second
		if deadline, ok := ctx.Deadline(); ok {
			timeout = min(timeout, time.Until(deadline))
		}
		if ctx.Err() != nil || timeout <= 0 {
			return attention.ErrUnavailable
		}
		port := C.CString(name)
		defer C.free(unsafe.Pointer(port))
		if C.skid_setup_request(port, C.double(timeout.Seconds())) == 0 {
			return attention.ErrUnavailable
		}
		return nil
	})
	if err != nil {
		return attention.ErrUnavailable
	}
	return nil
}
