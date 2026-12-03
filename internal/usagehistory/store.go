package usagehistory

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

type source struct {
	root, provider string
	accounts       []string
}
type scopedID struct{ source, key string }
type cachedFile struct {
	Since       *time.Time // oldest covered timestamp, nil for a pre-setting cache
	Source      string
	Mtime, Size int64
	Events      []event
	Partial     bool // an omission whose date is unknown
	Gaps        []time.Time
	Version     int
}

const scanVersion = 2

// Read refreshes accounting at or after cutoff. The requested half-open
// window scopes completeness diagnostics. Only currently enrolled journal
// roots and accounts contribute to a view.
func Read(ctx context.Context, stateDir string, profiles []agentruntime.Profile, cutoff, from, until time.Time) (records []Record, problems []string, result error) {
	path := filepath.Join(stateDir, "usage-history-v1.json")
	lock, err := privatefile.Lock(ctx, path+".lock")
	if err != nil {
		return nil, nil, err
	}
	defer lock.Close()
	cache := make(map[string]cachedFile)
	dirty := false
	if f, err := privatefile.Open(path); err == nil {
		if err := decodeCache(f, cache); err != nil {
			var readErr *os.PathError
			if errors.As(err, &readErr) {
				f.Close()
				return nil, nil, err
			}
			// Preserve the exact damaged document (including deleted-source facts)
			// before replacing it. A subsequent read can recover live journals.
			_, err = f.Seek(0, io.SeekStart)
			digest := sha256.New()
			if err == nil {
				_, err = io.Copy(digest, f)
			}
			if err == nil {
				dest := fmt.Sprintf("%s.damaged-%x", path, digest.Sum(nil))
				err = os.Link(path, dest)
				if errors.Is(err, fs.ErrExist) {
					err = nil
				}
			}
			if err != nil {
				f.Close()
				return nil, nil, err
			}
			dirty = true
		}
		if err := f.Close(); err != nil {
			return nil, nil, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}

	var expiredBackups []string
	// Publish complete file scans even when the caller cancels. A partial
	// read never replaces the saved facts for its file. The lock covers all
	// writes, including this cancellation checkpoint.
	defer func() {
		if dirty {
			err := privatefile.WriteStream(path, func(w io.Writer) error { return json.NewEncoder(w).Encode(cache) })
			if err != nil {
				records, problems, result = nil, nil, errors.Join(result, err)
			}
		}
		if result == nil {
			for _, expired := range expiredBackups {
				if err := privatefile.Remove(expired); err != nil {
					records, problems, result = nil, nil, err
					break
				}
			}
		}
	}()
	// A damaged snapshot can have contained now-deleted journals. Until the
	// view begins after its last write, the recovered history may be partial.
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		return nil, nil, err
	}
	recovering := false
	for _, entry := range entries {
		digest, ok := strings.CutPrefix(entry.Name(), "usage-history-v1.json.damaged-")
		if !ok || len(digest) != sha256.Size*2 || !entry.Type().IsRegular() {
			continue
		}
		if _, err := hex.DecodeString(digest); err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, nil, err
		}
		if info.ModTime().Before(cutoff) {
			expiredBackups = append(expiredBackups, filepath.Join(stateDir, entry.Name()))
		} else if !info.ModTime().Before(from) {
			recovering = true
		}
	}
	sources := map[string]*source{}
	incomplete := map[string]bool{}
	for _, p := range profiles {
		subdir := "sessions"
		switch p.Provider {
		case agentruntime.ProviderClaude:
			subdir = "projects"
		case agentruntime.ProviderCodex:
		default:
			continue
		}
		scope := agentruntime.ConfiguredAccountScope(p)
		if !filepath.IsAbs(p.Home) {
			incomplete[scope] = true
			continue
		}
		if home, err := os.Stat(p.Home); err != nil || !home.IsDir() || recovering {
			incomplete[scope] = true
		}
		root := filepath.Join(p.Home, subdir)
		if actual, err := filepath.EvalSymlinks(root); err == nil {
			root = actual
		}
		id := identity(p.Provider.String(), root)
		s := sources[id]
		if s == nil {
			s = &source{root: root, provider: p.Provider.String()}
			sources[id] = s
		}
		if !slices.Contains(s.accounts, scope) {
			s.accounts = append(s.accounts, scope)
		}
	}

	// Learn identity from all previously observed copies before attributing
	// new records. Moving a journal or sharing its root cannot reassign a
	// known request to today's sole account.
	owners := map[scopedID]string{}
	for _, file := range cache {
		if sources[file.Source] == nil {
			continue
		}
		for _, r := range file.Events {
			id := scopedID{file.Source, r.Key}
			if previous, ok := owners[id]; ok && previous != r.Account {
				owners[id] = ""
			} else {
				owners[id] = r.Account
			}
		}
	}
	for id, s := range sources {
		failed := false
		err := filepath.WalkDir(s.root, func(path string, d fs.DirEntry, walkErr error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if walkErr != nil {
				// A new account (and a fully cleaned account) can have no journal
				// directory. A dangling link, denied directory or missing home differs.
				if path == s.root && errors.Is(walkErr, fs.ErrNotExist) {
					if _, e := os.Lstat(path); errors.Is(e, fs.ErrNotExist) {
						return nil
					}
				}
				failed = true
				return nil
			}
			if path == s.root && !d.IsDir() {
				failed = true
				return nil
			}
			if d.IsDir() || !(strings.HasSuffix(path, ".jsonl") || strings.HasSuffix(path, ".jsonl.zst")) {
				return nil
			}
			info, err := d.Info()
			if err != nil || !info.Mode().IsRegular() {
				failed = true
				return nil
			}
			if info.ModTime().Before(cutoff.Add(-36 * time.Hour)) {
				return nil
			}
			key := identity(id, path)
			old, ok := cache[key]
			if ok && old.Version == scanVersion && old.Since != nil && !cutoff.Before(*old.Since) && old.Mtime == info.ModTime().UnixNano() && old.Size == info.Size() {
				return nil
			}
			file, err := readJournal(path, s.provider, info.Size(), cutoff)
			if err != nil {
				failed = true
				return nil
			}
			for i, r := range file.Events {
				scope, ok := owners[scopedID{id, r.Key}]
				if !ok && len(s.accounts) == 1 {
					scope = s.accounts[0]
				}
				file.Events[i].Account = scope
			}
			// Pruning only follows a completed traversal. A cancelled scan under
			// narrower settings may still have useful old records on a later retry.
			for _, r := range old.Events {
				if r.At.Before(cutoff) {
					file.Events = append(file.Events, r)
				}
			}
			file.Source, file.Version, file.Mtime, file.Size = id, scanVersion, info.ModTime().UnixNano(), info.Size()
			cache[key] = file
			dirty = true
			return nil
		})
		if err != nil {
			return nil, nil, err
		}
		if failed {
			for _, scope := range s.accounts {
				incomplete[scope] = true
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	inWindow := func(at time.Time) bool { return !at.Before(from) && at.Before(until) }
	distinct := map[scopedID]event{}
	for key, file := range cache {
		s := sources[file.Source]
		within := file.Events[:0]
		for _, r := range file.Events {
			if r.At.Before(cutoff) {
				continue
			}
			within = append(within, r)
			if s == nil || (r.Account != "" && !slices.Contains(s.accounts, r.Account)) {
				continue
			}
			if r.Account == "" && inWindow(r.At) {
				for _, scope := range s.accounts {
					incomplete[scope] = true
				}
			}
			r.Provider = s.provider
			id := scopedID{file.Source, r.Key}
			if held, ok := distinct[id]; ok {
				r = mergeCopies(held, r)
			}
			distinct[id] = r
		}
		gaps := slices.DeleteFunc(file.Gaps, func(at time.Time) bool { return at.Before(cutoff) })
		if s != nil && (file.Partial && !time.Unix(0, file.Mtime).Before(cutoff) || slices.ContainsFunc(gaps, inWindow)) {
			for _, scope := range s.accounts {
				incomplete[scope] = true
			}
		}
		if len(within) == 0 && len(gaps) == 0 && time.Unix(0, file.Mtime).Before(cutoff) {
			delete(cache, key)
			dirty = true
		} else if len(within) != len(file.Events) || len(gaps) != len(file.Gaps) {
			file.Since = &cutoff
			file.Events, file.Gaps = within, gaps
			cache[key] = file
			dirty = true
		}
	}
	records = make([]Record, 0, len(distinct))
	for _, r := range distinct {
		r.Reported = r.CostUSD != nil
		price(&r)
		records = append(records, r.Record)
	}
	for scope := range incomplete {
		problems = append(problems, scope)
	}
	slices.Sort(problems)
	return records, problems, nil
}

// Decode one complete file entry at a time. A broken tail still leaves
// intact metadata for earlier entries whose native journals have gone.
func decodeCache(f *os.File, cache map[string]cachedFile) error {
	d := json.NewDecoder(f)
	start, err := d.Token()
	if err != nil {
		return err
	}
	if start != json.Delim('{') {
		return errors.New("invalid usage history cache")
	}
	var damaged bool
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return err
		}
		key, ok := k.(string)
		if !ok {
			return errors.New("invalid usage history key")
		}
		var file cachedFile
		before := d.InputOffset()
		if err := d.Decode(&file); err != nil {
			if d.InputOffset() == before {
				return err
			}
			damaged = true
			continue
		}
		if file.Source == "" {
			damaged = true
			continue
		}
		cache[key] = file
	}
	end, err := d.Token()
	if err != nil {
		return err
	}
	if end != json.Delim('}') || d.Decode(new(json.RawMessage)) != io.EOF || damaged {
		return errors.New("invalid usage history cache")
	}
	return nil
}

func mergeCopies(a, b event) event {
	// Freeze attribution at the earliest observed block. A stable tie break
	// keeps copies from changing their owning thread after a cache reopen.
	if cmp.Or(a.At.Compare(b.At), cmp.Compare(a.Thread, b.Thread), cmp.Compare(a.Model, b.Model), cmp.Compare(a.Speed, b.Speed)) > 0 {
		a, b = b, a
	}
	if a.Account != b.Account {
		a.Account = ""
	}
	a.Input = max(a.Input, b.Input)
	a.Output = max(a.Output, b.Output)
	a.CacheRead = max(a.CacheRead, b.CacheRead)
	a.CacheWrite = max(a.CacheWrite, b.CacheWrite)
	a.Reasoning = max(a.Reasoning, b.Reasoning)
	a.HourWrite = max(a.HourWrite, b.HourWrite)
	if b.CostUSD != nil && (a.CostUSD == nil || *b.CostUSD > *a.CostUSD) {
		a.CostUSD = b.CostUSD
	}
	return a
}
