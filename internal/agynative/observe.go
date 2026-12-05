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
	PID    process.PID
	Start  process.StartIdentity
	Login  string
	Plan   string
	Status api.NativeStatus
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

// A callback can inherit TMUX from an unrelated process. Admit it only if its
// own stock ancestor is still the actual foreground in the gateway's server.
// ReadPaneProcesses resolves protected shells to their inner PTY.
func Observe(ctx context.Context, kind string, input io.Reader) error {
	if kind != "statusline" && kind != "hook" {
		return errors.New("unknown observer")
	}
	if os.Getenv("TMUX_PANE") == "" {
		return nil
	}
	at := time.Now().UTC()
	data, err := io.ReadAll(io.LimitReader(input, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		return errors.New("invalid native input")
	}
	pid := process.PID(os.Getppid())
	var actor process.Observation
	for pid > 1 {
		o, err := process.Observe(pid)
		if err != nil {
			return nil
		}
		if o.ExecutableBase() == "agy" {
			if agent, ok := agentruntime.Classify(o); !ok || agent.Provider != agentruntime.ProviderAntigravity {
				return nil
			}
			actor = o
			break
		}
		pid = o.ParentPID
	}
	if actor.PID == 0 {
		return nil
	}
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		return err
	}
	c, err := tmux.New(tmuxPath, "")
	if err != nil {
		return err
	}
	server, present, err := c.InspectServer(ctx)
	if err != nil || !present || server.Identity.Epoch == "" {
		return nil
	}
	panes, err := c.ReadPaneProcesses(ctx, server.Identity)
	if err != nil {
		return err
	}
	paneID := os.Getenv("TMUX_PANE")
	for _, p := range panes {
		if p.PaneID != paneID {
			continue
		}
		foreground, err := process.ObserveForeground(process.PID(p.PID))
		if err != nil || foreground != actor {
			continue
		}
		environment, err := process.ObserveForegroundEnvironment(process.PID(p.PID), actor)
		if err != nil {
			return nil
		}
		home := environment["HOME"]
		if !filepath.IsAbs(home) {
			return nil
		}
		home, err = filepath.EvalSymlinks(filepath.Join(home, ".gemini"))
		if err != nil {
			return nil
		}
		key := "pane/" + server.Identity.SessionToken(p.SessionID) + "/" + p.PaneID
		if kind == "hook" {
			continue
		} // hooks do not imply a displayed dialog or a completed task.
		var native statusLine
		if err := json.Unmarshal(data, &native); err != nil {
			return err
		}
		n, u, ok := native.snapshot(at)
		if !ok {
			return errors.New("invalid native activity")
		}
		sample := Sample{PID: actor.PID, Start: actor.StartIdentity, Login: native.Email, Plan: native.Plan, Status: n}
		if err := writeSample(ctx, key, sample); err != nil {
			return err
		}
		if err := writeUsage(ctx, home, HomeUsage{Login: native.Email, Plan: native.Plan, Reading: u}); err != nil {
			return err
		}
	}
	return nil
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
