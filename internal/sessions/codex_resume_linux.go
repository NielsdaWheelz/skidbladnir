package sessions

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
	"golang.org/x/sys/unix"
)

// The kernel names the acquiring PID and file in /proc/locks. Waiters have an
// extra "->" field. A lock on another inode, including a prior rollout, is unrelated.
func (m *Manager) codexResumeOwner(ctx context.Context, fg processinfo.Observation, home, thread string) (owned, explicitBypass bool) {
	pid := strconv.Itoa(int(fg.PID))
	proc := filepath.Join("/proc", pid)
	if m.codexWriterDigest(ctx, fg.Executable, fg.PID, home) == "" || !localCodexFilesystem(home) {
		return false, false
	}
	argv, err := os.ReadFile(filepath.Join(proc, "cmdline"))
	if err != nil || !bytes.HasSuffix(argv, []byte("\x00resume\x00"+thread+"\x00")) {
		return false, false
	}
	var st unix.Stat_t
	if unix.Stat(filepath.Join(home, "thread-writer-locks", thread+".lock"), &st) != nil {
		return false, false
	}
	locks, err := os.ReadFile("/proc/locks")
	if err != nil {
		return false, false
	}
	key := fmt.Sprintf("%02x:%02x:%d", unix.Major(st.Dev), unix.Minor(st.Dev), st.Ino)
	for line := range strings.SplitSeq(string(locks), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 8 && fields[1] == "FLOCK" && fields[2] == "ADVISORY" && fields[3] == "WRITE" && fields[4] == pid && fields[5] == key && fields[6] == "0" && fields[7] == "EOF" {
			// Only the deployed wrapper's first option can be the shell's
			// permission alias. A model or config value is never policy proof.
			args := bytes.Split(argv, []byte{0})[1:]
			if len(args) > 3 && string(args[0]) == "--no-daemon" && string(args[1]) == "-c" && bytes.HasPrefix(args[2], []byte("shell_environment_policy.set.SKID_REPLY_TO=")) {
				args = args[3:]
			}
			return true, len(args) > 0 && (string(args[0]) == "--yolo" || string(args[0]) == "--dangerously-bypass-approvals-and-sandbox")
		}
	}
	return false, false
}
