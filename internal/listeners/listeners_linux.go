package listeners

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func processSockets(pid int) ([]socket, error) {
	root := fmt.Sprintf("/proc/%d", pid)
	entries, err := os.ReadDir(filepath.Join(root, "fd"))
	if err != nil {
		return nil, err
	}
	inodes := map[string]bool{}
	for _, entry := range entries {
		s, err := os.Readlink(filepath.Join(root, "fd", entry.Name()))
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(s, "socket:[") && strings.HasSuffix(s, "]") {
			inodes[s[8:len(s)-1]] = true
		}
	}
	if len(inodes) == 0 {
		return nil, nil
	}
	unknown := len(inodes)
	var result []socket
	for _, name := range []string{"tcp", "tcp6"} {
		data, err := os.ReadFile(filepath.Join(root, "net", name))
		if name == "tcp6" && os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n")[1:] {
			fields := strings.Fields(line)
			if len(fields) < 10 {
				return nil, errors.New("invalid TCP table")
			}
			if !inodes[fields[9]] {
				continue
			}
			unknown--
			if fields[3] != "0A" {
				continue
			}
			host, portText, _ := strings.Cut(fields[1], ":")
			ip, err := hex.DecodeString(host)
			if err != nil || (len(ip) != 4 && len(ip) != 16) {
				return nil, errors.New("invalid TCP address")
			}
			port, err := strconv.ParseUint(portText, 16, 16)
			if err != nil || port == 0 {
				return nil, errors.New("invalid TCP port")
			}
			// procfs prints each network-address word in native byte order.
			for i := 0; i < len(ip); i += 4 {
				binary.BigEndian.PutUint32(ip[i:], binary.NativeEndian.Uint32(ip[i:]))
			}
			result = append(result, socket{net.IP(ip).String(), int(port), fields[9]})
		}
	}
	// A socket may have been inherited from a different network namespace.
	// The local namespace's TCP table cannot say whether it also listens.
	if unknown != 0 {
		return result, errors.New("unverified socket descriptor")
	}
	return result, nil
}

func terminate(pid int, verify func() bool) string {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return "cannot verify process identity"
	}
	defer unix.Close(fd)
	if !verify() {
		return "listener changed · refresh and select again"
	}
	if unix.PidfdSendSignal(fd, unix.SIGTERM, nil, 0) != nil {
		return "could not signal the selected process"
	}
	return "stop requested"
}
