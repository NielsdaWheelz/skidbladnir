package fleetclient

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

// One device-local, replaceable intention per saved app thread. Its id and
// original predicate survive restarts. The host compares under its writer gate.
type queuedTriage struct {
	ID      string
	Change  api.AppLifecycleChange
	Seen    api.AppLifecycle
	Sending bool
}
type triageFile struct {
	entries map[string]queuedTriage
	path    string
	lock    *os.File
}

func (c *Client) openTriage(ctx context.Context, machine string) (*triageFile, error) {
	if _, ok := c.peerByMachine(machine); !ok {
		return nil, Failed("machine_unknown", "not_sent").Error
	}
	path := filepath.Join(c.directory, "conversation-triage", machine+".json")
	lock, err := privatefile.Lock(ctx, path+".lock")
	if err != nil {
		return nil, err
	}
	f := &triageFile{entries: map[string]queuedTriage{}, path: path, lock: lock}
	data, err := privatefile.ReadAll(path)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &f.entries)
	}
	if err != nil {
		lock.Close()
		return nil, err
	}
	return f, nil
}
func (f *triageFile) save() error {
	if len(f.entries) == 0 {
		return privatefile.Remove(f.path)
	}
	data, err := json.Marshal(f.entries)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(f.path, data)
}
func (q queuedTriage) overlay(thread string) api.AppLifecycleReceipt {
	l := q.Seen
	switch q.Change.Operation {
	case "settle":
		l.State, l.PinnedAt, l.SnoozedUntil = "settled", "", ""
	case "snooze":
		l.State, l.SnoozedUntil = "snoozed", q.Change.Until
	}
	return api.AppLifecycleReceipt{ID: q.ID, Thread: thread, State: "queued", Reason: "waiting to sync", Lifecycle: &l}
}
func transientTriage(err error) bool {
	var f *Failure
	return errors.As(err, &f) && (f.Code == "unavailable" || f.Code == "LifecycleUnknown")
}

func (c *Client) EditTriage(ctx context.Context, machine, thread, id string, change api.AppLifecycleChange, seen *api.AppLifecycle) (api.AppLifecycleReceipt, error) {
	return c.editTriage(ctx, machine, thread, id, change, seen, func(id string, change *api.AppLifecycleChange) (api.AppLifecycleReceipt, error) {
		return c.ConversationLifecycle(ctx, machine, thread, id, change)
	})
}

func (c *Client) EditTriageAt(ctx context.Context, host api.HostIdentity, route, thread, id string, change api.AppLifecycleChange, seen *api.AppLifecycle) (api.AppLifecycleReceipt, error) {
	return c.editTriage(ctx, host.Host, thread, id, change, seen, func(id string, change *api.AppLifecycleChange) (api.AppLifecycleReceipt, error) {
		return c.ConversationLifecycleAt(ctx, host, route, thread, id, change)
	})
}

func (c *Client) editTriage(ctx context.Context, machine, thread, id string, change api.AppLifecycleChange, seen *api.AppLifecycle,
	submit func(string, *api.AppLifecycleChange) (api.AppLifecycleReceipt, error),
) (api.AppLifecycleReceipt, error) {
	canQueue := seen != nil && seen.TriageStamp != "" && (change.Operation == "settle" && seen.CanQueueSettle || change.Operation == "snooze" && seen.CanQueueSnooze)
	f, err := c.openTriage(ctx, machine)
	if err != nil {
		return api.AppLifecycleReceipt{}, err
	}
	defer f.lock.Close()
	q, exists := f.entries[thread]
	if exists && change.UndoOf == q.ID && !q.Sending {
		delete(f.entries, thread)
		return api.AppLifecycleReceipt{ID: id, Thread: thread, State: "applied", Reason: "cancelled on this device", Lifecycle: &q.Seen}, f.save()
	}
	if exists && q.Sending && q.ID != id {
		if _, err = submit(q.ID, &q.Change); err != nil {
			return api.AppLifecycleReceipt{}, err
		}
	}
	if canQueue {
		if exists && !q.Sending {
			seen = &q.Seen
		}
		change.ExpectedTriage = seen.TriageStamp
		current, readErr := submit("", nil)
		if readErr != nil && !transientTriage(readErr) {
			return current, readErr
		}
		if exists && q.ID == id {
			change = q.Change
		} else {
			if readErr != nil && exists && q.Change.Operation == "settle" && change.Operation == "snooze" {
				return api.AppLifecycleReceipt{ID: id, Thread: thread, State: "refused", Reason: "settlement is waiting to sync", Lifecycle: seen}, nil
			}
			q = queuedTriage{ID: id, Change: change, Seen: *seen}
		}
		q.Sending = q.Sending || readErr == nil
		f.entries[thread] = q
		if err := f.save(); err != nil {
			return current, err
		}
		if readErr != nil {
			return q.overlay(thread), nil
		}
	}
	out, err := submit(id, &change)
	if canQueue && transientTriage(err) {
		return q.overlay(thread), nil
	}
	supersedes := change.Operation == "archive" || change.Operation == "delete" || change.Operation == "pin" || change.Operation == "unsnooze" || change.Operation == "unsettle"
	if err == nil && (canQueue || exists && supersedes && out.State == "applied") {
		delete(f.entries, thread)
		err = f.save()
	}
	return out, err
}

func (c *Client) PendingTriages(ctx context.Context, machine string) map[string]api.AppLifecycleReceipt {
	path := filepath.Join(c.directory, "conversation-triage", machine+".json")
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	f, err := c.openTriage(ctx, machine)
	if err != nil {
		return nil
	}
	defer f.lock.Close()
	rows := make(map[string]api.AppLifecycleReceipt, len(f.entries))
	for thread, q := range f.entries {
		rows[thread] = q.overlay(thread)
	}
	return rows
}

// Reconcile after reconnection, including threads outside the current page.
// Separate terminals serialize through the same machine's file.
func (c *Client) SyncTriage(ctx context.Context) bool {
	if !c.triageSync.CompareAndSwap(false, true) {
		return false
	}
	defer c.triageSync.Store(false)
	files, _ := filepath.Glob(filepath.Join(c.directory, "conversation-triage", "*.json"))
	updated := false
	for _, file := range files {
		machine := strings.TrimSuffix(filepath.Base(file), ".json")
		f, err := c.openTriage(ctx, machine)
		if err != nil {
			continue
		}
		for thread, q := range f.entries {
			var failure *Failure
			if q.Sending {
				_, err = c.ConversationLifecycle(ctx, machine, thread, q.ID, nil)
				if err == nil {
					delete(f.entries, thread)
					if f.save() != nil {
						break
					}
					updated = true
					continue
				}
				if !errors.As(err, &failure) || failure.Code != "LifecycleNotFound" {
					continue
				}
			}
			current, err := c.ConversationLifecycle(ctx, machine, thread, "", nil)
			if err != nil {
				if !errors.As(err, &failure) || failure.Code != "LifecycleUnavailable" {
					continue
				}
			}
			eligible := err == nil && current.Lifecycle != nil && current.Lifecycle.TriageStamp == q.Change.ExpectedTriage
			if q.Change.Operation == "snooze" {
				at, _ := time.Parse(time.RFC3339Nano, q.Change.Until)
				eligible = eligible && at.After(time.Now())
			}
			if eligible {
				q.Sending = true
				f.entries[thread] = q
				if f.save() != nil {
					break
				}
				if _, err = c.ConversationLifecycle(ctx, machine, thread, q.ID, &q.Change); err != nil {
					continue
				}
			}
			delete(f.entries, thread)
			if f.save() != nil {
				break
			}
			updated = true
		}
		f.lock.Close()
	}
	return updated
}
