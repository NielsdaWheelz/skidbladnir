package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/automation"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

const runPrefix = "host-workflow/"
const definitionPrefix = "workflow-file/"

type workflowFile struct {
	Name      string   `json:"name"`
	Workflows []string `json:"workflows"`
	Source    string   `json:"source"`
	Problems  []struct {
		Message string `json:"message"`
	} `json:"problems"`
}
type workflowRun struct {
	RunID    string          `json:"runId"`
	Workflow string          `json:"workflow"`
	Title    string          `json:"title"`
	Status   string          `json:"status"`
	Detail   string          `json:"detail"`
	Result   json.RawMessage `json:"result"`
}
type workflowStep struct {
	Name, Kind, Status, Detail, ThreadID, EnvironmentID, Said string
	Attempts                                                  int
	Result                                                    json.RawMessage
}

func workflowText(data json.RawMessage) string {
	if len(data) == 0 || string(data) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(data, &s) == nil {
		return s
	}
	return string(data)
}

// The workflow dashboard is local to this machine. A read starts at the same
// live pane, account, app thread and epoch as every other selected work page.
func (g *Gateway) inspectWorkflow(ctx context.Context, socket string, in api.ReviewPageRequest) (managedworker.View, error) {
	var v managedworker.View
	if !in.Latest || in.Detail != nil || in.Seek != nil || in.Conversation == nil || !api.ValidReviewWorkID(in.WorkID) {
		return v, managedworker.ErrReviewWorkUnavailable
	}
	c, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "review-controls"})
	if err != nil {
		return v, err
	}
	if c.SessionProtocol != api.ManagedSessionProtocol || c.Thread != in.Conversation.Thread {
		return v, managedworker.ErrReviewThreadChanged
	}
	if !api.ValidUUID(c.Epoch) || in.Epoch != "" && in.Epoch != c.Epoch {
		return v, managedworker.ErrReviewViewStale
	}
	id := in.WorkID
	selected := api.ReviewWorkInspection{ID: id, RunID: id}
	if file, ok := strings.CutPrefix(id, definitionPrefix); ok {
		if !filepath.IsLocal(file) || filepath.Base(file) != file {
			return v, managedworker.ErrReviewWorkUnavailable
		}
		raw, e := g.workflows.Call(ctx, "definition", map[string]string{"file": file})
		var f workflowFile
		if e != nil || json.Unmarshal(raw, &f) != nil || f.Name != file {
			return v, managedworker.ErrReviewWorkUnavailable
		}
		selected.Kind, selected.Script = "workflow-definition", f.Source
		selected.Work = []api.ReviewInspectedWork{{ReviewWork: api.ReviewWork{ID: id, Kind: selected.Kind, Label: f.Name, State: "loaded"}, NativeID: f.Name, Detail: strings.Join(f.Workflows, ", ")}}
		if len(f.Problems) > 0 {
			selected.Work[0].State = "invalid"
		}
		for _, problem := range f.Problems {
			selected.Logs = append(selected.Logs, problem.Message)
		}
	} else {
		run, member, hasMember := strings.Cut(strings.TrimPrefix(id, runPrefix), "/")
		runID := runPrefix + run
		if run == "" || hasMember && !(strings.HasPrefix(member, "step/") || strings.HasPrefix(member, "question/")) {
			return v, managedworker.ErrReviewWorkUnavailable
		}
		raw, e := g.workflows.Call(ctx, "get", map[string]string{"run": run})
		var data struct {
			Run        workflowRun
			Steps      []workflowStep
			References []json.RawMessage
		}
		if e != nil || json.Unmarshal(raw, &data) != nil || data.Run.RunID != run {
			return v, managedworker.ErrReviewWorkUnavailable
		}
		selected.RunID = runID
		selected.Kind, selected.Result = "workflow", workflowText(data.Run.Result)
		selected.Work = []api.ReviewInspectedWork{{ReviewWork: api.ReviewWork{ID: runID, Kind: "workflow", Label: data.Run.Title, State: data.Run.Status}, NativeID: run, Detail: data.Run.Detail}}
		for _, item := range data.Steps {
			detail := fmt.Sprintf("%s · %d attempts", item.Kind, item.Attempts)
			if item.Detail != "" {
				detail += "\n" + item.Detail
			}
			if item.ThreadID != "" {
				detail += "\nthread " + item.ThreadID
			}
			if item.EnvironmentID != "" {
				detail += "\nenvironment " + item.EnvironmentID
			}
			output := workflowText(item.Result)
			if item.Said != "" {
				if output != "" {
					output += "\n"
				}
				output += item.Said
			}
			selected.Work = append(selected.Work, api.ReviewInspectedWork{ReviewWork: api.ReviewWork{ID: workflowMember(run, "step", item.Name), ParentID: runID, Kind: "step", Label: item.Name, State: item.Status}, NativeID: item.Name, Detail: detail, Output: output})
		}
		if len(data.References) > 0 {
			detail := &selected.Work[0].Detail
			for _, ref := range data.References {
				*detail += "\nreference " + workflowText(ref)
			}
		}
		if hasMember {
			if strings.HasPrefix(member, "question/") {
				raw, e := g.workflows.Snapshot(ctx)
				var snapshot workflowSnapshot
				if e != nil || json.Unmarshal(raw, &snapshot) != nil {
					return v, managedworker.ErrReviewWorkUnavailable
				}
				for _, q := range snapshot.Questions {
					if q.RunID == run && q.id() == id {
						var req struct{ Title string }
						if json.Unmarshal(q.Request, &req) != nil {
							return v, managedworker.ErrReviewWorkUnavailable
						}
						selected.Work = append(selected.Work, api.ReviewInspectedWork{ReviewWork: api.ReviewWork{ID: id, Kind: "question", ParentID: runID, State: "waiting", Label: req.Title}, NativeID: q.Name, Detail: string(q.Request)})
					}
				}
			}
			memberAt := slices.IndexFunc(selected.Work, func(w api.ReviewInspectedWork) bool { return w.ID == id })
			if memberAt < 0 {
				return v, managedworker.ErrReviewWorkUnavailable
			}
			row := selected.Work[memberAt]
			selected = api.ReviewWorkInspection{ID: id, RunID: runID, Kind: row.Kind, Work: []api.ReviewInspectedWork{row}}
		}
	}
	if !selected.Matches(id) {
		return v, managedworker.ErrReviewWorkUnavailable
	}
	return managedworker.View{Thread: c.Thread, Epoch: c.Epoch, WorkID: id, WorkInspection: &selected, Blocks: []api.ReviewBlock{}}, nil
}

type workflowQuestion struct {
	RunID   string          `json:"runId"`
	Name    string          `json:"name"`
	Token   string          `json:"token"`
	Request json.RawMessage `json:"request"`
}

func (q workflowQuestion) id() string {
	return fmt.Sprintf("%s%s/question/%x", runPrefix, q.RunID, sha256.Sum256([]byte(q.Token)))
}

type workflowSnapshot struct {
	Files     []workflowFile     `json:"files"`
	Runs      []workflowRun      `json:"runs"`
	Questions []workflowQuestion `json:"questions"`
}

func workflowOperation(op string) bool {
	switch op {
	case "workflows.enable", "workflows.disable", "workflows.defaults", "workflows.save", "workflows.remove", "workflows.start", "workflows.answer", "workflows.resume", "workflows.cancel":
		return true
	}
	return false
}
func workflowOffer(op, id, label string, fields ...api.ReviewActionField) api.ReviewAvailableAction {
	return api.ReviewAvailableAction{Operation: "workflows." + op, Target: id, Label: label, Scope: "workflows", Forms: []api.ReviewActionForm{{Fields: fields}}}
}

type workflowMenu struct {
	work      []api.ReviewWork
	actions   []api.ReviewAvailableAction
	questions map[string]workflowQuestion
}

func workflowMember(run, kind, name string) string {
	base := runPrefix + run + "/" + kind + "/"
	id := base + url.PathEscape(name)
	if api.ValidReviewWorkID(id) {
		return id
	}
	return fmt.Sprintf("%ssha256/%x", base, sha256.Sum256([]byte(name)))
}

func (g *Gateway) workflowOffers(ctx context.Context, target api.ReviewTarget) workflowMenu {
	cfg, err := g.workflows.Settings()
	if err != nil || !cfg.Enabled {
		a := workflowOffer("enable", target.Thread, "Enable workflows on this machine")
		if err != nil {
			a.Reason = "workflow settings could not be read"
		} else if !g.workflows.Installed() {
			a.Reason = "the installed release lacks its workflow engine"
		}
		if a.Reason != "" {
			return workflowMenu{actions: []api.ReviewAvailableAction{a}}
		}
		return workflowMenu{actions: []api.ReviewAvailableAction{a}}
	}
	actions := []api.ReviewAvailableAction{workflowOffer("disable", target.Thread, "Pause workflows on this machine")}
	raw, err := g.workflows.Snapshot(ctx)
	var state workflowSnapshot
	if err != nil || json.Unmarshal(raw, &state) != nil {
		actions[0].Label = "Pause workflows to repair definitions in " + g.workflows.DefinitionsDir()
		return workflowMenu{actions: actions}
	}
	text := func(key, label string) api.ReviewActionField {
		return api.ReviewActionField{Key: key, Label: label, Kind: "text", Required: true}
	}
	actions = append(actions, workflowOffer("defaults", target.Thread, "Use this session's provider and model for new workflow threads in this folder"))
	actions = append(actions, workflowOffer("save", target.Thread, "Save a TypeScript workflow", text("file", "Definition filename (.ts)"), text("source", "Trusted TypeScript source")))
	var work []api.ReviewWork
	for _, f := range state.Files {
		fid := definitionPrefix + f.Name
		state := "loaded"
		if len(f.Problems) > 0 {
			state = "invalid"
		}
		work = append(work, api.ReviewWork{ID: fid, Kind: "workflow-definition", Label: f.Name, State: state})
		actions = append(actions, workflowOffer("remove", fid, "Remove definition"))
		if len(f.Workflows) > 0 {
			actions = append(actions, workflowOffer("start", fid, "Run a workflow",
				api.ReviewActionField{Key: "workflow", Label: "Workflow and version", Kind: "choice", Choices: f.Workflows, Required: true},
				api.ReviewActionField{Key: "input", Label: "Workflow input", Kind: "json"}))
		}
	}
	for _, run := range state.Runs {
		id := runPrefix + run.RunID
		work = append(work, api.ReviewWork{ID: id, Kind: "workflow", Label: run.Title, State: run.Status})
		switch run.Status {
		case "paused":
			actions = append(actions, workflowOffer("resume", id, "Retry paused workflow"))
			fallthrough
		case "running", "waiting":
			actions = append(actions, workflowOffer("cancel", id, "Cancel workflow"))
		}
	}
	questions := map[string]workflowQuestion{}
	for _, q := range state.Questions {
		var prompt struct {
			Title   string
			Choices []string
		}
		if json.Unmarshal(q.Request, &prompt) != nil || len(prompt.Choices) == 0 {
			continue
		}
		if q.Token == "" {
			continue
		}
		id := q.id()
		questions[id] = q
		work = append(work, api.ReviewWork{ID: id, Kind: "question", ParentID: runPrefix + q.RunID, State: "waiting", Label: prompt.Title})
		a := workflowOffer("answer", id, prompt.Title,
			api.ReviewActionField{Key: "choice", Label: "Answer", Kind: "choice", Choices: prompt.Choices, Required: true},
			api.ReviewActionField{Key: "reason", Label: "Reason", Kind: "text"})
		a.Current = string(q.Request)
		actions = append(actions, a)
	}
	return workflowMenu{work: work, actions: actions, questions: questions}
}

func (g *Gateway) applyWorkflow(ctx context.Context, socket string, input api.ReviewInput, r api.ReviewReceipt) (api.ReviewReceipt, error) {
	action := input.Action
	status, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "review-controls"})
	if err != nil || status.Thread != input.Target.Thread || status.Epoch != input.Epoch || status.SessionProtocol != api.ManagedSessionProtocol || !filepath.IsAbs(status.Workspace) {
		r.State, r.Reason = "conflict", "the workflow control destination changed"
		return g.reviews.FinishInput(r)
	}
	scope := scheduleScope(input.Target)
	scope.CWD, scope.Model, scope.Effort = status.Workspace, status.Model, status.Effort
	menu := g.workflowOffers(ctx, input.Target)
	var offer api.ReviewAvailableAction
	for _, a := range menu.actions {
		if a.Operation == action.Operation && a.Target == action.TargetID && a.Reason == "" {
			offer = a
			break
		}
	}
	if offer.Operation == "" {
		r.State, r.Reason = "refused", "workflow action is unavailable"
		return g.reviews.FinishInput(r)
	}
	id := action.TargetID
	op := strings.TrimPrefix(action.Operation, "workflows.")
	args := map[string]any{}
	var raw json.RawMessage
	var fname, src string
	invalid := func() (api.ReviewReceipt, error) {
		r.State, r.Reason = "invalid", "invalid workflow arguments"
		return g.reviews.FinishInput(r)
	}
	switch op {
	case "enable", "disable", "defaults":
		if len(action.Arguments) != 0 {
			return invalid()
		}

	case "save":
		if len(action.Arguments) != 2 || json.Unmarshal(action.Arguments["file"], &fname) != nil || json.Unmarshal(action.Arguments["source"], &src) != nil || src == "" || len(src) > api.ReviewTextLimit || !filepath.IsLocal(fname) || filepath.Base(fname) != fname {
			return invalid()
		}
		args = map[string]any{"file": fname, "source": src}
	case "remove":
		if len(action.Arguments) != 0 {
			return invalid()
		}
		args["file"] = strings.TrimPrefix(id, definitionPrefix)
	case "start":
		var tag string
		if len(action.Arguments) > 2 || len(action.Arguments) == 2 && action.Arguments["input"] == nil ||
			json.Unmarshal(action.Arguments["workflow"], &tag) != nil || !slices.Contains(offer.Forms[0].Fields[0].Choices, tag) {
			return invalid()
		}
		at := strings.LastIndexByte(tag, '@')
		if at < 1 {
			return invalid()
		}
		version, e := strconv.Atoi(tag[at+1:])
		if e != nil || version < 1 {
			return invalid()
		}
		args["workflow"], args["version"], args["action"] = tag[:at], version, r.ActionID
		if v, ok := action.Arguments["input"]; ok {
			args["input"] = v
		}
	case "answer":
		var choice string
		if len(action.Arguments) > 2 || len(action.Arguments) == 2 && action.Arguments["reason"] == nil ||
			json.Unmarshal(action.Arguments["choice"], &choice) != nil || !slices.Contains(offer.Forms[0].Fields[0].Choices, choice) {
			return invalid()
		}
		value := map[string]string{"choice": choice}
		if reason, ok := action.Arguments["reason"]; ok {
			var why string
			if json.Unmarshal(reason, &why) != nil || string(reason) == "null" {
				return invalid()
			}
			value["reason"] = why
		}
		run, _, _ := strings.Cut(strings.TrimPrefix(id, runPrefix), "/question/")
		question, known := menu.questions[id]
		if !known {
			return invalid()
		}
		args = map[string]any{"run": run, "question": question.Name, "token": question.Token, "value": value, "action": r.ActionID}
	case "resume", "cancel":
		if len(action.Arguments) != 0 {
			return invalid()
		}
		args["run"], args["action"] = strings.TrimPrefix(id, runPrefix), r.ActionID
	default:
		return invalid()
	}
	effect := automation.Receipt{Digest: r.Digest, Operation: op, Target: id, State: "unknown", Reason: "workflow outcome unconfirmed"}
	if err = g.schedules.Record(r.ActionID, effect); err != nil {
		return r, err
	}
	if op == "defaults" {
		err = g.workflows.SetProjectDefaults(scope)
	} else if op == "enable" || op == "disable" {
		err = g.workflows.Enable(ctx, op == "enable", scope)
	} else {
		raw, err = g.workflows.Call(ctx, op, args)
	}
	if err != nil {
		r.State, r.Reason = "unknown", "workflow outcome unconfirmed. refresh its state."
		if errors.Is(err, automation.ErrWorkflowsOff) {
			r.State, r.Reason = "refused", err.Error()
		} else if errors.Is(err, automation.ErrWorkflowRejected) {
			r.State, r.Reason = "failed", err.Error()
		}
		return g.reviews.FinishInput(r)
	}
	if op == "save" || op == "remove" {
		var saved struct {
			Changed  bool
			Problems []struct{ Message string }
		}
		if json.Unmarshal(raw, &saved) != nil {
			return r, review.ErrDeliveryUnknown
		}
		if len(saved.Problems) > 0 {
			r.State, r.Reason = "failed", saved.Problems[0].Message
			if len(r.Reason) > 240 {
				r.Reason = "definition rejected. inspect its reported problems."
			}
			return g.reviews.FinishInput(r)
		}
		if op == "save" {
			id = definitionPrefix + fname
		}
	}
	if op == "start" {
		var result struct{ RunID string }
		if json.Unmarshal(raw, &result) != nil || result.RunID == "" {
			return r, review.ErrDeliveryUnknown
		}
		id = runPrefix + result.RunID
	}
	r.State, r.NativeID = "applied", id
	effect.NativeID, effect.State, effect.Reason = id, "applied", ""
	if err = g.schedules.Record(r.ActionID, effect); err != nil {
		return r, errors.Join(review.ErrDeliveryUnknown, err)
	}
	return g.reviews.FinishInput(r)
}
