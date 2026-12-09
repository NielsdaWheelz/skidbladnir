package sessions

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func TestNativeWaitBindsTheShellAndExitedChild(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := process.Observation{PID: process.PID(os.Getpid()), Executable: "/bin/zsh", StartIdentity: "521"}
	server := tmux.ServerIdentity{Epoch: "v1-" + strings.Repeat("1", 32), PID: "10", StartTime: "3"}
	pane := tmux.PaneProcess{PaneID: "%3", Generation: api.NewUUID()}
	cmd := exec.Command("/bin/cat")
	input, e := cmd.StdinPipe()
	if e != nil {
		t.Fatal(e)
	}
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		_ = input.Close()
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	})
	child := process.Observation{PID: process.PID(cmd.Process.Pid), ParentPID: root.PID}
	parent, pid, nonce := strconv.Itoa(int(root.PID)), strconv.Itoa(int(child.PID)), api.NewUUID()
	path := filepath.Join(home, ".local/state/dev-server/native-waits", parent)
	save := func(status string) {
		t.Helper()
		if e := privatefile.WriteFile(path, []byte(nonce+" "+pid+" "+status+"\n")); e != nil {
			t.Fatal(e)
		}
	}
	env := map[string]string{"SKID_NATIVE_RECEIVER_PID": pid, "SKID_NATIVE_WAIT_PARENT": parent, "SKID_NATIVE_WAIT_NONCE": nonce}
	files := map[string]os.FileInfo{}
	save("running")
	key, observedNonce := nativeShellWaitKey(server, pane, root, &child, env, files, "")
	if !api.ValidSHA256(key) || observedNonce != nonce {
		t.Fatal("qualified running witness was rejected")
	}
	save("0")
	if key, launch := nativeShellWaitKey(server, pane, root, nil, nil, files, ""); key != "" || launch != "" {
		t.Fatal("live child accepted as exited")
	}
	if e := input.Close(); e != nil {
		t.Fatal(e)
	}
	if e := cmd.Wait(); e != nil {
		t.Fatal(e)
	}
	save("130")
	if key, launch := nativeShellWaitKey(server, pane, root, nil, nil, files, ""); key != "" || launch != "" {
		t.Fatal("interrupted child accepted as successful")
	}
	save("0")
	if got, observedNonce := nativeShellWaitKey(server, pane, root, nil, nil, files, ""); got != key || observedNonce != nonce {
		t.Fatal("same shell return lost")
	}
	root.StartIdentity = "522"
	if got, _ := nativeShellWaitKey(server, pane, root, nil, nil, files, ""); got == key {
		t.Fatal("new shell inherited previous wait")
	}
	returned := path + "." + pane.Generation + ".returned"
	if err := privatefile.WriteFile(returned, []byte(pane.Generation+" "+pid+" 0\n")); err != nil {
		t.Fatal(err)
	}
	save("running") // the latest receipt now belongs to a different launch
	if got, _ := nativeShellWaitKey(server, pane, root, nil, nil, files, ""); got != "" {
		t.Fatal("overwritten latest record still claims a normal return")
	}
	if got, observedNonce := nativeShellWaitKey(server, pane, root, nil, nil, files, pane.Generation); !api.ValidSHA256(got) || observedNonce != pane.Generation {
		t.Fatal("generated return did not survive a later foreground wait")
	}
}
