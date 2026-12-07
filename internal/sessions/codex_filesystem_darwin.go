package sessions

import "golang.org/x/sys/unix"

func localCodexFilesystem(path string) bool {
	var stat unix.Statfs_t
	return unix.Statfs(path, &stat) == nil && stat.Flags&unix.MNT_LOCAL != 0 && unix.ByteSliceToString(stat.Fstypename[:]) == "apfs"
}
