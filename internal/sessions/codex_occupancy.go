package sessions

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
)

type codexLocks struct {
	held, unknown map[string]bool // native UUIDs only
	complete      bool
}

// Codex takes coordination before opening or unlinking a writer file. Exclusive
// coordination prevents our momentary shared probe from refusing a new writer.
// A holder can still release while we look. No file is created or removed.
func probeCodexLocks(ctx context.Context, home string) codexLocks {
	result := codexLocks{held: make(map[string]bool), unknown: make(map[string]bool)}
	if ctx.Err() != nil || !localCodexFilesystem(home) {
		return result
	}
	dir := filepath.Join(home, "thread-writer-locks")
	coord, err := os.Open(filepath.Join(dir, ".coordination.lock"))
	if errors.Is(err, os.ErrNotExist) {
		// A new home has no writers. An existing directory with thread entries
		// but no coordination file is outside the qualified protocol.
		files, e := os.ReadDir(dir)
		result.complete = errors.Is(e, os.ErrNotExist) || e == nil && len(files) == 0
		return result
	}
	if err != nil {
		return result
	}
	defer coord.Close()
	if !localCodexFilesystem(dir) {
		return result
	}
	if syscall.Flock(int(coord.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return result
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return result
	}
	for _, entry := range files {
		if ctx.Err() != nil {
			return result
		}
		id, ok := strings.CutSuffix(entry.Name(), ".lock")
		if !ok || !api.ValidUUID(id) {
			continue
		}
		if !entry.Type().IsRegular() {
			result.unknown[id] = true
			continue
		}
		f, err := os.Open(filepath.Join(dir, entry.Name()))
		if err != nil {
			result.unknown[id] = true
			continue
		}
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
		f.Close()
		switch {
		case errors.Is(err, syscall.EWOULDBLOCK):
			result.held[id] = true
		case err != nil:
			result.unknown[id] = true
		}
	}
	result.complete = true
	return result
}

// Cache only admitted images by file identity. An upgrade, another inode,
// or a changed executable must qualify again. Concurrent cold reads can hash
// independently, without delaying unrelated accounts behind a disk read.
type codexImageCache struct {
	sync.Mutex
	files [4]struct {
		info   os.FileInfo
		digest string
	}
	next int
}

// When pid is present, compare the running vnode with the same open file that is hashed.
func (m *Manager) qualifiedCodexDigest(path string, pid processinfo.PID) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || pid != 0 && !processinfo.SameMappedImage(pid, info) {
		return ""
	}
	cache := &m.codexImages
	cache.Lock()
	for _, file := range cache.files {
		if file.info != nil && os.SameFile(file.info, info) && file.info.ModTime() == info.ModTime() && file.info.Size() == info.Size() {
			cache.Unlock()
			return file.digest
		}
	}
	cache.Unlock()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return ""
	}
	digest := fmt.Sprintf("%x", hash.Sum(nil))
	// Installed Codex 0.174.0, Linux x86_64 and Darwin arm64 respectively.
	switch digest {
	case "3ad531ae35b6619a9a6545d8d337aefb6efe9a63c7595da813a2c1e837944c1f", "5a636cfee64f3f39399a37ba9808fdeb737c6d90c5534dfa90deab7b8b9126c7":
	default:
		return ""
	}
	cache.Lock()
	cache.files[cache.next].info, cache.files[cache.next].digest = info, digest
	cache.next = (cache.next + 1) % len(cache.files)
	cache.Unlock()
	return digest
}

// A legacy Codex client need not leave a writer file. Include independently
// launched clients and detached app servers of this login in the check.
func (m *Manager) codexWriterCoverage(ctx context.Context, home string) bool {
	scope, err := agentruntime.AccountScope(agentruntime.Profile{Provider: agentruntime.ProviderCodex, Home: home})
	if err != nil {
		return false
	}
	rows, err := exec.CommandContext(ctx, "ps", "-U", strconv.Itoa(os.Getuid()), "-o", "pid=,comm=").Output()
	if err != nil {
		return false
	}
	for line := range strings.SplitSeq(string(rows), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		pidText, name, ok := strings.Cut(line, " ")
		if !ok {
			return false
		}
		if filepath.Base(strings.TrimSuffix(strings.TrimSpace(name), " (deleted)")) != "codex" {
			continue
		}
		n, err := strconv.Atoi(pidText)
		if err != nil {
			return false
		}
		pid := processinfo.PID(n)
		// Prove an unrelated account before reading an executable. A fleet can
		// have multiple older, large images and many sessions on other homes.
		env, err := processinfo.AccountEnvironment(pid)
		if errors.Is(err, processinfo.ErrProcessAbsent) {
			continue
		}
		if err == nil {
			raw := env["CODEX_HOME"]
			if raw == "" && filepath.IsAbs(env["HOME"]) {
				raw = filepath.Join(env["HOME"], ".codex")
			}
			if filepath.IsAbs(raw) {
				other, e := agentruntime.ObservedAccountScope(agentruntime.ProviderCodex, env)
				if e == nil && other != scope || errors.Is(e, os.ErrNotExist) && filepath.Clean(raw) != home {
					continue
				}
			}
		}
		if ctx.Err() != nil {
			return false
		}
		ob, err := processinfo.Observe(pid)
		if errors.Is(err, processinfo.ErrProcessAbsent) {
			continue
		}
		if err != nil {
			return false
		}
		if m.qualifiedCodexDigest(ob.Executable, pid) == "" {
			return false
		}
	}
	return ctx.Err() == nil
}
