package workdir

import (
	"bufio"
	"os"
	"strings"
)

func sameMountName(a, b string) bool { return a == b }
func materialized(os.FileInfo) bool  { return true }

// The kernel mount table can identify remote and automatic mounts without
// touching them. FUSE implementations can be remote even on a local-looking path.
func remoteMounts() ([]string, error) {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var denied []string
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, "\\")
	rows := bufio.NewScanner(f)
	for rows.Scan() {
		mount, source, ok := strings.Cut(rows.Text(), " - ")
		fields, device := strings.Fields(mount), strings.Fields(source)
		if !ok || len(fields) < 5 || len(device) < 2 {
			return nil, Unavailable
		}
		switch device[0] {
		case "nfs", "nfs4", "smb3", "cifs", "smbfs", "ceph", "coda", "afs", "9p", "autofs", "davfs", "fuse", "fusectl":
		default:
			if !strings.HasPrefix(device[0], "fuse.") {
				continue
			}
		}
		denied = append(denied, unescape.Replace(fields[4]))
	}
	return denied, rows.Err()
}
