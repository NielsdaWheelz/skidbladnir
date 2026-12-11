package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/json"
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
	"time"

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

// Cache the writer-exclusion check by executable identity. An upgrade gets a fresh check.
type codexImageCache struct {
	sync.Mutex
	probe sync.Mutex
	files [4]struct {
		info   os.FileInfo
		digest string
	}
	next int
}

// When pid is present, compare the running vnode with the same open file that is hashed.
func (m *Manager) codexWriterDigest(ctx context.Context, path string, pid processinfo.PID, profileHome string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || pid != 0 && !processinfo.SameMappedImage(pid, info) {
		return ""
	}
	profilePackage := ""
	if pid != 0 && profileHome != "" {
		base := filepath.Join(profileHome, "packages", "app-server-daemon")
		if strings.HasPrefix(path, base+string(filepath.Separator)) {
			if !selectedCodexDaemonImage(base, path) {
				return ""
			}
			profilePackage = base
		}
	}
	// A selected profile daemon has its own installed image. An alternate
	// copy qualifies only by matching the exact bytes of a trusted image.
	qualifier := path
	if pid != 0 && profilePackage == "" {
		qualifier = installedCodexImage(path, info)
		if qualifier == "" {
			return ""
		}
	}
	if qualifier == path {
		// Simultaneous observations share this expensive stock writer probe.
		// Alternate images below recurse only to their installed qualifier.
		m.codexImages.probe.Lock()
		defer m.codexImages.probe.Unlock()
	}
	if digest := m.cachedCodexImage(info); digest != "" {
		if qualifier != path && digest != m.codexWriterDigest(ctx, qualifier, 0, "") {
			return ""
		}
		return digest
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return ""
	}
	digest := fmt.Sprintf("%x", hash.Sum(nil))
	if qualifier == path {
		if !m.checkCodexWriter(ctx, path) {
			return ""
		}
	} else if digest != m.codexWriterDigest(ctx, qualifier, 0, "") {
		return ""
	}
	current, err := os.Stat(path)
	if err != nil || !os.SameFile(info, current) || info.ModTime() != current.ModTime() || info.Size() != current.Size() ||
		pid != 0 && !processinfo.SameMappedImage(pid, current) || profilePackage != "" && !selectedCodexDaemonImage(profilePackage, path) {
		return ""
	}
	cache := &m.codexImages
	cache.Lock()
	cache.files[cache.next].info, cache.files[cache.next].digest = info, digest
	cache.next = (cache.next + 1) % len(cache.files)
	cache.Unlock()
	return digest
}

func (m *Manager) cachedCodexImage(info os.FileInfo) string {
	cache := &m.codexImages
	cache.Lock()
	defer cache.Unlock()
	for _, file := range cache.files {
		if file.info != nil && os.SameFile(file.info, info) && file.info.ModTime() == info.ModTime() && file.info.Size() == info.Size() {
			return file.digest
		}
	}
	return ""
}

// A profile's native daemon updater owns this pin and its versioned receipt.
// An inactive release cannot borrow the selected release's capability cache.
func selectedCodexDaemonImage(base, path string) bool {
	release := filepath.Dir(filepath.Dir(path))
	if filepath.Dir(release) != filepath.Join(base, "releases") || path != filepath.Join(release, "bin", "codex") {
		return false
	}
	selected, err := filepath.EvalSymlinks(filepath.Join(base, "current"))
	if err != nil || selected != release {
		return false
	}
	image, err := filepath.EvalSymlinks(path)
	if err != nil || image != path {
		return false
	}
	data, err := os.ReadFile(filepath.Join(release, "codex-package.json"))
	var receipt struct {
		LayoutVersion int
		Version       string
		Target        string
		Variant       string
		Entrypoint    string
	}
	return err == nil && json.Unmarshal(data, &receipt) == nil && receipt.LayoutVersion == 1 && receipt.Version != "" && receipt.Target != "" &&
		receipt.Variant == "codex" && receipt.Entrypoint == "bin/codex" && filepath.Base(release) == receipt.Version+"-"+receipt.Target
}

// Installed images can prove their own contract. Other vnodes can only use
// the primary executable's proof, and only when their bytes match.
func installedCodexImage(path string, info os.FileInfo) string {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return ""
	}
	primary := filepath.Join(home, ".local/bin/codex")
	active, err := os.Stat(primary)
	if err != nil || !active.Mode().IsRegular() || active.Mode().Perm()&0111 == 0 {
		// The managed router also accepts the program on PATH.
		var resolved string
		resolved, err = exec.LookPath("codex")
		primary = ""
		if err == nil && filepath.IsAbs(resolved) {
			primary = resolved
			active, err = os.Stat(primary)
		}
	}
	if primary != "" && err == nil && active.Mode().IsRegular() && active.Mode().Perm()&0111 != 0 {
		if os.SameFile(info, active) {
			return path
		}
		if active.Size() != info.Size() {
			primary = ""
		}
	} else {
		primary = ""
	}
	// A running process can outlive the standalone installer's current symlink.
	releases, err := filepath.EvalSymlinks(filepath.Join(home, ".codex/packages/standalone/releases"))
	if err != nil {
		return primary
	}
	image, err := filepath.EvalSymlinks(path)
	if err != nil {
		return primary
	}
	rel, err := filepath.Rel(releases, image)
	match, _ := filepath.Match("*/bin/codex", rel)
	if err == nil && filepath.IsLocal(rel) && match {
		return path
	}
	return primary
}

func (m *Manager) checkCodexWriter(ctx context.Context, path string) bool {
	// Probe in a private, credential-free home. No user thread participates.
	dir, err := os.MkdirTemp("", "skid-codex-writer-")
	if err != nil {
		return false
	}
	defer os.RemoveAll(dir)
	probe, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probe, m.workerExecutable, "--check-codex-writer", path)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "CODEX_HOME=" + dir, "PATH=" + os.Getenv("PATH")}
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	return err == nil && string(out) == "codex-writer-locks/1\n"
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
		if m.codexWriterDigest(ctx, ob.Executable, pid, home) == "" {
			return false
		}
	}
	return ctx.Err() == nil
}
