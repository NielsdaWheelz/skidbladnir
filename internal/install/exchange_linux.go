package install

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func exchangeDirectory(source, target, stage string) error {
	swap := func(a, b string) error {
		return unix.Renameat2(unix.AT_FDCWD, a, unix.AT_FDCWD, b, unix.RENAME_EXCHANGE)
	}
	err := swap(source, target)
	if err != unix.EINVAL {
		return err
	}
	// Linux returns EINVAL for both invalid operands and an unsupported flag.
	// Two empty siblings in staging are valid operands on this filesystem.
	a, b := filepath.Join(stage, "exchange-a"), filepath.Join(stage, "exchange-b")
	for _, dir := range []string{a, b} {
		if err := os.Mkdir(dir, 0700); err != nil {
			return err
		}
	}
	switch probe := swap(a, b); probe {
	case nil:
		return err
	case unix.EINVAL:
		return unix.EOPNOTSUPP
	default:
		return probe
	}
}
