package agentruntime

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

func TestClaudeRegistryRejectsAFileFromAnEarlierProcess(t *testing.T) {
	pid := process.PID(os.Getpid())
	env := map[string]string{"CLAUDE_CONFIG_DIR": t.TempDir()}
	const id = "39052cb7-90d5-4b35-b998-c925b2cb9f94"
	path := ClaudeRegistryPath(env, pid)
	if id, report := ClaudeProcessSelection(context.Background(), env, pid); id != "" || report != "missing" {
		t.Fatalf("registered missing: %q %q", id, report)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if id, report := ClaudeProcessSelection(cancelled, env, pid); id != "" || report != "" {
		t.Fatal("an interrupted sample fabricated a report")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, fmt.Appendf(nil, `{"pid":%d,"sessionId":%q}`, pid, id), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Unix(12345, 0)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if got := NativeProcessThread(context.Background(), ProviderClaude, env, pid); got != "" {
		t.Fatalf("stale PID record accepted: %s", got)
	}
	// On Linux a process birth is an interval one kernel tick wide.
	time.Sleep(30 * time.Millisecond)
	now := time.Now()
	if err := os.Chtimes(path, now, now); err != nil {
		t.Fatal(err)
	}
	if got := NativeProcessThread(context.Background(), ProviderClaude, env, pid); got != id {
		t.Fatalf("current PID record rejected: %q", got)
	}
}
