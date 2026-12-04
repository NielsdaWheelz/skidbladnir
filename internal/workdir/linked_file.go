package workdir

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/sys/unix"
)

// ResolveLinkedFile walks the authored local path, checking exclusions before
// touching each directory, including a symlink's actual destination. Merely
// displaying links in a conversation never calls this function.
func ResolveLinkedFile(path string, private []string) (string, os.FileInfo, error) {
	if !filepath.IsAbs(path) || strings.HasPrefix(path, "//") || strings.ContainsRune(path, '\\') || strings.ContainsFunc(path, unicode.IsControl) {
		return "", nil, Unavailable
	}
	denied, err := remoteMounts()
	if err != nil || slices.Contains(denied, "/") {
		return "", nil, Unavailable
	}
	denied = append(denied, "/dev", "/proc", "/sys", "/net", "/Network/Servers")
	var privateDirs []os.FileInfo
	for _, p := range private {
		if filepath.IsAbs(p) {
			denied = append(denied, filepath.Clean(p))
			if owner, err := os.Stat(p); err == nil && owner.IsDir() {
				privateDirs = append(privateDirs, owner)
			}
		}
	}
	current := "/"
	parts := strings.Split(path, "/")
	for links := 0; len(parts) > 0; {
		part := parts[0]
		parts = parts[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			current = filepath.Dir(current)
			continue
		}
		current = filepath.Join(current, part)
		if slices.ContainsFunc(denied, func(root string) bool { return sameMountName(root, current) }) {
			return "", nil, Unavailable
		}
		info, err := os.Lstat(current)
		if err != nil {
			if os.IsPermission(err) {
				return "", nil, err
			}
			return "", nil, Unavailable
		}
		if !materialized(info) || info.IsDir() && slices.ContainsFunc(privateDirs, func(dir os.FileInfo) bool { return os.SameFile(dir, info) }) {
			return "", nil, Unavailable
		}
		if info.Mode()&os.ModeSymlink != 0 {
			destination, err := os.Readlink(current)
			if err != nil || links >= 40 || strings.HasPrefix(destination, "//") || strings.ContainsRune(destination, '\\') {
				return "", nil, Unavailable
			}
			links++
			current = filepath.Dir(current)
			if filepath.IsAbs(destination) {
				current = "/"
			}
			parts = append(strings.Split(destination, "/"), parts...)
			continue
		}
		if len(parts) == 0 && info.Mode().IsRegular() {
			// Check the gateway process's effective access without reading file contents.
			if err := unix.Access(current, unix.R_OK); err != nil {
				return "", nil, err
			}
			return current, info, nil
		}
		if !info.IsDir() {
			return "", nil, Unavailable
		}
	}
	return "", nil, Unavailable
}

// OpenLinkedFile holds the exact regular inode observed in the selection.
func OpenLinkedFile(path string, selected os.FileInfo) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, selected) {
		f.Close()
		return nil, Unavailable
	}
	return f, nil
}
