package sessions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
)

func TestCodexImageCopyQualifiesOnlyThroughTheInstalledPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	image, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(image)
	if err != nil {
		t.Fatal(err)
	}
	write := func(path string, b []byte) {
		t.Helper()
		if err := os.WriteFile(path, b, 0700); err != nil {
			t.Fatal(err)
		}
	}
	installed := filepath.Join(home, ".local/bin/codex")
	if err := os.MkdirAll(filepath.Dir(installed), 0700); err != nil {
		t.Fatal(err)
	}
	write(installed, data)
	log, checker := filepath.Join(home, "qualified"), filepath.Join(home, "checker")
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	write(checker, []byte("#!/bin/sh\nprintf '%s\\n' \"$2\" >>"+quote(log)+"\n"+
		"[ \"$1\" = --check-codex-writer ] && [ \"$2\" = "+quote(installed)+" ] || exit 1\n"+
		"printf 'codex-writer-locks/1\\n'\n"))
	pid := processinfo.PID(os.Getpid())
	m := &Manager{workerExecutable: checker}
	first := m.codexWriterDigest(t.Context(), image, pid)
	if first == "" || m.codexWriterDigest(t.Context(), image, pid) != first {
		t.Fatal("the mapped copy did not keep the installed image's qualification")
	}
	unmapped := filepath.Join(home, "unmapped")
	write(unmapped, data)
	if got := m.codexWriterDigest(t.Context(), unmapped, pid); got != "" {
		t.Fatal("equal bytes at a different vnode were accepted as the running image")
	}

	// A new qualification reads the current primary image, not the earlier cache.
	data[len(data)-1] ^= 1
	write(installed, data)
	fresh := &Manager{workerExecutable: checker}
	if got := fresh.codexWriterDigest(t.Context(), image, pid); got != "" {
		t.Fatal("different bytes of the same size inherited the installed image's qualification")
	}
	calls, err := os.ReadFile(log)
	if err != nil || string(calls) != installed+"\n"+installed+"\n" {
		t.Fatalf("expected one probe per installed image and no discovered-path probe. got %q, %v", calls, err)
	}
}
