package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/automation"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func (g *Gateway) taskPath(id string) string {
	return filepath.Join(g.stateDir, "agent-delegations", id+".json")
}

var errDelegationCheckout = fmt.Errorf("%w: missing or invalid delegated checkout", review.ErrStale)

func recordedDelegationCheckout(task api.AgentDelegation) bool {
	if !task.NewWorktree {
		return true
	}
	pin := task.Worktree
	return pin != nil && pin.BaseRef != "" && filepath.IsAbs(pin.CWD) && pin.CWD == task.LaunchCWD
}

func (g *Gateway) readDelegation(id string) (task api.AgentDelegation, err error) {
	data, err := privatefile.Read(g.taskPath(id), api.PromptResponseLimit)
	if err != nil {
		return task, err
	}
	err = json.Unmarshal(data, &task)
	if err == nil && task.ID != id {
		err = review.ErrStale
	}
	if err == nil && !recordedDelegationCheckout(task) {
		err = errDelegationCheckout
	}
	return
}
func (g *Gateway) saveDelegation(task api.AgentDelegation) error {
	data, err := api.EncodeJSON(task)
	if err != nil {
		return err
	}
	if len(data) > api.PromptResponseLimit {
		return review.ErrOversize
	}
	return privatefile.WriteFile(g.taskPath(task.ID), data)
}

// Archive and delegated admission must agree on whether a thread still owns a task.
func (g *Gateway) archiveTasks(archive bool) (map[string]bool, func(), error) {
	if !archive {
		return nil, func() {}, nil
	}
	g.delegationMu.Lock()
	active := make(map[string]bool)
	files, err := os.ReadDir(filepath.Dir(g.taskPath("")))
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	for _, file := range files {
		id := strings.TrimSuffix(file.Name(), ".json")
		if !api.ValidUUID(id) {
			continue
		}
		task, e := g.readDelegation(id)
		if errors.Is(e, errDelegationCheckout) {
			continue
		}
		if e != nil {
			err = e
			break
		}
		if task.State == "starting" || task.State == "sending" || task.State == "running" {
			active[task.Parent.Thread] = true
		}
	}
	return active, g.delegationMu.Unlock, err
}

type delegationWorkspaceError struct {
	code, message string
	status        int
}

func (e delegationWorkspaceError) Error() string { return e.message }

func (g *Gateway) agentDelegation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !api.ValidUUID(id) {
		reviewError(w, review.ErrInvalid)
		return
	}
	if r.Method == http.MethodGet {
		task, err := g.readDelegation(id)
		if errors.Is(err, os.ErrNotExist) {
			err = review.ErrMissing
		}
		reviewResult(w, task, err)
		return
	}
	in, ok := decodeJSON[api.AgentDelegationRequest](w, r)
	if !ok || !requireManagedReviewProtocol(w, in.SessionProtocol) {
		return
	}
	if _, err := machine.Parse(in.Machine); err != nil || !api.ValidUUID(in.Epoch) || !api.ValidReviewWorkID(in.Run) || in.Parent.Session.Machine != g.machine.String() || in.Profile == "" {
		reviewError(w, review.ErrInvalid)
		return
	}
	if _, err := group.ParseDraft(in.Group); err != nil {
		reviewError(w, review.ErrInvalid)
		return
	}
	task, err := g.admitDelegation(r.Context(), id, in)
	if choice, ok := err.(delegationWorkspaceError); ok {
		writeError(w, apiError{api.Error{Code: choice.code, Message: choice.message}, choice.status})
		return
	}
	if err == nil && (task.State == "starting" || task.State == "sending") {
		_ = g.advanceDelegation(r.Context(), id)
		task, err = g.readDelegation(id)
	}
	reviewResult(w, task, err)
}

func (g *Gateway) admitDelegation(ctx context.Context, id string, in api.AgentDelegationRequest) (api.AgentDelegation, error) {
	g.delegationMu.Lock()
	defer g.delegationMu.Unlock()
	if in.Assignment == nil {
		in.Prompt = api.TrimPromptText(in.Prompt)
	} else if in.Scratch || in.NewWorktree || len(in.AdditionalDirectories) != 0 || in.TrustAdditionalDirs {
		return api.AgentDelegation{}, review.ErrInvalid
	} else if !in.Assignment.FitsInput(in.Prompt, nil) {
		return api.AgentDelegation{}, review.ErrOversize
	}
	if len(in.AdditionalDirectories) == 0 {
		in.AdditionalDirectories = nil // the saved optional field omits an empty list
	}
	task, err := g.readDelegation(id)
	if err == nil {
		previous := task.AgentDelegationRequest
		if previous.Assignment == nil {
			previous.Prompt = api.TrimPromptText(previous.Prompt)
		}
		if !reflect.DeepEqual(in, previous) {
			return task, delegationWorkspaceError{"DelegationIdConflict", "this task id already names a different request or an earlier turn's request. read it with skid start --delegate --id ID --observe.", http.StatusConflict}
		}
		return task, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return task, err
	}
	if api.TrimPromptText(in.Prompt) == "" || !api.ValidPromptText(in.Prompt) {
		return task, review.ErrInvalid
	}
	// Extra wire capacity is for the prompted turn. Keep the original bound
	// on launch options before making a durable task record.
	options := in
	options.Prompt = ""
	options.Assignment = nil // the corpus is charged with the brief above
	if data, err := api.EncodeJSON(options); err != nil || len(data) > api.RequestBodyLimit {
		return task, review.ErrOversize
	}
	mode := api.LaunchManaged
	if in.Assignment != nil {
		mode = api.LaunchNative
	}
	if g.peers == nil {
		return task, delegationWorkspaceError{"machine_unknown", "the execution host is unavailable", http.StatusServiceUnavailable}
	}
	profile, failure := g.peers.CheckAgentLaunch(ctx, in.Machine, in.Profile, mode)
	if failure != nil {
		return task, delegationWorkspaceError{failure.Code, "the execution host could not confirm the requested launch interface", http.StatusConflict}
	}
	if in.Assignment != nil && (profile.Provider != "Antigravity" || !profile.NativeAssignment || !api.ValidSHA256(profile.AccountScope) || in.ExpectedAccount != profile.AccountScope) {
		return task, delegationWorkspaceError{"native_profile_unavailable", "the execution host could not verify this native assignment account", http.StatusConflict}
	}
	socket, err := g.managedActor(ctx, in.Parent)
	if err != nil {
		return task, err
	}
	op := "delegation-parent"
	if in.NewWorktree {
		if in.Scratch || in.Machine != g.machine.String() {
			return task, delegationWorkspaceError{"DelegationWorktreeUnsupported", "an isolated delegated checkout requires the parent's local project. use a shared checkout for this task.", http.StatusBadRequest}
		}
		op = "delegation-parent-worktree"
	}
	c, err := managedworker.Call(ctx, socket, managedworker.Request{Op: op})
	if in.NewWorktree && errors.Is(err, io.EOF) {
		return task, delegationWorkspaceError{"DelegationWorktreeUnavailable", "the parent worker could not confirm its checkout. reopen the parent conversation with the updated worker.", http.StatusConflict}
	}
	if err != nil {
		return task, err
	}
	if c.SessionProtocol != api.ManagedSessionProtocol || c.Thread != in.Parent.Thread || c.CurrentRoot != in.Run || c.Epoch != in.Epoch || !c.DelegationModes.Valid() {
		return task, review.ErrStale
	}
	selected, ok := c.DelegationModes.Select(in.RuntimeMode, in.InteractionMode)
	if !ok {
		return task, review.ErrInvalid
	}
	pending, e := os.ReadDir(g.stopPath(in.Parent, in.Run))
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return task, e
	}
	for _, stop := range pending {
		if !api.ValidUUID(stop.Name()) {
			continue
		}
		r, e := g.currentReviewInput(ctx, stop.Name(), false)
		if e != nil || (r.State != "refused" && r.State != "conflict" && r.State != "invalid") {
			return task, review.ErrStale
		}
	}
	cwd := in.CWD
	if in.Machine == g.machine.String() && !in.Scratch {
		// A local delegated task may share the parent workspace or ask for a
		// worktree of it. The workspace is part of a sandbox's authority.
		if cwd == "" {
			cwd = c.Workspace
		}
		selected, e := filepath.EvalSymlinks(cwd)
		parent, e2 := filepath.EvalSymlinks(c.Workspace)
		if e != nil || e2 != nil || selected != parent {
			return task, review.ErrInvalid
		}
		for _, directory := range in.AdditionalDirectories {
			if !slices.Contains(c.AdditionalDirectories, directory) {
				return task, review.ErrInvalid
			}
		}
	}
	if in.NewWorktree {
		switch c.State {
		case "unavailable":
			return task, delegationWorkspaceError{"DelegationWorktreeUnavailable", "the parent checkout could not be inspected. retry the task.", http.StatusServiceUnavailable}
		case "refused":
			return task, delegationWorkspaceError{"DelegationWorktreeUnsupported", c.Reason + ". use shared isolation to work in the parent's checkout.", http.StatusBadRequest}
		}
		if c.DelegatedWorktree == nil || c.DelegatedWorktree.BaseRef == "" || !filepath.IsAbs(c.DelegatedWorktree.CWD) {
			return task, review.ErrInvalid
		}
		cwd = c.DelegatedWorktree.CWD
	}
	if cwd == "" && !in.Scratch {
		cwd = "~"
	}
	task = api.AgentDelegation{AgentDelegationRequest: in, LaunchCWD: cwd, Worktree: c.DelegatedWorktree, ID: id, InputID: api.WorkflowID("delegated input", id), WakeID: api.WorkflowID("delegated return", id), Modes: selected, State: "starting"}
	return task, g.saveDelegation(task)
}

// Only an actual application-task birth can consume the parent's recorded modes.
func (g *Gateway) delegatedBirth(ctx context.Context, id string, in api.AgentLaunchRequest) bool {
	if in.Parent == nil || in.NewWorktree && (in.DelegatedWorktree == nil || in.Parent.Machine != g.machine.String()) || in.Conversation != nil || in.ForkFrom != nil || in.ResumeFrom != "" || in.DelegationModes == nil || !in.DelegationModes.Valid() {
		return false
	}
	var task api.AgentDelegation
	if err := g.peers.Review(ctx, in.Parent.Machine, http.MethodGet, api.AgentDelegationsPath+id, nil, &task); err != nil {
		return false
	}
	return task.ID == id && task.Machine == g.machine.String() && task.Parent.Session == *in.Parent && task.Profile == in.Profile && task.LaunchCWD == in.CWD && task.Modes == *in.DelegationModes && task.ExpectedAccount == in.ExpectedAccount && task.NewWorktree == in.NewWorktree &&
		reflect.DeepEqual(task.Worktree, in.DelegatedWorktree) && in.WorktreeBaseRef == "" && in.WorktreeRepositories == nil && in.WorktreeBranch == "" && !in.RequireGitProject &&
		task.Scratch == in.Scratch && slices.Equal(task.AdditionalDirectories, in.AdditionalDirectories) && task.TrustAdditionalDirs == in.TrustAdditionalDirs && reflect.DeepEqual(task.Model, in.Model) && reflect.DeepEqual(task.Effort, in.Effort) && valueOf(in.OptionalTmuxName) == task.Name && valueOf(in.Group) == task.Group && in.Objective == nil && !in.SelectedRetained && !in.RestoreArchive
}

func (g *Gateway) runDelegations(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		entries, _ := os.ReadDir(filepath.Dir(g.taskPath("")))
		for _, entry := range entries {
			id := strings.TrimSuffix(entry.Name(), ".json")
			if !api.ValidUUID(id) {
				continue
			}
			task, err := g.readDelegation(id)
			if err != nil {
				continue
			}
			if task.State == "delivered" && task.Seal == nil || task.State == "failed" || task.State == "stopped" || task.State == "disposed" {
				claims, err := g.pendingTaskStops(task)
				if err != nil || len(claims) == 0 {
					continue
				}
			}
			if ctx.Err() != nil {
				return
			}
			attempt, cancel := context.WithTimeout(ctx, 12*time.Second)
			_ = g.advanceDelegation(attempt, id)
			cancel()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (g *Gateway) advanceDelegation(ctx context.Context, id string) error {
	if _, busy := g.delegationWork.LoadOrStore(id, true); busy {
		return nil
	}
	defer g.delegationWork.Delete(id)
	task, err := g.readDelegation(id)
	if err != nil {
		return err
	}
	state, reason := task.State, task.Reason
	err = g.driveDelegation(ctx, &task)
	if err != nil {
		task.Reason = err.Error()
	}
	if task.State != state || task.Reason != reason {
		if saveErr := g.saveDelegation(task); saveErr != nil {
			return saveErr
		}
	}
	return err
}

func (g *Gateway) driveDelegation(ctx context.Context, t *api.AgentDelegation) error {
	claims, err := g.pendingTaskStops(*t)
	if err != nil {
		return err
	}
	uncertain := false
	for _, claim := range claims {
		if !claim.Confirmed {
			r, e := g.currentReviewInput(ctx, claim.ID, false)
			if e != nil {
				uncertain = true
				continue
			}
			switch r.State {
			case "applied":
			case "refused", "conflict", "invalid":
				t.ProcessedStops = append(t.ProcessedStops, claim.ID)
				if err := g.saveDelegation(*t); err != nil {
					return err
				}
				continue
			default:
				uncertain = true
				continue
			}
		}
		if t.Assignment != nil && t.InputAttempted {
			// A native assignment has no targeted stop. Its child keeps running.
			t.ProcessedStops, t.Reason = append(t.ProcessedStops, claim.ID), "assignment stop unsupported; the child continues"
			if err := g.saveDelegation(*t); err != nil {
				return err
			}
			continue
		}
		t.StopID = claim.ID
		if err := g.saveDelegation(*t); err != nil {
			return err
		}
		detail := "parent stopped before task input"
		if t.InputAttempted || t.Input != nil {
			if err := g.peers.Review(ctx, t.Machine, http.MethodPut, api.AgentDelegationsPath+t.ID+"/interrupt", map[string]string{"source": g.machine.String()}, &detail); err != nil {
				return fmt.Errorf("child stop unconfirmed: %w", err)
			}
			if detail != "ended" && detail != "stopped" {
				return review.ErrStale
			}
		}
		t.ProcessedStops = append(t.ProcessedStops, claim.ID)
		t.StoppedAt, t.Reason = claim.ID, detail
		if t.State != "delivered" {
			t.State = "stopped"
		}
		return g.saveDelegation(*t)
	}
	if uncertain {
		return errors.New("parent stop unconfirmed")
	}
	if t.State == "delivered" && t.Seal == nil || t.State == "failed" || t.State == "stopped" || t.State == "disposed" {
		return nil
	}
	m, err := machine.Parse(t.Machine)
	if err != nil {
		return err
	}
	if t.State == "starting" && t.Assignment != nil {
		return g.startDelegatedAssignment(ctx, t, m)
	}
	if t.State == "starting" {
		label, _ := group.ParseDraft(t.Group)
		result := g.peers.Execute(ctx, fleetclient.Request{Operation: "start", ID: t.ID, Interface: api.LaunchManaged, Kind: fleetclient.LaunchAgent, MachineID: m, Parent: &t.Parent.Session, Profile: t.Profile, CWD: t.LaunchCWD, ExpectedAccount: t.ExpectedAccount, AdditionalDirectories: t.AdditionalDirectories, TrustAdditionalDirs: t.TrustAdditionalDirs, Scratch: t.Scratch, Name: t.Name, Group: label, Model: t.Model, Effort: t.Effort, NewWorktree: t.NewWorktree, DelegatedWorktree: t.Worktree, DelegationModes: &t.Modes})
		if !result.OK {
			return result.Error
		}
		birth := result.Value.(fleetclient.ManagedLaunch)
		if birth.State == "refused" {
			t.State, t.Reason, t.Notice = "returning", birth.Reason, fmt.Sprintf("Delegated task %s failed to start: %s", t.ID, birth.Reason)
			return nil
		}
		if birth.Target == nil || birth.AdmissionFailure != nil || birth.State != "created" && birth.State != "reattached" {
			return errors.New("child launch unconfirmed")
		}
		t.Child, t.State, t.Reason = birth.Target, "sending", ""
		if err := g.saveDelegation(*t); err != nil {
			return err
		}
	}
	if t.State == "sending" {
		var page fleetclient.ManagedView
		err := g.peers.Review(ctx, t.Machine, http.MethodPost, "/v1/review-pages", api.ReviewPageRequest{Kind: "conversation", Target: *t.Child, Latest: true}, &page)
		if err != nil {
			return err
		}
		if page.Target == nil || page.Target.Thread != t.ID || page.Target.Session.Machine != t.Machine || page.Target.Profile != t.Profile {
			return review.ErrStale
		}
		ref := fleetclient.Reference{Machine: t.Machine, ConversationID: t.Child.ConversationID, TmuxID: t.Child.TmuxID, IdentityToken: t.Child.IdentityToken, PaneID: t.Child.PaneID}
		expected := api.ReviewConversation{Provider: page.Target.Foreground.Provider, Account: page.Target.Account, Thread: t.ID}
		if !t.InputAttempted {
			t.InputAttempted = true
			if err := g.saveDelegation(*t); err != nil {
				return err
			}
		}
		result := g.peers.Execute(ctx, fleetclient.Request{Operation: "send", ID: t.InputID, Ref: ref, Conversation: &expected, Text: t.Prompt, Mode: "queue", WantResult: true})
		var receipt api.ReviewReceipt
		if result.OK {
			receipt = result.Value.(api.ReviewReceipt)
		} else if e := g.peers.Review(ctx, t.Machine, http.MethodGet, "/v1/review-input/"+t.InputID, nil, &receipt); e != nil {
			var lookup *fleetclient.Failure
			if result.Error.Dispatch == "not_sent" && errors.As(e, &lookup) && lookup.Code == "ReviewNotFound" {
				// A legacy task or an older destination can refuse this exact prompt.
				// Once the input is confirmed absent, retries cannot change that.
				switch result.Error.Code {
				case "invalid_input", "input_limit", "RequestTooLarge", "InvalidRequest":
					t.State, t.Reason = "returning", result.Error.Code
					t.Notice = fmt.Sprintf("Delegated task %s could not send its prompt (%s).", t.ID, t.Reason)
					return nil
				}
			}
			return result.Error
		}
		if receipt.Target != *page.Target || receipt.ActionID != t.InputID {
			return review.ErrStale
		}
		t.Input, t.State, t.Reason = &receipt, "running", ""
		return nil
	}
	if t.State == "running" && t.Assignment == nil {
		var r api.ReviewReceipt
		if e := g.peers.Review(ctx, t.Machine, http.MethodGet, "/v1/review-input/"+t.InputID, nil, &r); e == nil && r.ActionID == t.InputID && r.Target.Thread == t.ID {
			switch r.State {
			case "refused", "conflict", "invalid", "failed", "interrupted":
				t.State, t.Notice = "returning", fmt.Sprintf("Delegated task %s %s. %s", t.ID, r.State, r.Reason)
			}
		}
	}
	if t.State == "running" {
		result := g.peers.Execute(ctx, fleetclient.Request{Operation: "result", ID: t.InputID, MachineID: m})
		if !result.OK {
			switch result.Error.Code {
			case "JobPending":
				return nil
			case "AssignmentRefused", "AssignmentUnresolved":
				t.State, t.Notice = "returning", fmt.Sprintf("Delegated task %s ended without a proven answer (%s). It was not resent.", t.ID, result.Error.Message)
				return nil
			}
			return result.Error
		}
		answer := result.Value.(fleetclient.ManagedResult)
		message := fmt.Sprintf("Delegated task %s %s.\n%s", t.ID, answer.State, answer.Answer)
		if len(message) > api.ReviewTextLimit || t.Assignment != nil && api.TrimPromptText(message) != message {
			// The parent's prompt must preserve the whole answer before an automatic ack.
			message = fmt.Sprintf("Delegated task %s %s. Read the complete result with skid result %s --machine-id %s, then retire it with skid ack %s --machine-id %s.", t.ID, answer.State, t.InputID, t.Machine, t.InputID, t.Machine)
		} else if t.Assignment != nil {
			if t.Seal, err = json.Marshal(answer); err != nil {
				return err
			}
		}
		t.State, t.Notice = "returning", message
	}
	if t.State == "returning" || t.State == "waking" {
		owner, err := g.sessions.CurrentConversation(ctx, t.Parent.Thread)
		if errors.Is(err, sessions.ErrConversationDeleted) {
			t.State, t.Reason = "disposed", "completion delivery ended because the parent conversation was deleted"
			return nil
		}
		if t.State == "returning" && (err != nil || owner.Provider != t.Parent.Foreground.Provider || owner.Account != t.Parent.Account || owner.Profile != t.Parent.Profile) {
			return review.ErrStale
		}
	}
	if t.State == "returning" {
		target, c, err := g.scheduleDestination(ctx, automation.Task{Scope: scheduleScope(t.Parent), ThreadMode: "continue", LaunchID: api.WorkflowID("delegated parent visit", t.ID)})
		if err != nil {
			return err
		}
		if target.Thread != t.Parent.Thread || target.Account != t.Parent.Account || target.Profile != t.Parent.Profile || target.Foreground.Provider != t.Parent.Foreground.Provider {
			return review.ErrStale
		}
		mode := "queue"
		for _, offered := range c.AvailableModes {
			if offered == "direct" {
				mode = "direct"
			}
		}
		t.Wake = &api.ReviewDeliveryRequest{SessionProtocol: api.ManagedSessionProtocol, Session: &target.Session, Target: target, Epoch: c.Epoch, Mode: mode, ObservedRoot: c.CurrentRoot, Scope: "note", Segments: []api.ReviewSegment{{Text: &t.Notice}}}
		t.State, t.Reason = "waking", ""
		if err := g.saveDelegation(*t); err != nil {
			return err
		}
	}
	if t.State == "waking" {
		// A frozen human draft or an executed input already owns this action
		// id. Only a positively absent reservation and receipt can be readdressed.
		if _, e := g.reviews.Delivery(t.Wake.Target.Session.Handle(), t.WakeID); errors.Is(e, review.ErrMissing) {
			if _, e := g.currentReviewInput(ctx, t.WakeID, false); errors.Is(e, review.ErrMissing) {
				sock, e := g.managedActor(ctx, t.Wake.Target)
				var c managedworker.Response
				if e == nil {
					c, e = managedworker.Call(ctx, sock, managedworker.Request{Op: "review-controls"})
				}
				if e != nil || c.Epoch != t.Wake.Epoch || c.CurrentRoot != t.Wake.ObservedRoot {
					t.State, t.Wake = "returning", nil
					return g.saveDelegation(*t)
				}
			}
		}
		receipt, err := g.submitManagedDelivery(ctx, t.Wake.Target.Session.Handle(), t.WakeID, "delegated child", *t.Wake)
		if err != nil {
			return err
		}
		if receipt.State != "accepted" && receipt.State != "steered" && receipt.State != "queued" {
			return errors.New("parent completion delivery unconfirmed")
		}
		t.State, t.Reason = "delivered", ""
		if err := g.saveDelegation(*t); err != nil {
			return err
		}
	}
	if t.State == "delivered" && t.Seal != nil {
		// The parent's delivered wake holds the exact answer. Retire the child's
		// seal with the same bytes; a repeat after a lost answer observes it.
		result := g.peers.Execute(ctx, fleetclient.Request{Operation: "ack", ID: t.InputID, MachineID: m, Text: string(t.Seal)})
		if !result.OK {
			return result.Error
		}
		t.Seal, t.Reason = nil, ""
		return g.saveDelegation(*t)
	}
	return nil
}

func (g *Gateway) stopPath(parent api.ReviewTarget, root string) string {
	return filepath.Join(g.stateDir, "agent-delegation-stops", api.WorkflowID("parent stop", parent.Thread+"/"+parent.Profile+"/"+parent.Account+"/"+root))
}

func (g *Gateway) bindParentStop(ctx context.Context, socket string, in api.ReviewInput, id string) error {
	read, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	c, err := managedworker.Call(read, socket, managedworker.Request{Op: "review-controls"})
	if err != nil {
		return err
	}
	if c.Epoch != in.Epoch || c.Thread != in.Target.Thread || c.CurrentRoot != in.Action.TargetID {
		return nil
	}
	g.delegationMu.Lock()
	defer g.delegationMu.Unlock()
	if err := privatefile.WriteFile(filepath.Join(g.stopPath(in.Target, c.CurrentRoot), id), []byte(id)); err != nil {
		return err
	}
	return g.stopChildTasks(in.Target, delegationStopClaim{ID: id})
}

type delegationStopClaim struct {
	ID        string `json:"id"`
	Confirmed bool   `json:"confirmed,omitempty"`
}

func (g *Gateway) pendingTaskStops(t api.AgentDelegation) ([]delegationStopClaim, error) {
	dir := filepath.Join(g.stateDir, "agent-delegation-stops", "task-"+t.ID)
	rows, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var claims []delegationStopClaim
	for _, row := range rows {
		if !api.ValidUUID(row.Name()) || slices.Contains(t.ProcessedStops, row.Name()) {
			continue
		}
		raw, err := privatefile.Read(filepath.Join(dir, row.Name()), 512)
		var claim delegationStopClaim
		if err != nil {
			return nil, err
		}
		if json.Unmarshal(raw, &claim) != nil || claim.ID != row.Name() {
			return nil, review.ErrStale
		}
		claims = append(claims, claim)
	}
	return claims, nil
}

// Grouping and side-chat edges never enter this ledger. Include tasks from
// earlier parent runs and completed children that may own active descendants.
func (g *Gateway) stopChildTasks(parent api.ReviewTarget, claim delegationStopClaim) error {
	entries, err := os.ReadDir(filepath.Dir(g.taskPath("")))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(claim)
	for _, entry := range entries {
		id := strings.TrimSuffix(entry.Name(), ".json")
		if !api.ValidUUID(id) {
			continue
		}
		t, err := g.readDelegation(id)
		if errors.Is(err, errDelegationCheckout) {
			continue
		}
		if err != nil {
			return err
		}
		if t.Parent.Thread == parent.Thread && t.Parent.Account == parent.Account && t.Parent.Profile == parent.Profile && t.Parent.Foreground.Provider == parent.Foreground.Provider {
			if err := privatefile.WriteFile(filepath.Join(g.stateDir, "agent-delegation-stops", "task-"+id, claim.ID), raw); err != nil {
				return err
			}
		}
	}
	return nil
}

func (g *Gateway) interruptDelegatedInput(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !api.ValidUUID(id) {
		reviewError(w, review.ErrInvalid)
		return
	}
	in, ok := decodeJSON[struct {
		Source string `json:"source"`
	}](w, r)
	if !ok {
		return
	}
	if _, err := machine.Parse(in.Source); err != nil {
		reviewError(w, review.ErrInvalid)
		return
	}
	member, authErr := g.fleet.Authenticate(r)
	if authErr != nil || member.Kind != "computer" || member.Machine != in.Source {
		writeError(w, errorUnauthenticated)
		return
	}
	var task api.AgentDelegation
	err := g.peers.Review(r.Context(), in.Source, http.MethodGet, api.AgentDelegationsPath+id, nil, &task)
	if err != nil || task.ID != id || !recordedDelegationCheckout(task) || !api.ValidUUID(task.StopID) || task.Machine != g.machine.String() || task.InputID != api.WorkflowID("delegated input", id) || task.Parent.Session.Machine != in.Source {
		reviewError(w, review.ErrStale)
		return
	}
	// Bind the issuer to the locally recorded birth as well as its peer signature.
	data, err := privatefile.Read(filepath.Join(managedworker.ResultDirectory(g.stateDir), "delegation-"+id+".json"), 4096)
	var birth struct{ Parent api.SessionRef }
	if err != nil || json.Unmarshal(data, &birth) != nil || birth.Parent != task.Parent.Session {
		reviewError(w, review.ErrStale)
		return
	}
	input, err := g.currentReviewInput(r.Context(), task.InputID, false)
	if err != nil || input.Target.Thread != id {
		reviewError(w, review.ErrStale)
		return
	}
	g.delegationMu.Lock()
	err = g.stopChildTasks(input.Target, delegationStopClaim{ID: task.StopID, Confirmed: true})
	g.delegationMu.Unlock()
	if err != nil {
		reviewError(w, err)
		return
	}
	state, err := g.stopOwnedChild(r.Context(), task, input)
	reviewResult(w, state, err)
}

type delegatedChildStop struct {
	Original bool             `json:"original,omitempty"`
	Action   *api.ReviewInput `json:"action,omitempty"`
}

// Freeze the child selection before touching the worker. A retry of a lost
// stop answer must never advance to a later turn in the same delegated thread.
func (g *Gateway) stopOwnedChild(ctx context.Context, t api.AgentDelegation, r api.ReviewReceipt) (string, error) {
	key := api.WorkflowID("delegated child stop", t.ID+"/"+t.StopID)
	path := filepath.Join(g.stateDir, "agent-delegation-interrupts", key+".json")
	var plan delegatedChildStop
	raw, err := privatefile.Read(path, 8192)
	if errors.Is(err, os.ErrNotExist) {
		_, resultErr := g.reviews.InputResult(r, 0)
		if errors.Is(resultErr, review.ErrResultPending) && r.State != "interrupted" && r.State != "failed" && r.State != "refused" && r.State != "invalid" && r.State != "conflict" {
			plan.Original = true
		} else if resultErr != nil && !errors.Is(resultErr, review.ErrResultAcknowledged) && !errors.Is(resultErr, review.ErrResultPending) {
			return "", resultErr
		} else {
			owner, e := g.sessions.CurrentConversation(ctx, t.ID)
			if e != nil || owner.Provider != r.Target.Foreground.Provider || owner.Account != r.Target.Account || owner.Profile != r.Target.Profile {
				return "", review.ErrStale
			}
			scope := scheduleScope(r.Target)
			scope.CWD = owner.CWD
			pane := scope.Terminal
			if selected, ok := g.sessions.RecordedConversationPane(api.AgentConversation{Provider: owner.Provider, Account: owner.Account, Thread: t.ID}); ok {
				pane = selected
			}
			target, c, e := g.scheduledTarget(ctx, pane, scope)
			if e != nil {
				return "", e
			}
			if c.CurrentRoot != "" {
				if !slices.ContainsFunc(c.AvailableActions, func(a api.ReviewAvailableAction) bool {
					return a.Operation == "work.stop" && a.Target == c.CurrentRoot && a.Reason == ""
				}) {
					return "", errors.New("owned child follow-up stop unavailable")
				}
				plan.Action = &api.ReviewInput{SessionProtocol: api.ManagedSessionProtocol, Epoch: c.Epoch, Target: target, Action: &api.ReviewAction{Operation: "work.stop", TargetID: c.CurrentRoot}}
			}
		}
		g.delegationMu.Lock()
		stored, e := privatefile.Read(path, 8192)
		if errors.Is(e, os.ErrNotExist) {
			stored, e = json.Marshal(plan)
			if e == nil {
				e = privatefile.WriteFile(path, stored)
			}
		}
		g.delegationMu.Unlock()
		raw, err = stored, e
	}
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(raw, &plan); err != nil {
		return "", err
	}
	if plan.Original {
		return g.interruptWorkflowAgent(ctx, stepTurn{ThreadID: t.ID, TurnID: t.InputID})
	}
	if plan.Action == nil {
		return "ended", nil
	}
	receipt, err := g.submitReviewInput(ctx, key, *plan.Action)
	if err != nil {
		return "", err
	}
	if receipt.State != "applied" {
		return "", errors.New("the owned follow-up stop was not confirmed")
	}
	return "stopped", nil
}

// An agy task is one native assignment: its brief is the task prompt, its grant
// the parent's recorded modes, and its input id the task's own input id.
func (g *Gateway) startDelegatedAssignment(ctx context.Context, t *api.AgentDelegation, m machine.Handle) error {
	observe := t.InputAttempted
	if !observe {
		t.InputAttempted = true
		if err := g.saveDelegation(*t); err != nil {
			return err
		}
	}
	a := &api.NativeAssignment{InputID: t.InputID, Brief: t.Prompt, Grant: t.Modes, OwnConversationTaskControl: t.Assignment.OwnConversationTaskControl,
		Files: t.Assignment.Files, Billing: t.Assignment.Billing, Parent: &api.AssignmentTask{Session: t.Parent.Session, Task: t.ID}}
	result := g.peers.Execute(ctx, fleetclient.Request{Operation: "start", ID: api.AssignmentLaunchID(t.InputID), Interface: api.LaunchNative, Kind: fleetclient.LaunchAgent, MachineID: m, Profile: t.Profile, CWD: t.LaunchCWD, Model: t.Model, Effort: t.Effort, ExpectedAccount: t.ExpectedAccount, Assignment: a, Observe: observe})
	if !result.OK {
		if observe && result.Error.Code == "AgentLaunchNotFound" {
			t.State, t.Reason, t.Notice = "returning", "native_claim_unobserved", fmt.Sprintf("Delegated task %s launch was not observed. It was not resent.", t.ID)
			return nil
		}
		return result.Error
	}
	birth := result.Value.(fleetclient.ManagedLaunch)
	switch {
	case birth.State == "refused":
		t.State, t.Reason, t.Notice = "returning", birth.Reason, fmt.Sprintf("Delegated task %s failed to start: %s", t.ID, birth.Reason)
	case birth.State == "unknown":
		t.State, t.Notice = "returning", fmt.Sprintf("Delegated task %s launch is unconfirmed. It was not resent.", t.ID)
	case birth.State == "created" && birth.Target != nil:
		t.Child, t.State, t.Reason = birth.Target, "running", ""
	default:
		return errors.New("child launch unconfirmed")
	}
	return nil
}
