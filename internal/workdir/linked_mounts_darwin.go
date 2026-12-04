package workdir

import (
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
	"golang.org/x/text/unicode/norm"
)

// Check name aliases before touching a possible automount. Darwin filesystems
// commonly fold case and canonical Unicode composition in lookups.
func sameMountName(a, b string) bool {
	return strings.EqualFold(norm.NFD.String(a), norm.NFD.String(b))
}

func materialized(info os.FileInfo) bool {
	return info.Sys().(*syscall.Stat_t).Flags&unix.SF_DATALESS == 0
}

func remoteMounts() ([]string, error) {
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil {
		return nil, err
	}
	mounts := make([]unix.Statfs_t, n+1)
	n, err = unix.Getfsstat(mounts, unix.MNT_NOWAIT)
	if err != nil || n >= len(mounts) {
		return nil, Unavailable
	}
	var denied []string
	for _, mount := range mounts[:n] {
		if mount.Flags&unix.MNT_LOCAL == 0 || unix.ByteSliceToString(mount.Fstypename[:]) == "autofs" {
			denied = append(denied, unix.ByteSliceToString(mount.Mntonname[:]))
		}
	}
	return denied, nil
}
