package sessions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func TestManagedRecoveryExitNeedsPriorEpochAndReleasedGeneration(t *testing.T) {
	m := &Manager{recovery: workspaceRecovery{path: filepath.Join(t.TempDir(), "workspace.json")}}
	const gen, app, native, epoch = "60000000-0000-0000-0000-000000000000", "60000000-0000-0000-0000-000000000001",
		"60000000-0000-0000-0000-000000000002", "60000000-0000-0000-0000-000000000003"
	claim := api.AgentConversation{Provider: "Antigravity", Account: strings.Repeat("d", 64), Thread: app}
	b := api.ManagedBinding{Conversation: app, Account: api.BoundOwnerHome(claim.Account), Epoch: epoch}
	boot, err := process.BootIdentity()
	if err != nil {
		t.Fatal(err)
	}
	// This live PID has another birth. Its mere reuse cannot release a worker.
	w := agentWriter{LaunchID: gen, Boot: boot, Conversation: claim, Socket: m.AgentLaunchSocket(gen),
		PID: process.PID(os.Getpid()), Start: "1", Target: &api.Target{ConversationID: app}}
	if err := m.writeWriter(w); err != nil {
		t.Fatal(err)
	}
	prior := ManagedRecoveryWriter{Binding: b, Conversation: claim, NativeThread: native, Generation: gen, Boot: boot, PID: w.PID, Start: w.Start}
	check := func(prior *ManagedRecoveryWriter, exited bool) {
		t.Helper()
		v, err := m.ObserveManagedRecovery(context.Background(), b, claim, native, prior)
		if err != nil || (v.Exited != nil) != exited || v.Live != nil {
			t.Fatalf("exit=%v, result=%+v, err=%v", exited, v, err)
		}
	}
	marker := m.workerLockPath(w.Socket)
	if err := privatefile.WriteFile(marker, []byte(gen+"\n")); err != nil {
		t.Fatal(err)
	}
	check(nil, false)
	other := prior
	other.Binding.Epoch = app
	check(&other, false)
	check(&prior, true)
	client := filepath.Join(filepath.Dir(m.recovery.path), "tmux")
	if err := os.WriteFile(client, []byte("#!/bin/sh\nprintf 'no server running on /private-test\\n' >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	m.tmux, err = tmux.New(client, "")
	if err != nil {
		t.Fatal(err)
	}
	m.settings.Store(&runtimeSettings{})
	if live, err := m.liveConversation(t.Context(), claim, nil, ""); err != nil || live != nil {
		t.Fatalf("proved worker exit required separate branch state: %+v, %v", live, err)
	}
	lock, err := privatefile.Open(marker)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	check(&prior, false)
	if live, err := m.liveConversation(t.Context(), claim, nil, ""); !errors.Is(err, errWriterUnavailable) || live != nil {
		t.Fatalf("held worker generation permitted as free: %+v, %v", live, err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if err := privatefile.WriteFile(marker, []byte(native+"\n")); err != nil {
		t.Fatal(err)
	}
	check(&prior, false)
}
