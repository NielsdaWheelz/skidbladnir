// Package agynative collects only native metadata from a Skid-visible foreground process.
package agynative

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
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/appdir"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

type Sample struct {
	PID     process.PID
	Start   process.StartIdentity
	Login   string
	Plan    string
	ModelID string
	Status  api.NativeStatus
}

type EffectiveSettings struct {
	ModelID string
	Effort  string
}

func (s Sample) EffectiveSettings() EffectiveSettings {
	return EffectiveSettings{ModelID: s.ModelID, Effort: s.Status.Effort}
}

type HomeUsage struct {
	Login   string
	Plan    string
	Reading api.AntigravityUsage
}

type statusLine struct {
	Product      string
	State        string `json:"agent_state"`
	Conversation string `json:"conversation_id"`
	Email        string
	Plan         string `json:"plan_tier"`
	Model        *struct {
		ID      string
		Display string `json:"display_name"`
		Effort  string
	}
	Context *struct {
		Used *float64 `json:"used_percentage"`
	} `json:"context_window"`
	Confirmation *bool `json:"tool_confirmation_pending"`
	Quota        map[string]struct {
		Fraction *float64   `json:"remaining_fraction"`
		Amount   *float64   `json:"remaining_amount"`
		Reset    *time.Time `json:"reset_time"`
		Seconds  *int64     `json:"reset_in_seconds"`
		Disabled *bool
	}
}

func privatePath(key string) (string, error) {
	state, err := appdir.State()
	if err != nil {
		return "", err
	}
	return filepath.Join(state, "agy", fmt.Sprintf("%x.json", sha256.Sum256([]byte(key)))), nil
}
func read(key string, value any) error {
	path, err := privatePath(key)
	if err != nil {
		return err
	}
	data, err := privatefile.Read(path, 256<<10)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}
func Read(terminal, pane string, pid process.PID, start process.StartIdentity) (Sample, bool) {
	var s Sample
	err := read("pane/"+terminal+"/"+pane, &s)
	return s, err == nil && s.PID == pid && s.Start == start && s.Status.Valid()
}
func Usage(home string) (HomeUsage, error) {
	var result HomeUsage
	err := read("quota/"+home, &result)
	return result, err
}

func (s statusLine) snapshot(at time.Time) (api.NativeStatus, api.AntigravityUsage, bool) {
	n := api.NativeStatus{State: s.State, ObservedAt: at, ConversationID: s.Conversation, ToolConfirmationPending: s.Confirmation}
	if s.Model != nil {
		n.Model = s.Model.Display
		if n.Model == "" {
			n.Model = s.Model.ID
		}
		n.Effort = s.Model.Effort
	}
	if s.Context != nil {
		n.ContextUsedPercent = s.Context.Used
	}
	u := api.AntigravityUsage{SnapshotAt: at, Buckets: []api.AntigravityBucket{}}
	for id, b := range s.Quota {
		reset := b.Reset
		if reset == nil && b.Seconds != nil && *b.Seconds >= 0 && *b.Seconds <= 366*86400 {
			v := at.Truncate(time.Second).Add(time.Duration(*b.Seconds) * time.Second)
			reset = &v
		}
		u.Buckets = append(u.Buckets, api.AntigravityBucket{ID: id, RemainingFraction: b.Fraction, RemainingAmount: b.Amount, Disabled: b.Disabled, ResetsAt: reset, ObservedAt: at})
	}
	slices.SortFunc(u.Buckets, func(a, b api.AntigravityBucket) int { return strings.Compare(a.ID, b.ID) })
	return n, u, s.Product == "antigravity" && n.Valid() && u.Valid()
}

// foreground is a callback's proven origin: its own stock ancestor is still the
// actual foreground of TMUX_PANE in the gateway's server. A callback can
// inherit TMUX from an unrelated process. ReadPaneProcesses resolves protected
// shells to their inner PTY.
type foreground struct {
	pane  string // terminal identity token and pane id
	actor process.Observation
	home  string // canonical native home
}

func callbackForeground(ctx context.Context) (foreground, bool, error) {
	paneID := os.Getenv("TMUX_PANE")
	if paneID == "" {
		return foreground{}, false, nil
	}
	pid := process.PID(os.Getppid())
	var actor process.Observation
	for pid > 1 {
		o, err := process.Observe(pid)
		if err != nil {
			return foreground{}, false, nil
		}
		if agent, ok := agentruntime.Classify(o); ok && agent.Provider == agentruntime.ProviderAntigravity {
			actor = o
			break
		}
		if o.ExecutableBase() == "agy" {
			return foreground{}, false, nil
		}
		pid = o.ParentPID
	}
	if actor.PID == 0 {
		return foreground{}, false, nil
	}
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		return foreground{}, false, err
	}
	c, err := tmux.New(tmuxPath, "")
	if err != nil {
		return foreground{}, false, err
	}
	server, present, err := c.InspectServer(ctx)
	if err != nil || !present || server.Identity.Epoch == "" {
		return foreground{}, false, nil
	}
	panes, err := c.ReadPaneProcesses(ctx, server.Identity)
	if err != nil {
		return foreground{}, false, err
	}
	for _, p := range panes {
		if p.PaneID != paneID {
			continue
		}
		observed, err := process.ObserveForeground(process.PID(p.PID))
		if err != nil || observed != actor {
			continue
		}
		environment, err := process.ObserveForegroundEnvironment(process.PID(p.PID), actor)
		if err != nil || !filepath.IsAbs(environment["HOME"]) {
			return foreground{}, false, nil
		}
		home, err := filepath.EvalSymlinks(filepath.Join(environment["HOME"], ".gemini"))
		if err != nil {
			return foreground{}, false, nil
		}
		return foreground{pane: server.Identity.SessionToken(p.SessionID) + "/" + p.PaneID, actor: actor, home: home}, true, nil
	}
	return foreground{}, false, nil
}

func Observe(ctx context.Context, input io.Reader, assignment string) error {
	if assignment != "" && !api.ValidUUID(assignment) {
		return errors.New("invalid assignment id")
	}
	if os.Getenv("TMUX_PANE") == "" {
		return nil
	}
	at := time.Now().UTC()
	data, err := io.ReadAll(io.LimitReader(input, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		return errors.New("invalid native input")
	}
	f, ok, err := callbackForeground(ctx)
	if err != nil || !ok {
		return err
	}
	var native statusLine
	if err := json.Unmarshal(data, &native); err != nil {
		return err
	}
	n, u, ok := native.snapshot(at)
	if !ok {
		return errors.New("invalid native activity")
	}
	sample := Sample{PID: f.actor.PID, Start: f.actor.StartIdentity, Login: native.Email, Plan: native.Plan, Status: n}
	if native.Model != nil {
		sample.ModelID = native.Model.ID
	}
	if err := writeSample(ctx, "pane/"+f.pane, sample); err != nil {
		return err
	}
	if assignment != "" && api.ValidUUID(n.ConversationID) && native.Email != "" {
		event := AssignmentEvent{At: at, Pane: f.pane, PID: f.actor.PID, Start: f.actor.StartIdentity, Home: f.home, Event: "Status", Conversation: n.ConversationID, Account: api.BriefSHA256(strings.ToLower(native.Email))}
		if err := saveAssignmentEvent(ctx, assignment, event, n.ToolConfirmationPending != nil && *n.ToolConfirmationPending); err != nil {
			return err
		}
	}
	return writeUsage(ctx, f.home, HomeUsage{Login: native.Email, Plan: native.Plan, Reading: u})
}

func writeSample(ctx context.Context, key string, s Sample) error {
	path, err := privatePath(key)
	if err != nil {
		return err
	}
	lock, err := privatefile.Lock(ctx, path+".lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	var previous Sample
	if err := read(key, &previous); err == nil && previous.Status.ObservedAt.After(s.Status.ObservedAt) {
		return nil
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(path, data)
}
func writeUsage(ctx context.Context, home string, next HomeUsage) error {
	path, err := privatePath("quota/" + home)
	if err != nil {
		return err
	}
	lock, err := privatefile.Lock(ctx, path+".lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	prev, err := Usage(home)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if prev.Reading.SnapshotAt.After(next.Reading.SnapshotAt) {
		return nil
	}
	if strings.EqualFold(prev.Login, next.Login) {
		for i, b := range next.Reading.Buckets {
			for _, old := range prev.Reading.Buckets {
				if b.ID != old.ID {
					continue
				}
				b.ObservedAt = old.ObservedAt
				if reflect.DeepEqual(old, b) {
					next.Reading.Buckets[i] = old
				}
				break
			}
		}
	}
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(path, data)
}
