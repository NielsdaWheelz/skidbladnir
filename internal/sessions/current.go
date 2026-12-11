package sessions

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"reflect"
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
	currentStatusLifetime   = 5 * time.Second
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
	agents            map[api.SessionBinding]api.Agent
	managed           map[api.LiveTarget]ManagedObservation
	detached          map[api.SessionBinding]bool
	native            map[api.SessionBinding]NativeObservation
	claude            map[api.SessionBinding]NativeObservation
	claudeObservedAt  time.Time
	nativeObservedAt  time.Time
	workspace         WorkspaceCoverage
	changed           chan struct{}
}

// ManagedObservation binds one worker reply and its optional settings to its live target.
type ManagedObservation struct {
	Agent      api.Agent
	Status     api.TerminalStatus
	ObservedAt time.Time
}

// NativeObservation ties a display to the pane named by the map key. Claude
// also needs the selected conversation because a process can switch threads.
type NativeObservation struct {
	Display api.Session
	Thread  string
}

type currentSnapshot struct {
	enrollment    string
	current       api.CurrentRevision
	observed      time.Time
	expires       time.Time
	statusExpires time.Time
	rows          []api.CurrentRow
}

func NewCurrentService(source CurrentSource) *CurrentService {
	return &CurrentService{source: source, epoch: api.NewUUID(), clock: time.Now,
		pages: make(map[string]currentSnapshot), changed: make(chan struct{})}
}

// PublishAgents replaces optional settings observed in native agy panes.
func (s *CurrentService) PublishAgents(agents map[api.SessionBinding]api.Agent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !maps.Equal(s.agents, agents) {
		s.agents = agents
		s.publish()
	}
}

// PublishManaged replaces the host's worker sample. The caller relinquishes it.
func (s *CurrentService) PublishManaged(managed map[api.LiveTarget]ManagedObservation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	unchanged := maps.EqualFunc(s.managed, managed, func(a, b ManagedObservation) bool {
		return a.Agent == b.Agent && a.Status == b.Status
	})
	s.managed = managed
	if !unchanged {
		s.publish()
	}
}

// PublishNative replaces the last census, including its misses. Publishers
// relinquish their maps. Current status is never restored from disk.
func (s *CurrentService) PublishNative(native map[api.SessionBinding]NativeObservation, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := !reflect.DeepEqual(s.native, native)
	s.native, s.nativeObservedAt = native, at
	if changed {
		s.publish()
	}
}

func (s *CurrentService) PublishClaude(claude map[api.SessionBinding]NativeObservation, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := !reflect.DeepEqual(s.claude, claude)
	s.claude, s.claudeObservedAt = claude, at
	if changed {
		s.publish()
	}
}

func (s *CurrentService) PublishDetached(detached map[api.SessionBinding]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !maps.Equal(s.detached, detached) {
		s.detached = detached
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
	agents, managed, workspace, detached := s.agents, s.managed, s.workspace, s.detached
	native, nativeAt, claude, claudeAt := s.native, s.nativeObservedAt, s.claude, s.claudeObservedAt
	s.mu.Unlock()
	now := s.clock()
	statusExpires := now.Add(currentStatusLifetime)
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
		if binding, ok := target.Binding.(api.ManagedBinding); ok {
			open := api.SessionOpen{Kind: "managed", Target: &api.Target{ConversationID: binding.Conversation}}
			display := api.Session{TmuxName: row.Name, NameMode: api.NameAutomatic, CWD: row.Workspace, Group: row.Group, Open: open,
				TerminalStatus: api.UnknownStatus(api.ReasonWorkerStatusFailed)}
			if sample, found := managed[*target]; found && now.Before(sample.ObservedAt.Add(currentStatusLifetime)) {
				display.Agent, display.LaunchProfile, display.TerminalStatus = &sample.Agent, sample.Agent.Profile, sample.Status
				rows[i].StatusObservedAt = sample.ObservedAt.UTC()
				if expiry := sample.ObservedAt.Add(currentStatusLifetime); expiry.Before(statusExpires) {
					statusExpires = expiry
				}
			}
			display.Status = api.PresentStatus(display.TerminalStatus, display.Agent != nil, open, time.Time{})
			rows[i].Display = &display
			continue
		}
		if sample, found := native[target.Binding]; found && now.Before(nativeAt.Add(currentStatusLifetime)) {
			display := sample.Display
			at := nativeAt
			if slow, ok := claude[target.Binding]; ok && now.Before(claudeAt.Add(currentStatusLifetime)) &&
				sample.Thread == slow.Thread && sameAgent(display.Agent, slow.Display.Agent) {
				fast, provider := display.TerminalStatus, slow.Display.TerminalStatus
				if !nativeAt.After(claudeAt) ||
					provider.Source == api.SourceClaude && provider.Reason != api.ReasonProviderStatusFailed && fast.Notice == provider.Notice &&
						(fast.Interaction == api.InteractionNone || fast.Interaction == api.InteractionUnknown || fast.Interaction == provider.Interaction) {
					display.TerminalStatus, display.Status = provider, slow.Display.Status
					at = claudeAt
				}
			}
			if agent, ok := agents[target.Binding]; ok && display.Agent != nil && display.Connection == nil &&
				sameAgent(display.Agent, &agent) {
				foreground := *display.Agent
				foreground.Selection = agent.Selection
				display.Agent = &foreground
			}
			rows[i].Display, rows[i].StatusObservedAt = &display, at.UTC()
			rows[i].StatusThread = sample.Thread
			if expiry := at.Add(currentStatusLifetime); expiry.Before(statusExpires) {
				statusExpires = expiry
			}
		} else {
			if row.Display != nil {
				display := row.Display.WithoutObservation()
				rows[i].Display = &display
			}
		}
	}
	snapshot := currentSnapshot{enrollment: enrollment, current: revision,
		observed: now.UTC(), expires: now.Add(currentSnapshotLifetime), statusExpires: statusExpires, rows: rows}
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
		} else if held.enrollment == enrollment && held.current == snapshot.current && now.Before(held.statusExpires) {
			return held.page(existing, 0)
		}
	}
	if len(s.pages) >= maximumCurrentSnapshots {
		return api.CurrentPage{}, ErrCurrentBusy
	}
	s.pages[key] = snapshot
	return page, nil
}

func sameAgent(a, b *api.Agent) bool {
	return a != nil && b != nil && a.PaneID == b.PaneID && a.PID == b.PID &&
		a.StartIdentity == b.StartIdentity && a.Provider == b.Provider && a.Profile == b.Profile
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
