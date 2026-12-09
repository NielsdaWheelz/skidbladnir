package sessions

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
)

func TestProfileDaemonImageChild(t *testing.T) {
	if os.Getenv("SKID_TEST_PROFILE_DAEMON_CHILD") != "1" {
		return
	}
	if _, err := os.Stdout.Write([]byte("r")); err != nil {
		os.Exit(1)
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func TestProfileDaemonRequiresTheSelectedMappedPackage(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", home)
	profile := filepath.Join(home, "profile")
	base := filepath.Join(profile, "packages", "app-server-daemon")
	release := filepath.Join(base, "releases", "0.1.0-test-target")
	image := filepath.Join(release, "bin", "codex")
	if err := os.MkdirAll(filepath.Dir(image), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0700); err != nil {
			t.Fatal(err)
		}
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	write(image, program)
	receipt := filepath.Join(release, "codex-package.json")
	pinned := []byte(`{"layoutVersion":1,"version":"0.1.0","target":"test-target","variant":"codex","entrypoint":"bin/codex"}`)
	write(receipt, pinned)
	current := filepath.Join(base, "current")
	if err := os.Symlink(release, current); err != nil {
		t.Fatal(err)
	}
	checker := filepath.Join(home, "checker")
	write(checker, []byte("#!/bin/sh\nprintf 'codex-writer-locks/1\\n'\n"))
	cmd := exec.CommandContext(t.Context(), image, "-test.run=^TestProfileDaemonImageChild$")
	cmd.Env = append(os.Environ(), "SKID_TEST_PROFILE_DAEMON_CHILD=1")
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = input.Close(); _ = cmd.Wait() })
	var ready [1]byte
	if _, err := io.ReadFull(output, ready[:]); err != nil || ready[0] != 'r' {
		t.Fatalf("daemon fixture did not become ready: %q, %v", ready, err)
	}
	pid := processinfo.PID(cmd.Process.Pid)
	m := &Manager{workerExecutable: checker}
	if digest := m.codexWriterDigest(t.Context(), image, pid, profile); digest == "" {
		t.Fatal("the selected and mapped daemon package did not qualify")
	}
	if digest := m.codexWriterDigest(t.Context(), image, pid, filepath.Join(home, "other")); digest != "" {
		t.Fatal("an unrelated profile borrowed the cached daemon proof")
	}
	write(receipt, []byte(`{"layoutVersion":1,"version":"0.1.0","target":"stale","variant":"codex","entrypoint":"bin/codex"}`))
	if digest := m.codexWriterDigest(t.Context(), image, pid, profile); digest != "" {
		t.Fatal("a changed package receipt borrowed a cached proof")
	}
	write(receipt, pinned)
	if err := os.Remove(current); err != nil {
		t.Fatal(err)
	}
	if digest := m.codexWriterDigest(t.Context(), image, pid, profile); digest != "" {
		t.Fatal("an unselected running daemon borrowed a cached proof")
	}
	quarantine := filepath.Join(base, "quarantine")
	if err := os.Rename(release, quarantine); err != nil {
		t.Fatal(err)
	}
	quarantined := filepath.Join(quarantine, "bin", "codex")
	if digest := m.codexWriterDigest(t.Context(), quarantined, pid, profile); digest != "" {
		t.Fatal("a quarantined running daemon borrowed a cached proof")
	}
	if err := os.Remove(quarantined); err != nil {
		t.Fatal(err)
	}
	if digest := m.codexWriterDigest(t.Context(), quarantined, pid, profile); digest != "" {
		t.Fatal("a deleted running daemon borrowed a cached proof")
	}
}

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
	first := m.codexWriterDigest(t.Context(), image, pid, "")
	if first == "" || m.codexWriterDigest(t.Context(), image, pid, "") != first {
		t.Fatal("the mapped copy did not keep the installed image's qualification")
	}
	unmapped := filepath.Join(home, "unmapped")
	write(unmapped, data)
	if got := m.codexWriterDigest(t.Context(), unmapped, pid, ""); got != "" {
		t.Fatal("equal bytes at a different vnode were accepted as the running image")
	}

	// A cached mapped copy still depends on the current installed image.
	data[len(data)-1] ^= 1
	replacement := filepath.Join(home, "replacement")
	write(replacement, data)
	if err := os.Rename(replacement, installed); err != nil {
		t.Fatal(err)
	}
	if got := m.codexWriterDigest(t.Context(), image, pid, ""); got != "" {
		t.Fatal("a cached copy matched a replacement installed image with different bytes of the same size")
	}
	calls, err := os.ReadFile(log)
	if err != nil || string(calls) != installed+"\n"+installed+"\n" {
		t.Fatalf("expected one probe per installed image and no discovered-path probe. got %q, %v", calls, err)
	}
}
