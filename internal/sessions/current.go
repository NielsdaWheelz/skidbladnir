package sessions

import (
	"cmp"
	"context"
	"errors"
	"maps"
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
	// ReadCurrent returns one consistent revision and its recovery slots. No
	// provider or terminal probes run inside this read.
	ReadCurrent(context.Context) (uint64, []api.CurrentRow, error)
	// WatchCurrent atomically samples the revision and its change signal.
	// The source closes the signal after publishing a newer revision.
	WatchCurrent() (uint64, <-chan struct{})
}

type CurrentService struct {
	source            CurrentSource
	epoch             string
	clock             func() time.Time
	mu                sync.Mutex
	pages             map[string]currentSnapshot
	durable, revision uint64
	agents            map[api.SessionBinding]CurrentAgentSample
	detached          map[api.SessionBinding]bool
	observed          map[api.SessionBinding]bool
	workspace         WorkspaceCoverage
	changed           chan struct{}
}

type currentSnapshot struct {
	enrollment string
	current    api.CurrentRevision
	observed   time.Time
	expires    time.Time
	rows       []api.CurrentRow
}

func NewCurrentService(source CurrentSource) *CurrentService {
	return &CurrentService{source: source, epoch: api.NewUUID(), clock: time.Now,
		pages: make(map[string]currentSnapshot), changed: make(chan struct{})}
}

// CurrentAgentSample joins status to the same managed writer observation as
// the agent's process and selection. Native samples carry only the agent.
type CurrentAgentSample struct {
	Agent  api.Agent
	Status api.TerminalStatus
}

// PublishAgents replaces the host's runtime sample. The caller relinquishes
// the map. Samples belong to the watch and its snapshots, never to the store.
func (s *CurrentService) PublishAgents(agents map[api.SessionBinding]CurrentAgentSample) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if maps.Equal(s.agents, agents) {
		return
	}
	s.agents = agents
	s.publish()
}

// PublishNative overlays existing open slots. Both maps must remain immutable.
func (s *CurrentService) PublishNative(detached, observed map[api.SessionBinding]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !maps.Equal(s.detached, detached) || !maps.Equal(s.observed, observed) {
		s.detached, s.observed = detached, observed
		s.publish()
	}
}

func (s *CurrentService) PublishWorkspaceCoverage(coverage WorkspaceCoverage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.workspace.Equal(coverage) {
		return
	}
	s.workspace = coverage
	s.publish()
}

func (s *CurrentService) Watch() (api.CurrentRevision, <-chan struct{}, <-chan struct{}) {
	durable, changed := s.source.WatchCurrent()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.advance(durable), changed, s.changed
}

// advance runs with mu held. ReadCurrent may see a commit before WatchCurrent
// announces it, but a later caller cannot roll the publication back.
func (s *CurrentService) advance(durable uint64) api.CurrentRevision {
	if durable > s.durable {
		s.durable = durable
		s.publish()
	}
	return api.CurrentRevision{Epoch: s.epoch, Revision: s.revision}
}

func (s *CurrentService) publish() {
	s.revision++
	close(s.changed)
	s.changed = make(chan struct{})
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
	durable, rows, err := s.source.ReadCurrent(ctx)
	if err != nil {
		return api.CurrentPage{}, err
	}
	announced, _ := s.source.WatchCurrent()
	s.mu.Lock()
	revision := s.advance(max(durable, announced))
	if durable < s.durable {
		s.mu.Unlock()
		return api.CurrentPage{}, ErrCurrentCursorExpired
	}
	agents, workspace, detached, observed := s.agents, s.workspace, s.detached, s.observed
	s.mu.Unlock()
	rows = slices.Clone(rows)
	slices.SortFunc(rows, func(a, b api.CurrentRow) int {
		return compareCurrentRow(a, string(b.Slot.SessionID))
	})
	for i, row := range rows {
		if !row.Valid() || i > 0 && row.Slot.SessionID == rows[i-1].Slot.SessionID {
			return api.CurrentPage{}, errors.New("invalid projected current row")
		}
		target := row.State.Target
		if target == nil {
			continue
		}
		if target.Address.Enrollment != enrollment {
			return api.CurrentPage{}, errors.New("invalid projected current authority")
		}
		rows[i].Detached = detached[target.Binding]
		switch target.Binding.(type) {
		case api.OwnedBinding, api.ImportedBinding:
			if row.State.Readiness == api.RecoveryReady && !workspace.Contains(target.Binding) {
				rows[i].State.Readiness = api.RecoveryCannotOpen
				rows[i].State.Reason = "workspace_layout_not_saved"
			}
		}
		if sample, ok := agents[target.Binding]; ok {
			agent := sample.Agent
			if _, managed := target.Binding.(api.ManagedBinding); managed {
				rows[i].ManagedAgent, rows[i].Status = &agent, &sample.Status
			} else if display := row.Display; display != nil && display.Agent != nil && display.Connection == nil &&
				display.Agent.PaneID == agent.PaneID && display.Agent.PID == agent.PID &&
				display.Agent.StartIdentity == agent.StartIdentity && display.Agent.Provider == agent.Provider {
				enriched, foreground := *display, *display.Agent
				foreground.Selection = agent.Selection
				enriched.Agent = &foreground
				rows[i].Display = &enriched
			}
		}
		if binding, imported := target.Binding.(api.ImportedBinding); imported && !observed[binding] && rows[i].Display != nil {
			display := *rows[i].Display
			display.Foreground, display.ForegroundUnknown = "", true
			rows[i].Display = &display
		}
	}
	now := s.clock().UTC()
	snapshot := currentSnapshot{enrollment: enrollment, current: revision,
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
	return cmp.Compare(string(row.Slot.SessionID), id)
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
		page.Next = key + "." + string(page.Rows[len(page.Rows)-1].Slot.SessionID)
	}
	return page, nil
}
