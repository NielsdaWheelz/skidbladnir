package privatefile

import (
	"os"

	"golang.org/x/sys/unix"
)

func deviceBarrier(file *os.File) error {
	_, err := unix.FcntlInt(file.Fd(), unix.F_FULLFSYNC, 0)
	return err
}
