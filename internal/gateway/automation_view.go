package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/automation"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
)

func scheduleForms(create bool) []api.ReviewActionForm {
	base := []api.ReviewActionField{
		{Key: "title", Label: "Name", Kind: "text", Required: create},
		{Key: "prompt", Label: "Prompt to send", Kind: "text", Required: create},
		{Key: "threadMode", Label: "Destination", Kind: "choice", Choices: []string{"continue", "new_thread"}},
	}
	var forms []api.ReviewActionForm
	if !create {
		forms = append(forms, api.ReviewActionForm{Label: "Change prompt or destination", RequireAny: true, Fields: base})
	}
	options := []api.ReviewActionForm{
		{Label: "Repeat at an interval", Fields: []api.ReviewActionField{{Key: "everyMinutes", Label: "Every how many minutes?", Kind: "integer", Required: true, Min: new(int64(1))}}},
		{Label: "Repeat at a local time", Fields: []api.ReviewActionField{{Key: "timeOfDay", Label: "Local time (HH:MM)", Kind: "text", Required: true}, {Key: "weekdays", Label: "Days (0 = Sunday through 6 = Saturday), e.g. [1,2,3,4,5]. Leave blank for every day.", Kind: "json"}}},
		{Label: "Run once", Fields: []api.ReviewActionField{{Key: "runAt", Label: "Date and time with UTC offset (RFC 3339)", Kind: "text", Required: true}}},
	}
	for _, f := range options {
		f.Fields = append(append([]api.ReviewActionField{}, base...), f.Fields...)
		forms = append(forms, f)
	}
	return forms
}

func scheduleOffers(target api.ReviewTarget, tasks []automation.Task) ([]api.ReviewWork, []api.ReviewAvailableAction) {
	actions := []api.ReviewAvailableAction{{Operation: "schedule.create", Target: target.Thread, Label: "Schedule a prompt", Scope: "thread", Forms: scheduleForms(true)}}
	var work []api.ReviewWork
	for _, t := range tasks {
		summary := api.ReviewSchedule{Enabled: t.Enabled, ThreadMode: t.ThreadMode, Timing: t.Description(), Count: t.Count, LastState: t.LastState, LastError: t.LastError, InputID: t.InputID, Thread: t.LastThread}
		if !t.NextAt.IsZero() {
			summary.NextAt = t.NextAt.Format(time.RFC3339)
		}
		work = append(work, api.ReviewWork{ID: t.ID, Kind: "schedule", State: t.Status(), Label: t.Title, Schedule: &summary})
		reason := ""
		if t.LastState == "held" {
			reason = t.LastError
		} else if t.LastState == "running" {
			reason = "a scheduled run is being submitted"
		}
		toggle := "Enable"
		if t.Enabled {
			toggle = "Pause"
		}
		actions = append(actions,
			api.ReviewAvailableAction{Operation: "schedule.run", Target: t.ID, Label: "Run now", Scope: "schedule", Reason: reason, Forms: []api.ReviewActionForm{{}}},
			api.ReviewAvailableAction{Operation: "schedule.edit", Target: t.ID, Label: "Edit schedule", Scope: "schedule", Reason: reason, Current: t.Prompt, Forms: scheduleForms(false)},
			api.ReviewAvailableAction{Operation: "schedule.enable", Target: t.ID, Label: toggle + " schedule", Scope: "schedule", Reason: reason, Current: fmt.Sprint(t.Enabled), Forms: []api.ReviewActionForm{{Fields: []api.ReviewActionField{{Key: "enabled", Label: "Enabled", Kind: "boolean", Required: true}}}}},
			api.ReviewAvailableAction{Operation: "schedule.delete", Target: t.ID, Label: "Delete schedule", Scope: "schedule", Reason: reason, Forms: []api.ReviewActionForm{{}}})
	}
	return work, actions
}

func (g *Gateway) scheduledTasks(ctx context.Context, actor api.ReviewTarget) ([]automation.Task, error) {
	tasks, err := g.schedules.Tasks(actor.Thread)
	scope := scheduleScope(actor)
	if err != nil || !slices.ContainsFunc(tasks, func(t automation.Task) bool { return !t.Scope.Matches(scope) }) {
		return tasks, err
	}
	// A switch preserves the application thread and its schedules. Only the
	// committed current native owner may inspect work from its prior generation.
	current, e := g.sessions.CurrentConversation(ctx, actor.Thread)
	if e == nil && current.Provider == scope.Provider && current.Profile == scope.Profile && current.Account == scope.Account {
		return tasks, nil
	}
	return slices.DeleteFunc(tasks, func(t automation.Task) bool { return !t.Scope.Matches(scope) }), nil
}

// A delta includes both transcript and host task changes. Native source and
// detail revisions still come directly from the source item.
func (g *Gateway) managedViewWithAutomation(ctx context.Context, socket string, actor api.ReviewTarget, in api.ReviewPageRequest) (managedworker.View, []api.ReviewWork, error) {
	if strings.HasPrefix(in.WorkID, runPrefix) || strings.HasPrefix(in.WorkID, definitionPrefix) {
		v, e := g.inspectWorkflow(ctx, socket, in)
		return v, nil, e
	}
	native := in
	since, hostRev, _ := strings.Cut(in.Since, "~automation-")
	native.Since = since
	_, exact := ctx.Value(lifecycleManagedPageKey{}).(lifecycleManagedPage)
	read := func() (managedworker.View, error) {
		if exact {
			return managedworker.ReadWriterView(ctx, socket, actor, native)
		}
		return managedworker.ReadView(ctx, socket, actor.Foreground.Provider, actor.Account, native)
	}
	v, err := read()
	var editorAvailable bool
	v.AvailableActions, editorAvailable = g.memoryEditorActions(ctx, v.AvailableActions)
	if err != nil || !in.Latest || in.WorkID != "" || in.Detail != nil || in.Kind == "edits" || v.SessionProtocol != api.ManagedSessionProtocol {
		return v, nil, err
	}
	actor.Thread = v.Thread
	tasks, err := g.scheduledTasks(ctx, actor)
	if err != nil {
		return v, nil, err
	}
	menu := g.workflowOffers(ctx, actor)
	work, actions := scheduleOffers(actor, tasks)
	work = append(work, menu.work...)
	actions = append(actions, menu.actions...)
	// A private engine timestamp is not a change in the visible dashboard.
	projected, err := json.Marshal(struct {
		Work         []api.ReviewWork
		Actions      []api.ReviewAvailableAction
		MemoryEditor bool `json:",omitempty"`
	}{work, actions, editorAvailable})
	if err != nil {
		return v, nil, err
	}
	revision := fmt.Sprintf("%x", sha256.Sum256(projected))
	if in.Since != "" && revision != hostRev && v.Unchanged && in.Delta && v.WindowBlocks != nil && *v.WindowBlocks >= 0 {
		v.Unchanged = false
		v.BaseRevision, v.RetainBlocks = in.Since, v.WindowBlocks
	} else if in.Since != "" && revision != hostRev && v.Unchanged {
		native.Since, native.Delta = "", false
		native.Conversation = &api.ReviewConversation{Provider: actor.Foreground.Provider, Account: actor.Account, Thread: v.Thread}
		v, err = read()
		if err != nil {
			return v, nil, err
		}
		v.AvailableActions, _ = g.memoryEditorActions(ctx, v.AvailableActions)
		v.Reset = true
	}
	if v.BaseRevision != "" {
		v.BaseRevision = in.Since
	}
	if v.Revision != "" {
		v.Revision += "~automation-" + revision
	}
	v.AvailableActions = append(v.AvailableActions, actions...)
	return v, work, nil
}
