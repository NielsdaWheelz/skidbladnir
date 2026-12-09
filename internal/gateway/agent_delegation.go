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
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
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
var errRetiredManagedTask = fmt.Errorf("%w: task predates managed orchestration", review.ErrStale)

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
	if err == nil && task.TaskRef == nil && task.Assignment == nil {
		return task, errRetiredManagedTask
	}
	if err == nil && task.TaskRef != nil && api.ValidUUID(task.Parent.Thread) {
		if _, e := os.Stat(g.taskDeletedPath(task.Parent.Thread)); e == nil && task.State != "disposed" {
			task.State, task.Reason = "disposed", "return_destination_disposed"
			task.ReleasePending = task.FirstInput != nil && (task.TaskOutcome == nil || task.ReleasePending)
		} else if e != nil && !errors.Is(e, os.ErrNotExist) {
			err = e
		}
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
		if errors.Is(e, errDelegationCheckout) || errors.Is(e, errRetiredManagedTask) {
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
		if err == nil && task.TaskRef != nil && !requireOrchestrationProtocol(w, r) {
			return
		}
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
	if in.Assignment == nil && !requireOrchestrationProtocol(w, r) {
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
	task, err := g.admitDelegation(r.Context(), id, in, g.lifecycleOwner(r))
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

func (g *Gateway) admitDelegation(ctx context.Context, id string, in api.AgentDelegationRequest, claimant string) (api.AgentDelegation, error) {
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
		if !reflect.DeepEqual(in, previous) || task.TaskRef != nil && task.TaskClaimant != claimant {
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
	if err := g.delegationRunOpen(ctx, in.Parent, in.Epoch, in.Run); err != nil {
		return task, err
	}
	selected, ok := c.DelegationModes.Select(in.RuntimeMode, in.InteractionMode)
	if !ok {
		return task, review.ErrInvalid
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
	task = api.AgentDelegation{AgentDelegationRequest: in, EnrollmentScope: api.EnrollmentScope(profile.AccountScope), LaunchCWD: cwd, Worktree: c.DelegatedWorktree, ID: id, InputID: api.WorkflowID("delegated input", id), WakeID: api.WorkflowID("delegated return", id), Modes: selected, State: "starting"}
	if in.Assignment == nil {
		subject := api.TaskSubject(g.savedTaskConversation(in.Parent), api.OperationKey{Incarnation: g.lifecycle.Incarnation(), ID: id})
		if !subject.Valid() {
			return task, review.ErrStale
		}
		if claimant == "" {
			return task, review.ErrInvalid
		}
		task.TaskClaimant, task.TaskRef = claimant, &subject
	}
	return task, g.saveDelegation(task)
}

// Called with delegationMu held by both delegated birth and follow-up admission.
func (g *Gateway) delegationRunOpen(ctx context.Context, parent api.ReviewTarget, epoch, run string) error {
	if _, closed := os.Stat(g.taskRunPath(parent, epoch, run)); closed == nil {
		return review.ErrStale
	} else if !errors.Is(closed, os.ErrNotExist) {
		return closed
	}
	pending, e := os.ReadDir(g.stopPath(parent, run))
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	for _, stop := range pending {
		if !api.ValidUUID(stop.Name()) {
			continue
		}
		r, e := g.currentReviewInput(ctx, stop.Name(), false)
		if e != nil || (r.State != "refused" && r.State != "conflict" && r.State != "invalid") {
			return review.ErrStale
		}
	}
	return nil
}

// Only an actual application-task birth can consume the parent's recorded modes.
func (g *Gateway) checkDelegatedBirth(ctx context.Context, id string, in api.AgentLaunchRequest) error {
	if in.Parent == nil || in.NewWorktree && (in.DelegatedWorktree == nil || in.Parent.Machine != g.machine.String()) || in.Conversation != nil || in.ForkFrom != nil || in.ResumeFrom != "" || in.DelegationModes == nil || !in.DelegationModes.Valid() {
		return lifecycle.ErrLaunchCommand
	}
	var task api.AgentDelegation
	if err := g.peers.Review(ctx, in.Parent.Machine, http.MethodGet, api.AgentDelegationsPath+id, nil, &task); err != nil {
		return errors.Join(lifecycle.ErrFamilyPending, err)
	}
	matches := task.State == "starting" && task.ID == id && task.Machine == g.machine.String() && task.Parent.Session == *in.Parent && task.Profile == in.Profile && task.LaunchCWD == in.CWD && task.Modes == *in.DelegationModes && task.ExpectedAccount == in.ExpectedAccount && task.EnrollmentScope == in.EnrollmentScope && task.NewWorktree == in.NewWorktree &&
		reflect.DeepEqual(task.Worktree, in.DelegatedWorktree) && in.WorktreeBaseRef == "" && in.WorktreeRepositories == nil && in.WorktreeBranch == "" && !in.RequireGitProject &&
		task.Scratch == in.Scratch && slices.Equal(task.AdditionalDirectories, in.AdditionalDirectories) && task.TrustAdditionalDirs == in.TrustAdditionalDirs && reflect.DeepEqual(task.Model, in.Model) && reflect.DeepEqual(task.Effort, in.Effort) && valueOf(in.OptionalTmuxName) == task.Name && valueOf(in.Group) == task.Group && in.Objective == nil && !in.SelectedRetained && !in.RestoreArchive
	if !matches {
		return lifecycle.ErrLaunchCommand
	}
	return nil
}

func (g *Gateway) runDelegations(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		g.publishOrchestrationReturns(ctx)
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
			if task.State == "delivered" && task.Seal == nil && !task.ReleasePending || task.State == "failed" || task.State == "stopped" || (task.State == "disposed" || task.State == "return_stopped") && !task.ReleasePending {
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
		if t.InputAttempted {
			// A native assignment has no targeted stop. Its child keeps running.
			t.ProcessedStops, t.Reason = append(t.ProcessedStops, claim.ID), "assignment stop unsupported; the child continues"
			if err := g.saveDelegation(*t); err != nil {
				return err
			}
			continue
		}
		t.ProcessedStops = append(t.ProcessedStops, claim.ID)
		t.StoppedAt, t.Reason = claim.ID, "parent stopped before task input"
		if t.State != "delivered" {
			t.State = "stopped"
		}
		return g.saveDelegation(*t)
	}
	if uncertain {
		return errors.New("parent stop unconfirmed")
	}
	if (t.State == "delivered" || t.State == "disposed" || t.State == "return_stopped") && t.ReleasePending {
		return g.releaseTaskClaims(ctx, t)
	}
	if t.State == "delivered" && t.Seal == nil || t.State == "failed" || t.State == "stopped" || t.State == "disposed" || t.State == "return_stopped" {
		return nil
	}
	m, err := machine.Parse(t.Machine)
	if err != nil {
		return err
	}
	if t.State == "starting" {
		if err := g.startLifecycleDelegation(ctx, t); err != nil {
			return err
		}
	}
	if t.State == "sending" {
		if t.TaskRef == nil || t.Child == nil || t.ChildLive == nil || t.FirstInput == nil {
			return review.ErrStale
		}
		var page fleetclient.ManagedView
		err := g.peers.Review(ctx, t.Machine, http.MethodPost, "/v1/review-pages", api.ReviewPageRequest{Kind: "conversation", Target: *t.Child, Latest: true}, &page)
		if err != nil {
			return err
		}
		if page.Target == nil || page.Target.Thread != t.ID || page.Target.Session.Machine != t.Machine || page.Target.Profile != t.Profile {
			return review.ErrStale
		}
		ref := fleetclient.Reference{Machine: t.Machine, ConversationID: t.Child.ConversationID, TmuxID: t.Child.TmuxID, IdentityToken: t.Child.IdentityToken, PaneID: t.Child.PaneID}
		saved := t.FirstInput.Address()
		binding, managed := t.ChildLive.Binding.(api.ManagedBinding)
		if !managed || binding.Account.Scope() != saved.Conversation.Account || binding.Conversation != saved.Conversation.Thread || !conversationMatches(saved, *page.Target) {
			return review.ErrStale
		}
		if !t.InputAttempted {
			t.InputAttempted = true
			if err := g.saveDelegation(*t); err != nil {
				return err
			}
		}
		orchestration := &api.ReviewOrchestration{Mode: api.OrchestrationIndependent, Key: t.FirstInput.Key()}
		result := g.peers.Execute(ctx, fleetclient.Request{Operation: "send", ID: t.InputID, Ref: ref, Conversation: &saved.Conversation, Text: t.Prompt, Mode: "queue", WantResult: true, Orchestration: orchestration})
		if !result.OK {
			return result.Error
		}
		receipt := result.Value.(api.ReviewReceipt)
		if receipt.Target != *page.Target || receipt.ActionID != t.InputID {
			return review.ErrStale
		}
		t.Input, t.State, t.Reason = &receipt, "running", ""
		t.FirstDigest = receipt.Digest
		return nil
	}
	if t.State == "running" && t.TaskRef != nil {
		return g.adoptDelegatedCompletion(ctx, t)
	}
	if t.State == "running" {
		result := g.peers.Execute(ctx, fleetclient.Request{Operation: "result", ID: t.InputID, MachineID: m, Assignment: nativeDelegationAssignment(t)})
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
		if len(message) > api.ReviewTextLimit || api.TrimPromptText(message) != message {
			// The parent's prompt must preserve the whole answer before an automatic ack.
			message = fmt.Sprintf("Delegated task %s %s. Read with skid result --assignment-id %s --machine-id %s --json, then pass that result to skid ack --assignment-id %s --machine-id %s --stdin.", t.ID, answer.State, t.InputID, t.Machine, t.InputID, t.Machine)
		} else {
			if t.Seal, err = json.Marshal(answer); err != nil {
				return err
			}
		}
		t.State, t.Notice = "returning", message
	}
	if t.TaskRef != nil && t.State == "returning" && t.TaskOutcome == nil {
		out := api.RefusedOutcome(receiptReason(t.Reason, "task_launch_refused"))
		t.TaskOutcome = &out
		setTaskNotice(t)
	}
	if t.TaskRef != nil && t.TaskOutcome != nil && (t.State == "returning" || t.State == "waking") {
		if stopped, err := g.taskWakeStopped(*t); err != nil {
			return err
		} else if stopped {
			t.State, t.Reason = "return_stopped", "return_withdrawn_by_task_stop"
			return g.saveDelegation(*t)
		}
	}
	if t.State == "returning" || t.State == "waking" || t.State == "return_refused" {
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
		target, c, err := g.resumeWorkflow(ctx, api.WorkflowID("delegated parent visit", t.ID), scheduleScope(t.Parent))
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
		if t.TaskRef != nil {
			t.Wake.Mode, t.Wake.ObservedRoot, t.Wake.WantResult = "queue", "", true
			note := api.OrchestrationFinal(*t.TaskRef, t.TaskRef.Address(), *t.TaskOutcome)
			t.Notice = note.Text()
			t.Wake.Orchestration = &api.ReviewOrchestration{Mode: api.OrchestrationIndependent, Key: api.OperationKey{Incarnation: t.TaskRef.Key().Incarnation, ID: t.WakeID}, Notice: &note}
			if t.FirstInput != nil {
				sender := t.FirstInput.Address()
				t.Wake.Orchestration.Origin = &sender
			}
		}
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
				if e != nil || c.Epoch != t.Wake.Epoch || t.Wake.Orchestration == nil && c.CurrentRoot != t.Wake.ObservedRoot {
					t.State, t.Wake = "returning", nil
					return g.saveDelegation(*t)
				}
			}
		}
		if t.TaskRef != nil {
			if err := g.orderTaskWake(t); err != nil {
				return err
			}
			t.Wake.OrchestrationClaimant = t.TaskRef.Address().Enrollment
		}
		if t.TaskRef != nil {
			g.delegationMu.Lock()
			defer g.delegationMu.Unlock()
			if stopped, err := g.taskWakeStopped(*t); err != nil {
				return err
			} else if stopped {
				t.State, t.Reason = "return_stopped", "return_withdrawn_by_task_stop"
				return g.saveDelegation(*t)
			}
			if err := g.checkTaskDestination(ctx, *t.TaskRef); err != nil {
				return err
			}
		}
		wake := *t.Wake
		name := t.Name
		if name == "" {
			name = "delegated child"
		}
		wake.Author = &api.ReviewActor{Kind: "author", Name: name}
		receipt, err := g.submitManagedDelivery(ctx, wake.Target.Session.Handle(), t.WakeID, "", wake)
		if err != nil {
			return err
		}
		if t.TaskRef != nil && (receipt.State == "refused" || receipt.State == "conflict" || receipt.State == "invalid" || receipt.State == "interrupted") {
			t.State, t.Reason = "return_refused", receiptReason(receipt.Reason, "return_refused")
			return g.saveDelegation(*t)
		}
		if receipt.State != "accepted" && receipt.State != "steered" && receipt.State != "queued" {
			return errors.New("parent completion delivery unconfirmed")
		}
		if t.TaskRef != nil && receipt.State == "steered" {
			return review.ErrStale
		}
		t.State, t.Reason = "delivered", ""
		if err := g.saveDelegation(*t); err != nil {
			return err
		}
	}
	if t.State == "delivered" && t.Seal != nil {
		// The parent's delivered wake holds the exact answer. Retire the child's
		// seal with the same bytes; a repeat after a lost answer observes it.
		result := g.peers.Execute(ctx, fleetclient.Request{Operation: "ack", ID: t.InputID, MachineID: m, Assignment: nativeDelegationAssignment(t), Text: string(t.Seal)})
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
	ID string `json:"id"`
}

func (g *Gateway) pendingTaskStops(t api.AgentDelegation) ([]delegationStopClaim, error) {
	if t.Assignment == nil {
		return nil, nil
	}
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

// Native assignments retain the parent stop receipt they were admitted under.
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
		if errors.Is(err, errDelegationCheckout) || errors.Is(err, errRetiredManagedTask) {
			continue
		}
		if err != nil {
			return err
		}
		if t.Assignment != nil && t.Parent.Thread == parent.Thread && t.Parent.Account == parent.Account && t.Parent.Profile == parent.Profile && t.Parent.Foreground.Provider == parent.Foreground.Provider {
			if err := privatefile.WriteFile(filepath.Join(g.stateDir, "agent-delegation-stops", "task-"+id, claim.ID), raw); err != nil {
				return err
			}
		}
	}
	return nil
}
