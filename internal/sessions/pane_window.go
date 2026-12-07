package sessions

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// The visible window follows the tmux lifetime. The conversation's editor and
// receipts follow its stable worker socket, which may move to a second pane.
type paneLifetime struct {
	Server        tmux.ServerIdentity
	Session, Pane string
}

func (p paneLifetime) key() string {
	values := []string{strconv.Itoa(os.Getuid()), p.Server.Epoch, p.Server.PID, p.Server.StartTime, p.Session, p.Pane}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(values, "\x00"))))
}

type windowHeader struct {
	Lifetime []json.RawMessage `json:"lifetime"`
	Socket   string            `json:"socket"`
	LaunchID string            `json:"launch_id"`
	Account  string            `json:"account"`
}

// The header is also the first write to a staging file. Partial staging bytes
// alone never authorize deletion. The complete projection stays worker-owned.
func (manager *Manager) openWindow(path, key string) (*os.File, paneLifetime, windowHeader, error) {
	var p paneLifetime
	var h windowHeader
	file, err := privatefile.Open(path)
	if err != nil {
		return nil, p, h, err
	}
	invalid := func() (*os.File, paneLifetime, windowHeader, error) {
		return nil, p, h, errors.Join(errors.New("invalid retained pane window"), file.Close())
	}
	info, err := file.Stat()
	if err != nil {
		return invalid()
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Getuid() || info.Size() > 8<<20+4096 {
		return invalid()
	}
	line, err := bufio.NewReaderSize(file, 4096).ReadSlice('\n')
	if err != nil || !bytes.HasSuffix(line, []byte(",\n")) {
		return invalid()
	}
	line[len(line)-2] = '}'
	if strictjson.Decode(line[:len(line)-1], &h) != nil || len(h.Lifetime) != 6 || !api.ValidUUID(h.LaunchID) || h.Account != "" && !api.ValidSHA256(h.Account) {
		return invalid()
	}
	var uid int
	var epoch, pid, start string
	if json.Unmarshal(h.Lifetime[0], &uid) != nil || uid != os.Getuid() || json.Unmarshal(h.Lifetime[1], &epoch) != nil || json.Unmarshal(h.Lifetime[2], &pid) != nil || json.Unmarshal(h.Lifetime[3], &start) != nil || json.Unmarshal(h.Lifetime[4], &p.Session) != nil || json.Unmarshal(h.Lifetime[5], &p.Pane) != nil {
		return invalid()
	}
	p.Server, err = tmux.ParseServerIdentity(epoch, pid, start)
	state := filepath.Dir(manager.recovery.path)
	_, socketErr := managedworker.SocketKey(state, filepath.Join(state, "j", h.Socket))
	if err != nil || epoch == "" || !tmux.ValidID(p.Session, '$') || !tmux.ValidID(p.Pane, '%') || filepath.Base(h.Socket) != h.Socket || socketErr != nil || key != p.key() {
		return invalid()
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return invalid()
	}
	return file, p, h, nil
}

// OpenPaneWindow is a read-only fallback when the original worker is offline.
// It proves that the exact original tmux session and pane still exist. The
// reader must match item conversation identities and close the returned file.
func (manager *Manager) OpenPaneWindow(ctx context.Context, t TerminalTarget) (*os.File, string, error) {
	server, err := parseLifetime(t.TmuxID, t.IdentityToken)
	if err != nil || !tmux.ValidID(t.PaneID, '%') {
		return nil, "", sessionIdentityMismatch()
	}
	if err = manager.requireManagedLifetime(ctx, server); err != nil {
		return nil, "", err
	}
	p := paneLifetime{server, t.TmuxID, t.PaneID}
	key := p.key()
	path := filepath.Join(managedworker.ResultDirectory(filepath.Dir(manager.recovery.path)), "view-"+key+".json")
	file, headerLifetime, h, err := manager.openWindow(path, key)
	if err != nil {
		return nil, "", err
	}
	panes, err := manager.tmux.ReadPaneProcesses(ctx, server)
	if err != nil || headerLifetime != p || h.Account == "" || !slices.ContainsFunc(panes, func(row tmux.PaneProcess) bool { return row.SessionID == p.Session && row.PaneID == p.Pane }) {
		return nil, "", errors.Join(sessionIdentityMismatch(), err, file.Close())
	}
	return file, h.Account, nil
}

// sweepPaneWindows runs under the same host gate as launch and recovery. It
// only unlinks views whose owning lifetime ended. Worker state and receipts
// have separate names and are never touched here.
func (manager *Manager) sweepPaneWindows(ctx context.Context, server tmux.ServerIdentity) error {
	results := managedworker.ResultDirectory(filepath.Dir(manager.recovery.path))
	entries, err := os.ReadDir(results)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	keys := map[string]bool{}
	for _, e := range entries {
		name, ok := strings.CutPrefix(e.Name(), "view-")
		key, ext, _ := strings.Cut(name, ".")
		if ok && api.ValidSHA256(key) && (ext == "json" || ext == "pending") {
			keys[key] = true
		}
	}
	if len(keys) == 0 {
		return nil
	}
	var panes []tmux.PaneProcess
	if server.Epoch != "" {
		panes, err = manager.tmux.ReadPaneProcesses(ctx, server)
		if err != nil {
			return err
		}
	}
	for key := range keys {
		base := filepath.Join(results, "view-"+key)
		file, p, header, err := manager.openWindow(base+".json", key)
		if errors.Is(err, os.ErrNotExist) {
			file, p, header, err = manager.openWindow(base+".pending", key)
		}
		if err != nil {
			continue
		}
		if err = file.Close(); err != nil {
			return err
		}
		if p.Server == server {
			if slices.ContainsFunc(panes, func(row tmux.PaneProcess) bool { return row.PaneID == p.Pane && row.SessionID == p.Session }) {
				continue
			}
		} else if recipe := manager.recovery.recipe; recipe != nil && recipe.Source.Server == p.Server {
			gone, err := sourceGone(recipe.Source)
			if err != nil || !gone {
				continue
			}
		} else {
			pid, _ := strconv.Atoi(p.Server.PID)
			if _, err := process.Observe(process.PID(pid)); !errors.Is(err, process.ErrProcessAbsent) {
				continue
			}
		}
		if err = manager.removeClosedWindow(base, header); err != nil {
			return err
		}
	}
	return nil
}

func (manager *Manager) removeClosedWindow(base string, h windowHeader) error {
	dir := filepath.Dir(manager.recovery.path)
	lock, err := privatefile.Open(manager.workerLockPath(filepath.Join(dir, "j", h.Socket)))
	if err != nil {
		return nil
	}
	defer lock.Close()
	// A different, valid marker also proves the old generation released the
	// lease. The new pane has its own filename. An incomplete marker is unknown.
	err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil && !errors.Is(err, syscall.EWOULDBLOCK) {
		return err
	}
	b, e := io.ReadAll(io.LimitReader(lock, 38))
	owner := strings.TrimSuffix(string(b), "\n")
	if e != nil || !api.ValidUUID(owner) || string(b) != owner+"\n" || err != nil && owner == h.LaunchID {
		return nil
	}
	// A partial staging write from another generation can only be disposed
	// while exclusively holding its released lease or with its own exact header.
	if err != nil {
		key := strings.TrimPrefix(filepath.Base(base), "view-")
		pending, _, hdr, e := manager.openWindow(base+".pending", key)
		if e == nil {
			pending.Close()
			if hdr.Socket != h.Socket || hdr.LaunchID == owner {
				return nil
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return nil
		}
	}
	if err := privatefile.Remove(base + ".pending"); err != nil {
		return err
	}
	return privatefile.Remove(base + ".json")
}
