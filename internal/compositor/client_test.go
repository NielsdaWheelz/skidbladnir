package compositor

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestStageSize(t *testing.T) {
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("stage geometry requires tmux")
	}
	directory := t.TempDir()
	conf := filepath.Join(directory, "config")
	layout, _, _ := strings.Cut(terminalConfig(), "set-hook")
	if err := os.WriteFile(conf, []byte(layout), 0o600); err != nil {
		t.Fatal(err)
	}
	client := Client{directory: directory, tmux: tmux}
	if output, err := tmuxCommand(t.Context(), tmux, "-S", filepath.Join(directory, "tmux"), "-f", conf, "new-session", "-d", "-x", "109", "-y", "8", "cat").CombinedOutput(); err != nil {
		t.Fatalf("start tmux: %s: %v", output, err)
	}
	t.Cleanup(func() { _, _ = client.run("kill-server") })

	for _, test := range []struct {
		cols, rows, left, top, width, height int
		fits                                 bool
	}{
		{109, 8, 0, 0, 109, 5, true},
		{110, 8, 29, 0, 81, 5, true},
		{110, 9, 29, 1, 81, 5, true},
		{109, 9, 0, 1, 109, 5, true},
		{161, 9, 29, 1, 132, 5, true},
		{162, 9, 29, 1, 100, 5, true},
		{161, 7, 29, 0, 132, 4, false},
		{162, 7, 29, 0, 100, 4, false},
		{20, 8, 0, 0, 20, 5, true},
		{19, 8, 0, 0, 19, 5, false},
		{20, 7, 0, 0, 20, 4, false},
		{20, 5, 0, 0, 20, 2, false},
	} {
		if _, err := client.run("resize-window", "-x", strconv.Itoa(test.cols), "-y", strconv.Itoa(test.rows)); err != nil {
			t.Fatal(err)
		}
		state, err := client.State()
		if err != nil {
			t.Fatal(err)
		}
		want := Stage{test.left, test.top, test.width, test.height}
		if state.Stage != want || state.Stage.Fits() != test.fits {
			t.Errorf("%dx%d: got %+v, want %+v, fits %t", test.cols, test.rows, state.Stage, want, test.fits)
		}
	}
}
