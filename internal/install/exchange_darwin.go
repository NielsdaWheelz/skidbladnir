package install

import "golang.org/x/sys/unix"

func exchangeDirectory(source, target, _ string) error {
	return unix.RenamexNp(source, target, unix.RENAME_SWAP)
}
