package sessions

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// Compare these digests only across a previously observed direct foreground
// provider and its same root shell's successful wait. A single report cannot
// establish either the stopped process's identity or an intentional UI action.
func nativeShellWaitKey(server tmux.ServerIdentity, pane tmux.PaneProcess, root process.Observation, fg *process.Observation, env map[string]string, files map[string]os.FileInfo, returnedLaunch string) (key, nonce string) {
	if root.ExecutableBase() != "zsh" || root.PID <= 0 || root.StartIdentity == "" {
		return "", ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", ""
	}
	rootID := strconv.Itoa(int(root.PID))
	path := filepath.Join(home, ".local/state/dev-server/native-waits", rootID)
	if returnedLaunch != "" {
		path += "." + returnedLaunch + ".returned"
	}
	files[path], _ = os.Lstat(path)
	data, err := privatefile.Read(path, 160)
	if err != nil {
		return "", ""
	}
	line, ok := strings.CutSuffix(string(data), "\n")
	fields := strings.Split(line, " ")
	if !ok || len(fields) != 3 || !api.ValidUUID(fields[0]) || returnedLaunch != "" && fields[0] != returnedLaunch {
		return "", ""
	}
	pid, err := strconv.Atoi(fields[1])
	if err != nil || pid <= 0 || strconv.Itoa(pid) != fields[1] || process.PID(pid) == root.PID {
		return "", ""
	}
	if fg != nil {
		if fields[2] != "running" || env["SKID_NATIVE_WAIT_NONCE"] != fields[0] || env["SKID_NATIVE_WAIT_PARENT"] != rootID ||
			env["SKID_NATIVE_RECEIVER_PID"] != fields[1] || fg.ParentPID != root.PID || fg.PID != process.PID(pid) {
			return "", ""
		}
	} else {
		if fields[2] != "0" {
			return "", ""
		}
		if _, err := process.Observe(process.PID(pid)); !errors.Is(err, process.ErrProcessAbsent) {
			return "", ""
		}
	}
	value, _ := json.Marshal([]any{server, pane.PaneID, pane.Generation, root.PID, root.StartIdentity, pid, fields[0]})
	digest := sha256.Sum256(value)
	return hex.EncodeToString(digest[:]), fields[0]
}
