package usagehistory

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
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

type cachedFile struct {
	Since *time.Time // oldest timestamp covered by this scan, nil for a pre-setting cache

	Source      string
	Mtime, Size int64
	Events      []event
	Partial     bool
}

// Read refreshes the accounting cache from cutoff onward. Sources are enrolled native
// journals only. An alias of the same account is one source. A journal shared
// between distinct accounts has no provable account attribution.
func Read(ctx context.Context, stateDir string, profiles []agentruntime.Profile, cutoff time.Time) ([]Record, []string, error) {
	path := filepath.Join(stateDir, "usage-history-v1.json")
	lock, err := privatefile.Lock(ctx, path+".lock")
	if err != nil {
		return nil, nil, err
	}
	defer lock.Close()
	cache := make(map[string]cachedFile)
	if f, err := privatefile.Open(path); err == nil {
		err = errors.Join(json.NewDecoder(f).Decode(&cache), f.Close())
		if err != nil {
			return nil, nil, err
		}
		if cache == nil {
			return nil, nil, errors.New("invalid usage history cache")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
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
	dirty := false
	for id, s := range sources {
		failed := len(s.accounts) > 1
		err := filepath.WalkDir(s.root, func(path string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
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
			if ok && old.Since != nil && !cutoff.Before(*old.Since) && old.Mtime == info.ModTime().UnixNano() && old.Size == info.Size() {
				return nil
			}
			records, bad, err := readJournal(ctx, path, s.provider, cutoff)
			if err != nil {
				failed = true
				return ctx.Err()
			}
			if len(s.accounts) == 1 {
				// A shared source can later be rebound to one account. Old
				// requests keep their previous attribution across a full reread.
				previous := make(map[string]string, len(old.Events))
				for _, r := range old.Events {
					previous[r.Key] = r.Account
				}
				for i, r := range records {
					owner, known := previous[r.Key]
					if !known || owner == s.accounts[0] {
						records[i].Account = s.accounts[0]
					}
				}
			}
			cache[key] = cachedFile{&cutoff, id, info.ModTime().UnixNano(), info.Size(), records, bad}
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

	// Retain accounting for a deleted transcript, pruning by event time even
	// if a long-running file still has fresh records.
	type scopedID struct{ source, key string }
	distinct := make(map[scopedID]event)
	for key, file := range cache {
		s := sources[file.Source]
		retained := file.Events[:0]
		if s != nil {
			if file.Partial && !time.Unix(0, file.Mtime).Before(cutoff) {
				for _, scope := range s.accounts {
					incomplete[scope] = true
				}
			}
			for _, r := range file.Events {
				if r.At.Before(cutoff) {
					continue
				}
				if len(s.accounts) != 1 || r.Account != s.accounts[0] {
					if r.Account != "" {
						r.Account = ""
						dirty = true
					}
					for _, scope := range s.accounts {
						incomplete[scope] = true
					}
				}
				retained = append(retained, r)
				r.Provider = s.provider
				id := scopedID{file.Source, r.Key}
				if held, ok := distinct[id]; ok {
					r = mergeCopies(held, r)
				}
				distinct[id] = r
			}
		}
		if s == nil || len(retained) == 0 && time.Unix(0, file.Mtime).Before(cutoff) {
			delete(cache, key)
			dirty = true
		} else if len(retained) != len(file.Events) {
			file.Since = &cutoff
			file.Events = retained
			cache[key] = file
			dirty = true
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if dirty {
		if err := privatefile.WriteStream(path, func(w io.Writer) error { return json.NewEncoder(w).Encode(cache) }); err != nil {
			return nil, nil, err
		}
	}

	records := make([]Record, 0, len(distinct))
	for _, r := range distinct {
		price(&r)
		records = append(records, r.Record)
	}
	var problems []string
	for scope := range incomplete {
		problems = append(problems, scope)
	}
	slices.Sort(problems)
	return records, problems, nil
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
