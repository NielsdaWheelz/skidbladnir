// Package automation runs durable host schedules for managed conversations.
package automation

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

// Scope is the durable destination. A pane or pid identifies only one visit.
type Scope struct {
	Provider, Profile, Account, Thread, CWD, Model, Effort string
	Terminal                                               api.Target
}

func (s Scope) Matches(t Scope) bool {
	return s.Provider == t.Provider && s.Profile == t.Profile && s.Account == t.Account && s.Thread == t.Thread
}

// Timing follows T3's local interval, wall-clock and single-occurrence semantics.
// Fixed-time runs missed by over ten minutes are skipped. Intervals use elapsed time.
type Timing struct {
	EveryMinutes int64
	TimeOfDay    string
	Weekdays     []int
	RunAt        time.Time
}

func (t Timing) Next(now time.Time) time.Time {
	if t.EveryMinutes > 0 {
		return now.Add(time.Duration(t.EveryMinutes) * time.Minute)
	}
	if !t.RunAt.IsZero() {
		if t.RunAt.After(now) {
			return t.RunAt
		}
		return time.Time{}
	}
	clock, err := time.Parse("15:04", t.TimeOfDay)
	if err != nil {
		return time.Time{}
	}
	for i := 0; i <= 7; i++ {
		day := now.AddDate(0, 0, i)
		when := time.Date(day.Year(), day.Month(), day.Day(), clock.Hour(), clock.Minute(), 0, 0, now.Location())
		if when.After(now) && (len(t.Weekdays) == 0 || slices.Contains(t.Weekdays, int(when.Weekday()))) {
			return when
		}
	}
	return time.Time{}
}

type Task struct {
	ID, Title, Prompt, ThreadMode           string
	Scope                                   Scope
	Timing                                  Timing
	Enabled                                 bool
	NextAt, LastAt                          time.Time
	LastState, LastError, InputID, LaunchID string
	LastThread                              string
	PendingInputs                           []string
	Count                                   int
}

type Receipt struct{ Digest, NativeID, InputID, State, Reason string }
type document struct {
	Tasks    map[string]Task
	Effects  map[string]Receipt
	Revision uint64
}
type Store struct {
	path    string
	mu      sync.Mutex
	changed chan struct{}
}

func New(root string) *Store {
	return &Store{path: filepath.Join(root, "scheduled-tasks.json"), changed: make(chan struct{})}
}

func (s *Store) read() (document, error) {
	buf, err := privatefile.ReadAll(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return document{Tasks: map[string]Task{}, Effects: map[string]Receipt{}}, nil
	}
	var d document
	if err == nil {
		err = json.Unmarshal(buf, &d)
	}
	if err == nil && (d.Tasks == nil || d.Effects == nil) {
		err = errors.New("invalid schedule store")
	}
	return d, err
}
func (s *Store) write(d document) error {
	d.Revision++
	buf, err := json.Marshal(d)
	if err != nil {
		return err
	}
	if err := privatefile.WriteFile(s.path, buf); err != nil {
		return err
	}
	close(s.changed)
	s.changed = make(chan struct{})
	return nil
}
func (s *Store) Tasks(scope Scope) ([]Task, uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.read()
	if err != nil {
		return nil, 0, err
	}
	out := []Task{}
	for _, t := range d.Tasks {
		if t.Scope.Matches(scope) {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, d.Revision, nil
}
func (s *Store) Receipt(action string) (Receipt, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.read()
	r, ok := d.Effects[action]
	return r, ok, err
}

// Record saves a confirmed effect of the host workflow engine alongside the
// other host controls. Replaying an action uses its existing proof.
func (s *Store) Record(action string, r Receipt) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.read()
	if err != nil {
		return err
	}
	if old, ok := d.Effects[action]; ok {
		if old != r {
			return ErrChanged
		}
		return nil
	}
	d.Effects[action] = r
	return s.write(d)
}

var ErrInvalid = errors.New("invalid schedule arguments")
var ErrChanged = errors.New("schedule selection changed")

type options struct {
	Title        *string `json:"title"`
	Prompt       *string `json:"prompt"`
	ThreadMode   *string `json:"threadMode"`
	Enabled      *bool   `json:"enabled"`
	EveryMinutes *int64  `json:"everyMinutes"`
	TimeOfDay    *string `json:"timeOfDay"`
	RunAt        *string `json:"runAt"`
	Weekdays     *[]int  `json:"weekdays"`
}

func change(t *Task, args api.ReviewArguments, create bool, now time.Time) error {
	var a options
	b, err := json.Marshal(args)
	if err != nil || len(args) == 0 || strictjson.Decode(b, &a) != nil {
		return ErrInvalid
	}
	for k, raw := range args {
		switch k {
		case "title", "prompt", "threadMode", "enabled", "everyMinutes", "timeOfDay", "runAt", "weekdays":
		default:
			return ErrInvalid
		}
		if string(raw) == "null" {
			return ErrInvalid
		}
	}
	if a.ThreadMode != nil {
		switch *a.ThreadMode {
		case "continue", "new_thread":
			t.ThreadMode = *a.ThreadMode
		default:
			return ErrInvalid
		}
	}
	if a.Title != nil {
		t.Title = strings.TrimSpace(*a.Title)
	}
	if a.Prompt != nil {
		t.Prompt = *a.Prompt
	}
	if t.Title == "" || len(t.Title) > 512 || strings.ContainsRune(t.Title, 0) || strings.TrimSpace(t.Prompt) == "" || len(t.Prompt) > api.ReviewTextLimit || strings.ContainsRune(t.Prompt, 0) {
		return ErrInvalid
	}
	count := 0
	var timing Timing
	if a.EveryMinutes != nil {
		count++
		if *a.EveryMinutes < 1 || *a.EveryMinutes > int64((1<<63-1)/time.Minute) {
			return ErrInvalid
		}
		timing.EveryMinutes = *a.EveryMinutes
	}
	if a.TimeOfDay != nil {
		count++
		clock, err := time.Parse("15:04", strings.TrimSpace(*a.TimeOfDay))
		if err != nil {
			return ErrInvalid
		}
		timing.TimeOfDay = clock.Format("15:04")
	}
	if a.Weekdays != nil {
		if timing.TimeOfDay == "" || len(*a.Weekdays) == 0 {
			return ErrInvalid
		}
		days := slices.Clone(*a.Weekdays)
		slices.Sort(days)
		days = slices.Compact(days)
		if days[0] < 0 || days[len(days)-1] > 6 {
			return ErrInvalid
		}
		timing.Weekdays = days
	}
	if a.RunAt != nil {
		count++
		v, err := time.Parse(time.RFC3339Nano, *a.RunAt)
		if err != nil || !v.After(now) {
			return ErrInvalid
		}
		timing.RunAt = v
	}
	if count > 1 || create && count != 1 {
		return ErrInvalid
	}
	timingChanged := count == 1 && (t.Timing.EveryMinutes != timing.EveryMinutes || t.Timing.TimeOfDay != timing.TimeOfDay || !t.Timing.RunAt.Equal(timing.RunAt) || !slices.Equal(t.Timing.Weekdays, timing.Weekdays))
	if timingChanged {
		t.Timing = timing
	}
	wasEnabled := t.Enabled
	if a.Enabled != nil {
		t.Enabled = *a.Enabled
	}
	if t.Enabled && (timingChanged || !wasEnabled) {
		t.NextAt = t.Timing.Next(now)
		if t.NextAt.IsZero() {
			return ErrInvalid
		}
	}
	if !t.Enabled {
		t.NextAt = time.Time{}
	}
	return nil
}

// Apply binds one caller action to one durable schedule mutation. A run request
// commits its input ID before dispatch, making recovery observation-only.
func (s *Store) Apply(scope Scope, id, digest string, action api.ReviewAction, now time.Time) (Receipt, *Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.read()
	if err != nil {
		return Receipt{}, nil, err
	}
	if old, ok := d.Effects[id]; ok {
		if old.Digest != digest {
			return Receipt{}, nil, ErrChanged
		}
		return old, nil, nil
	}
	t, exists := d.Tasks[action.TargetID]
	var dispatch *Task
	if action.Operation == "schedule.create" {
		if action.TargetID != scope.Thread {
			return Receipt{}, nil, ErrChanged
		}
		t = Task{ID: id, Scope: scope, Enabled: true, ThreadMode: "continue"}
	} else if !exists || !t.Scope.Matches(scope) || t.LastState == "running" {
		return Receipt{}, nil, ErrChanged
	}
	switch action.Operation {
	case "schedule.create", "schedule.edit":
		if err := change(&t, action.Arguments, action.Operation == "schedule.create", now); err != nil {
			return Receipt{}, nil, err
		}
	case "schedule.enable":
		if len(action.Arguments) != 1 || action.Arguments["enabled"] == nil {
			return Receipt{}, nil, ErrInvalid
		}
		if err := change(&t, action.Arguments, false, now); err != nil {
			return Receipt{}, nil, err
		}
	case "schedule.run":
		if len(action.Arguments) != 0 {
			return Receipt{}, nil, ErrInvalid
		}
		t.start(now)
		dispatch = &t
	case "schedule.delete":
		if len(action.Arguments) != 0 {
			return Receipt{}, nil, ErrInvalid
		}
	default:
		return Receipt{}, nil, ErrInvalid
	}
	if action.Operation == "schedule.delete" {
		delete(d.Tasks, t.ID)
	} else {
		d.Tasks[t.ID] = t
	}
	r := Receipt{Digest: digest, NativeID: t.ID, State: "applied"}
	if dispatch != nil {
		r.InputID, r.State = dispatch.InputID, "unknown"
	}
	d.Effects[id] = r
	return r, dispatch, s.write(d)
}
func (t *Task) start(now time.Time) {
	t.LastState = "running"
	t.LastError = ""
	t.LastAt = now
	t.InputID = api.NewUUID()
	t.LaunchID = api.NewUUID()
	t.Count++
}

// Next coalesces timer wake-ups. A write wakes a host that was sleeping
// through the next occurrence, including a host with no schedules yet.
func (s *Store) Next(now time.Time) (*Task, time.Duration, <-chan struct{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.read()
	if err != nil {
		return nil, 5 * time.Second, s.changed, err
	}
	var next *Task
	for _, t := range d.Tasks {
		if !t.Enabled || t.LastState == "running" || t.NextAt.IsZero() {
			continue
		}
		if next == nil || t.NextAt.Before(next.NextAt) || t.NextAt.Equal(next.NextAt) && t.ID < next.ID {
			next = &t
		}
	}
	if next == nil {
		return nil, 24 * time.Hour, s.changed, nil
	}
	if delay := next.NextAt.Sub(now); delay > 0 {
		return nil, delay, s.changed, nil
	}
	return next, 0, s.changed, nil
}

// BeginDue rechecks the selection after reading outstanding native input.
func (s *Store) BeginDue(old Task, now time.Time, pending []string) (*Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.read()
	if err != nil {
		return nil, err
	}
	t, ok := d.Tasks[old.ID]
	if !ok || !t.Enabled || t.LastState == "running" || t.InputID != old.InputID || !t.NextAt.Equal(old.NextAt) || now.Before(t.NextAt) {
		return nil, nil
	}
	t.PendingInputs = pending
	switch {
	case t.Timing.TimeOfDay != "" && now.Sub(t.NextAt) > 10*time.Minute:
		t.LastState, t.LastError = "missed", "host missed the scheduled time"
	case len(pending) != 0 && t.ThreadMode == "continue" && t.Timing.RunAt.IsZero():
		t.LastError = "previous occurrence still queued"
	default:
		t.start(now)
		d.Tasks[t.ID] = t
		return &t, s.write(d)
	}
	t.NextAt = t.Timing.Next(now)
	d.Tasks[t.ID] = t
	return nil, s.write(d)
}
func (s *Store) Running() ([]Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.read()
	if err != nil {
		return nil, err
	}
	out := []Task{}
	for _, v := range d.Tasks {
		if v.LastState == "running" {
			out = append(out, v)
		}
	}
	return out, nil
}
func (s *Store) Finish(t Task, state, reason, thread string, pending bool, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.read()
	if err != nil {
		return err
	}
	current, ok := d.Tasks[t.ID]
	if !ok || current.InputID != t.InputID || current.LastState != "running" {
		return ErrChanged
	}
	current.LastState = state
	current.LastError = reason
	current.LastThread = thread
	if pending {
		current.PendingInputs = append(current.PendingInputs, current.InputID)
	}
	if current.Enabled {
		from := now
		if !current.Timing.RunAt.IsZero() {
			from = current.LastAt
		}
		current.NextAt = current.Timing.Next(from)
		if current.NextAt.IsZero() {
			current.Enabled = false
		}
	}
	d.Tasks[t.ID] = current
	for id, e := range d.Effects {
		if e.InputID == current.InputID {
			e.State, e.Reason = "failed", reason
			if state == "succeeded" {
				e.State, e.Reason = "applied", ""
			} else if state == "unknown" {
				e.State = "unknown"
			}
			d.Effects[id] = e
		}
	}
	return s.write(d)
}
func (t Task) Status() string {
	parts := []string{"enabled"}
	if !t.Enabled {
		parts[0] = "paused"
	}
	if t.LastState != "" {
		parts = append(parts, t.LastState)
	}
	if !t.NextAt.IsZero() {
		parts = append(parts, "next "+t.NextAt.Local().Format(time.RFC3339))
	}
	if t.LastError != "" {
		parts = append(parts, t.LastError)
	}
	return strings.Join(parts, " · ")
}
func (t Task) Description() string {
	switch {
	case t.Timing.EveryMinutes != 0:
		return fmt.Sprintf("every %d minutes", t.Timing.EveryMinutes)
	case t.Timing.TimeOfDay != "":
		return t.Timing.TimeOfDay
	default:
		return t.Timing.RunAt.Local().Format(time.RFC3339)
	}
}
