package sessions

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

var (
	ErrCurrentCursorExpired = errors.New("current snapshot expired")
	ErrCurrentCursor        = errors.New("invalid current snapshot cursor")
	ErrCurrentPageLimit     = errors.New("current snapshot exceeds its page bound")
	ErrCurrentBusy          = errors.New("too many active current snapshots")
)

const (
	currentSnapshotLifetime = 30 * time.Second
	maximumCurrentSnapshots = 32
)

type CurrentSource interface {
	// ReadCurrent returns one consistent revision and its active rows. No
	// provider or terminal probes run inside this read.
	ReadCurrent(context.Context) (uint64, []api.CurrentRow, error)
	// WatchCurrent atomically samples the revision and its change signal.
	// The source closes the signal after publishing a newer revision.
	WatchCurrent() (uint64, <-chan struct{})
}

type CurrentService struct {
	source CurrentSource
	epoch  string
	clock  func() time.Time
	mu     sync.Mutex
	pages  map[string]currentSnapshot
}

type currentSnapshot struct {
	enrollment string
	current    api.CurrentRevision
	observed   time.Time
	expires    time.Time
	rows       []api.CurrentRow
}

func NewCurrentService(source CurrentSource) *CurrentService {
	return &CurrentService{source: source, epoch: api.NewUUID(), clock: time.Now, pages: make(map[string]currentSnapshot)}
}

func (s *CurrentService) Watch() (api.CurrentRevision, <-chan struct{}) {
	revision, changed := s.source.WatchCurrent()
	return api.CurrentRevision{Epoch: s.epoch, Revision: revision}, changed
}

// Snapshot freezes a paginated revision. Once issued, an unexpired cursor
// stays readable even if the host has since published a different revision.
func (s *CurrentService) Snapshot(ctx context.Context, enrollment, cursor string) (api.CurrentPage, error) {
	if cursor != "" {
		key, last, ok := strings.Cut(cursor, ".")
		if !ok || !api.ValidUUID(key) || !api.ValidUUID(last) {
			return api.CurrentPage{}, ErrCurrentCursor
		}
		s.mu.Lock()
		snapshot, found := s.pages[key]
		s.mu.Unlock()
		if !found || !s.clock().Before(snapshot.expires) {
			return api.CurrentPage{}, ErrCurrentCursorExpired
		}
		if snapshot.enrollment != enrollment {
			return api.CurrentPage{}, ErrCurrentCursor
		}
		i, found := slices.BinarySearchFunc(snapshot.rows, last, compareCurrentRow)
		if !found || i+1 == len(snapshot.rows) {
			return api.CurrentPage{}, ErrCurrentCursor
		}
		return snapshot.page(key, i+1)
	}
	revision, rows, err := s.source.ReadCurrent(ctx)
	if err != nil {
		return api.CurrentPage{}, err
	}
	rows = slices.Clone(rows)
	slices.SortFunc(rows, func(a, b api.CurrentRow) int {
		return compareCurrentRow(a, string(b.Target.Address.Instance))
	})
	for i, row := range rows {
		if !row.Target.Valid() || row.Target.Address.Enrollment != enrollment ||
			i > 0 && row.Target.Address.Instance == rows[i-1].Target.Address.Instance {
			return api.CurrentPage{}, errors.New("invalid projected current row")
		}
	}
	now := s.clock().UTC()
	snapshot := currentSnapshot{enrollment: enrollment, current: api.CurrentRevision{Epoch: s.epoch, Revision: revision},
		observed: now, expires: now.Add(currentSnapshotLifetime), rows: rows}
	key := api.NewUUID()
	page, err := snapshot.page(key, 0)
	if err != nil || page.Next == "" {
		return page, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for existing, held := range s.pages {
		if !now.Before(held.expires) {
			delete(s.pages, existing)
		} else if held.enrollment == enrollment && held.current == snapshot.current {
			return held.page(existing, 0)
		}
	}
	if len(s.pages) >= maximumCurrentSnapshots {
		return api.CurrentPage{}, ErrCurrentBusy
	}
	s.pages[key] = snapshot
	return page, nil
}

func compareCurrentRow(row api.CurrentRow, id string) int {
	return cmp.Compare(string(row.Target.Address.Instance), id)
}

func (s currentSnapshot) page(key string, start int) (api.CurrentPage, error) {
	page := api.CurrentPage{CurrentRevision: s.current, ObservedAt: s.observed, ExpiresAt: s.expires, Rows: []api.CurrentRow{}}
	// The envelope contains two UUIDs, a revision, two timestamps and the
	// bounded cursor. Leave enough room for it and the row separators.
	const envelopeBytes = 64 << 10 // first-page host metadata and loaded profiles
	left := api.CurrentPageBytes - envelopeBytes
	for end := start; end < len(s.rows) && end-start < api.CurrentPageRows; end++ {
		encoded, err := api.EncodeJSON(s.rows[end])
		if err != nil {
			return api.CurrentPage{}, err
		}
		left -= len(encoded) + 1
		if left < 0 {
			if len(page.Rows) == 0 {
				return api.CurrentPage{}, ErrCurrentPageLimit
			}
			break
		}
		page.Rows = append(page.Rows, s.rows[end])
	}
	if start+len(page.Rows) < len(s.rows) {
		page.Next = key + "." + string(page.Rows[len(page.Rows)-1].Target.Address.Instance)
	}
	return page, nil
}
