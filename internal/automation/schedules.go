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

type Scope = api.AutomationScope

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
	ID, Title, Prompt, ThreadMode string
	Scope                         Scope
	Timing                        Timing
	Enabled, AwaitingOutcome      bool
	NextAt, LastAt, RetryAt       time.Time
	LastState, LastError, InputID string
	Launch                        api.OperationKey
	LastThread                    string
	PendingInputs                 []string
	Count                         int
}

type Receipt struct{ Digest, NativeID, InputID, State, Reason, Operation, Target string }
type document struct {
	Tasks   map[string]Task
	Effects map[string]Receipt
}
type Store struct {
	path        string
	incarnation api.StoreIncarnation
	mu          sync.Mutex
	changed     chan struct{}
}

func New(root string, incarnation api.StoreIncarnation) *Store {
	return &Store{path: filepath.Join(root, "scheduled-tasks.json"), incarnation: incarnation, changed: make(chan struct{})}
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
func (s *Store) Tasks(thread string) ([]Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.read()
	if err != nil {
		return nil, err
	}
	out := []Task{}
	for _, t := range d.Tasks {
		if t.Scope.Thread == thread {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Remove schedules owned by deleted app threads. Their earlier action receipts remain readable.
func (s *Store) RemoveThreads(threads []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.read()
	if err != nil {
		return err
	}
	removed := false
	for id, task := range d.Tasks {
		if slices.Contains(threads, task.Scope.Thread) {
			delete(d.Tasks, id)
			removed = true
		}
	}
	if !removed {
		return nil
	}
	return s.write(d)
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
		if old == r {
			return nil
		}
		if old.Digest != r.Digest || old.Operation != r.Operation || old.Target != r.Target || old.State != "unknown" {
			return ErrChanged
		}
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
		if timing.TimeOfDay == "" {
			return ErrInvalid
		}
		days := slices.Clone(*a.Weekdays)
		slices.Sort(days)
		days = slices.Compact(days)
		if len(days) > 0 && (days[0] < 0 || days[len(days)-1] > 6) {
			return ErrInvalid
		}
		if len(days) != 7 {
			timing.Weekdays = days
		}
	}
	if a.RunAt != nil {
		count++
		v, err := time.Parse(time.RFC3339Nano, *a.RunAt)
		if err != nil {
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
func (s *Store) Apply(scope Scope, ownsCurrent bool, id, digest string, action api.ReviewAction, now time.Time) (Receipt, *Task, error) {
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
	} else if !exists || !t.Scope.Matches(scope) && !(ownsCurrent && scope.Thread == t.Scope.Thread) || t.LastState == "running" || t.LastState == "held" {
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
		t.start(now, s.incarnation)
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
func (t *Task) start(now time.Time, incarnation api.StoreIncarnation) {
	t.LastState = "running"
	t.AwaitingOutcome = false
	t.LastError = ""
	t.LastAt = now
	t.InputID = api.NewUUID()
	t.Launch = api.OperationKey{Incarnation: incarnation, ID: api.NewUUID()}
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
		when := t.dueAt()
		if when.IsZero() {
			continue
		}
		if next == nil || when.Before(next.dueAt()) || when.Equal(next.dueAt()) && t.ID < next.ID {
			next = &t
		}
	}
	if next == nil {
		return nil, 24 * time.Hour, s.changed, nil
	}
	if delay := next.dueAt().Sub(now); delay > 0 {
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
	if !ok || t.InputID != old.InputID || t.dueAt().IsZero() || !t.dueAt().Equal(old.dueAt()) || now.Before(t.dueAt()) {
		return nil, nil
	}
	if t.LastState == "held" {
		t.LastState, t.LastError, t.RetryAt = "running", "", time.Time{}
		d.Tasks[t.ID] = t
		return &t, s.write(d)
	}
	t.PendingInputs = pending
	switch {
	case t.Timing.TimeOfDay != "" && now.Sub(t.NextAt) > 10*time.Minute:
		t.LastState, t.LastError = "missed", "host missed the scheduled time"
	case len(pending) != 0 && t.ThreadMode == "continue" && t.Timing.RunAt.IsZero():
		t.LastError = "previous occurrence still queued"
	default:
		t.start(now, s.incarnation)
		d.Tasks[t.ID] = t
		return &t, s.write(d)
	}
	t.NextAt = t.Timing.Next(now)
	d.Tasks[t.ID] = t
	return nil, s.write(d)
}
func (t Task) dueAt() time.Time {
	if t.LastState == "held" {
		return t.RetryAt
	}
	if !t.Enabled || t.LastState == "running" {
		return time.Time{}
	}
	return t.NextAt
}

// A provider switch is a proven pre-contact hold. The same occurrence, launch and
// input are retried after the current app generation commits. No other error retries.
func (s *Store) Hold(task Task, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.read()
	if err != nil {
		return err
	}
	t, known := d.Tasks[task.ID]
	if !known || t.LastState != "running" || t.InputID != task.InputID {
		return ErrChanged
	}
	t.LastState, t.LastError, t.RetryAt = "held", "waiting for the conversation to finish switching providers", now.Add(3*time.Second)
	d.Tasks[t.ID] = t
	return s.write(d)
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
	current.AwaitingOutcome = state == "succeeded" || state == "unknown"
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

// Acknowledged delivery and a completed turn are separate facts. After a restart
// the clock observes the last occurrence for up to the same day as the native scheduler.
func (s *Store) PendingOutcomes(now time.Time) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.read()
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, task := range d.Tasks {
		if task.AwaitingOutcome && now.Before(task.LastAt.Add(24*time.Hour)) {
			ids = append(ids, task.InputID)
		}
	}
	return ids, nil
}

// RecordOutcome applies only to the matching latest occurrence. The thread and
// its result remain independently addressable after a completed one-shot is removed.
func (s *Store) RecordOutcome(input string, state api.ReviewResultState, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.read()
	if err != nil {
		return err
	}
	for id, t := range d.Tasks {
		if input != t.InputID {
			continue
		}
		if t.LastState == "running" {
			// The native result may finish before Finish records its admission.
			// Keep the result until the clock can settle that exact occurrence.
			return ErrChanged
		}
		if !t.AwaitingOutcome {
			return nil
		}
		t.AwaitingOutcome = false
		switch state {
		case api.ReviewResultAnswered:
			t.LastState, t.LastError = "succeeded", ""
			if !t.Timing.RunAt.IsZero() && t.NextAt.IsZero() && !t.LastAt.Before(t.Timing.RunAt) {
				delete(d.Tasks, id)
				return s.write(d)
			}
		case api.ReviewResultInterrupted, api.ReviewResultFailed:
			t.LastState, t.LastError = "failed", reason
			if reason == "" {
				t.LastError = "the scheduled turn " + string(state)
			}
		case api.ReviewResultUnknown:
			t.LastState, t.LastError = "unknown", reason
		default:
			return ErrInvalid
		}
		d.Tasks[id] = t
		return s.write(d)
	}
	return nil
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
