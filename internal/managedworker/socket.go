// Package managedworker speaks the private, one-request worker socket protocol.
package managedworker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessionselection"
)

type ArchiveSide struct {
	Delegating bool   `json:"delegating,omitempty"`
	Thread     string `json:"thread"`
	Native     string `json:"native"`
	Account    string `json:"account"`
	Blocked    string `json:"blocked,omitempty"`
}

type Request struct {
	ExpectedWorkspace        string                        `json:"expected_workspace,omitempty"`
	OrchestrationTaskReturn  bool                          `json:"orchestration_task_return,omitempty"`
	OrchestrationNotice      bool                          `json:"orchestration_notice,omitempty"`
	OrchestrationStop        bool                          `json:"orchestration_stop,omitempty"`
	OrchestrationProvenance  *api.OrchestrationOrigin      `json:"orchestration_provenance,omitempty"`
	OrchestrationMode        api.OrchestrationDeliveryMode `json:"orchestration_mode,omitempty"`
	Author                   *api.ReviewActor              `json:"author,omitempty"`
	StatusBudgetMS           *int                          `json:"status_budget_ms,omitempty"`
	LinkedFileIndex          *int                          `json:"linked_file_index,omitempty"`
	MessageQuestionID        string                        `json:"message_question,omitempty"`
	MCPAppSource             string                        `json:"mcp_app_source,omitempty"`
	MCPApp                   *api.MCPAppRequest            `json:"mcp_app,omitempty"`
	Figure                   *api.ReviewFigureSelection    `json:"figure,omitempty"`
	VerifiedCheckout         string                        `json:"verified_checkout,omitempty"`
	RawOffset                *int                          `json:"raw_offset,omitempty"`
	PlanOffset               *int                          `json:"plan_offset,omitempty"`
	OutputSchema             json.RawMessage               `json:"output_schema,omitempty"`
	Automatic                string                        `json:"automatic,omitempty"`
	Interactive              bool                          `json:"interactive,omitempty"`
	Lifecycle                *api.AppLifecycleChange       `json:"lifecycle,omitempty"`
	ThreadCandidates         []api.ReviewThreadRef         `json:"candidates,omitempty"`
	Detail                   *api.ReviewItemDetail         `json:"detail,omitempty"`
	ThreadReferences         []api.ReviewThreadReference   `json:"thread_references,omitempty"`
	SourceOffsets            [][2]int                      `json:"source_offsets,omitempty"`
	SourceSegments           []api.ReviewSegment           `json:"source_segments,omitempty"`
	VerifiedThreadReferences []api.ReviewThreadReference   `json:"verified_thread_references,omitempty"`
	WorkID                   string                        `json:"work_id,omitempty"`
	ID                       string                        `json:"id,omitempty"`
	Attachments              []api.ReviewAttachment        `json:"attachments,omitempty"`
	SessionProtocol          string                        `json:"session_protocol,omitempty"`
	Digest                   string                        `json:"digest,omitempty"`
	Query                    *string                       `json:"query,omitempty"`
	Operation                string                        `json:"operation,omitempty"`
	TargetID                 string                        `json:"target_id,omitempty"`
	Arguments                map[string]json.RawMessage    `json:"arguments,omitempty"`
	Home                     string                        `json:"home,omitempty"`
	Scope                    string                        `json:"scope,omitempty"`
	Epoch                    string                        `json:"epoch,omitempty"`
	EditID                   string                        `json:"edit_id,omitempty"`
	Edit                     *EditorEdit                   `json:"edit,omitempty"`
	InteractionID            string                        `json:"interaction_id,omitempty"`
	Answer                   *string                       `json:"answer,omitempty"`
	Note                     string                        `json:"note,omitempty"`
	Latest                   bool                          `json:"latest,omitempty"`
	Delta                    bool                          `json:"delta,omitempty"`
	Account                  string                        `json:"account,omitempty"`
	Seek                     *api.ReviewSeek               `json:"seek,omitempty"`
	Since                    string                        `json:"since,omitempty"`
	SealedInput              *api.ReviewSealedInput        `json:"sealed_input,omitempty"`
	WantResult               bool                          `json:"want_result,omitempty"`
	GoalCommand              bool                          `json:"goal_command,omitempty"`
	CompactCommand           bool                          `json:"compact_command,omitempty"`
	FreshContext             bool                          `json:"fresh_context,omitempty"`
	CompactBeforeSend        string                        `json:"compact_before_send,omitempty"`
	ActionID                 string                        `json:"action_id,omitempty"`
	Thread                   string                        `json:"thread,omitempty"`
	Mode                     string                        `json:"mode,omitempty"`
	ObservedRoot             string                        `json:"observed_root,omitempty"`
	EditorRevision           int64                         `json:"editor_revision,omitempty"`
	Cursor                   string                        `json:"cursor,omitempty"`
	Op                       string                        `json:"op"`
	Brief                    string                        `json:"brief,omitempty"`
}

type ClaudeMemorySource struct {
	Path    string `json:"path"`
	Created bool   `json:"created"`
}

type CloseState string

const (
	ClosePending    CloseState = "pending"
	CloseRefused    CloseState = "refused"
	CloseClosed     CloseState = "closed"
	CloseUnresolved CloseState = "unresolved"
)

type CloseReceipt struct {
	ID     string     `json:"id" required:"true"`
	Thread string     `json:"thread" required:"true"`
	Epoch  string     `json:"epoch" required:"true"`
	State  CloseState `json:"state" required:"true"`
	Reason string     `json:"reason" required:"true"`
}

type Response struct {
	Request          *api.PendingRequest         `json:"request"`
	DispatchEpoch    string                      `json:"dispatch_epoch"`
	Selection        *sessionselection.Selection `json:"selection"`
	ExecutionBackend string                      `json:"execution_backend"`

	DisplayTitle            string                   `json:"display_title"`
	ClaudeMemorySource      *ClaudeMemorySource      `json:"claude_memory_source,omitempty"`
	MCPAppResult            json.RawMessage          `json:"mcp_app_result"`
	ShellBlock              *api.ReviewShellCommand  `json:"shell_block,omitempty"`
	Prompt                  *api.ReviewBindingItem   `json:"prompt,omitempty"`
	PromptEdit              *api.ReviewPromptEdit    `json:"prompt_edit,omitempty"`
	PromptCheckout          string                   `json:"prompt_checkout,omitempty"`
	SideChats               []api.SideChatVisibility `json:"sideChats,omitempty"`
	DelegatedWorktree       *api.DelegatedWorktree   `json:"delegated_worktree"`
	DelegationModes         api.DelegationModes      `json:"delegation_modes"`
	ID                      string                   `json:"id"`
	ForkPoint               string                   `json:"fork_point"`
	ForkEmpty               bool                     `json:"fork_empty"`
	UnavailableEnvironments []string                 `json:"unavailable_environments"`
	LinkedEnvironments      []string                 `json:"linked_environments"`
	EnvironmentID           string                   `json:"environment_id"`
	Threads                 []api.ReviewThreadRef    `json:"threads"`
	AdditionalDirectories   []string                 `json:"additional_directories"`
	Workspace               string                   `json:"workspace"`
	Effort                  string                   `json:"effort"`

	InteractionID string `json:"interaction_id"`
	WorkView
	api.ReviewInputHistory
	Attention struct {
		Kind     string          `json:"kind"`
		Reason   string          `json:"reason"`
		ResetsAt json.RawMessage `json:"resets_at"`
	} `json:"attention"`
	ActionID        string            `json:"action_id"`
	Digest          string            `json:"digest"`
	NativeID        string            `json:"native_id"`
	SavedForkRoot   string            `json:"saved_fork_root"`
	Models          []string          `json:"models"`
	ModelConfirmed  bool              `json:"model_confirmed"`
	Epoch           string            `json:"epoch"`
	Editor          *api.ReviewEditor `json:"editor"`
	Mode            string            `json:"mode"`
	ObservedRoot    string            `json:"observed_root"`
	AcceptedItem    string            `json:"accepted_item"`
	Caret           int               `json:"caret"`
	AppliedRevision int64             `json:"applied_revision"`
	Model           string            `json:"model"`
	RequestedModel  string            `json:"requested_model"`
	Thread          string            `json:"thread"`
	CurrentRoot     string            `json:"current_root"`
	ActualRoot      string            `json:"actual_root"`
	EditorRevision  int64             `json:"editor_revision"`
	AvailableModes  []string          `json:"available_modes"`
	State           string            `json:"state"`
	Reason          string            `json:"reason"`
	Draft           bool              `json:"draft"`
}

type WorkView struct {
	Awaiting           api.Awaiting                    `json:"awaiting"`
	OrchestrationModes []api.OrchestrationDeliveryMode `json:"orchestration_modes"`
	ResumeCompaction   *api.ReviewResumeCompaction     `json:"resume_compaction"`
	PromptSuggestion   *api.ReviewPromptSuggestion     `json:"prompt_suggestion"`

	Issues           []api.WorkflowIssueLink `json:"issues"`
	Lifecycle        *api.AppLifecycle       `json:"lifecycle"`
	ReadRevision     string                  `json:"read_revision"`
	SessionProtocol  string                  `json:"session_protocol"`
	UnavailableModes map[string]string       `json:"unavailable_modes"`
	Work             []struct {
		ID       string `json:"id"`
		Kind     string `json:"kind"`
		ParentID string `json:"parent_id"`
		State    string `json:"state"`
		Label    string `json:"label"`
	} `json:"work"`
	AvailableActions    []api.ReviewAvailableAction `json:"available_actions"`
	Commands            []api.ReviewCommand         `json:"commands"`
	PendingInteraction  *wireInteraction            `json:"pending_interaction"`
	PendingInteractions []wireInteraction           `json:"pending_interactions"`
}

type wireInteraction struct {
	ResponseMode            string                     `json:"response_mode"`
	Form                    *api.ReviewActionForm      `json:"form"`
	Fields                  []api.ReviewQuestionField  `json:"fields"`
	Status                  string                     `json:"status"`
	Answers                 []api.ReviewQuestionAnswer `json:"answers"`
	AnswerRoot              string                     `json:"answer_root"`
	ID                      string                     `json:"id"`
	Kind                    string                     `json:"kind"`
	Message                 string                     `json:"message"`
	Instructions            string                     `json:"instructions"`
	RequestID               string                     `json:"request_id"`
	WorkID                  string                     `json:"work_id"`
	Choices                 []string                   `json:"choices"`
	AllowsAttachments       bool                       `json:"allows_attachments"`
	AllowsText              bool                       `json:"allows_text"`
	AllowsNote              bool                       `json:"allows_note"`
	AllowsSkip              bool                       `json:"allows_skip"`
	AnswerUnavailableReason string                     `json:"answer_unavailable_reason"`
}

func (v WorkView) PublicInteractions() (*api.ReviewInteraction, []api.ReviewInteraction) {
	var current *api.ReviewInteraction
	if v.PendingInteraction != nil {
		row := api.ReviewInteraction(*v.PendingInteraction)
		current = &row
	}
	var pending []api.ReviewInteraction
	for _, row := range v.PendingInteractions {
		pending = append(pending, api.ReviewInteraction(row))
	}
	return current, pending
}

func (v WorkView) PublicWork() []api.ReviewWork {
	if v.Work == nil {
		return nil
	}
	work := make([]api.ReviewWork, len(v.Work))
	for i, row := range v.Work {
		work[i] = api.ReviewWork{ID: row.ID, Kind: row.Kind, ParentID: row.ParentID, State: row.State, Label: row.Label}
	}
	return work
}

// Call opens a fresh connection and bounds its response. Cancellation closes
// only this request, never the worker or its turn.
func Call(ctx context.Context, path string, request Request) (Response, error) {
	var result Response
	err := call(ctx, path, request, &result, responseLimit(request))
	return result, err
}

func responseLimit(request Request) int64 {
	if request.Op == "status" && request.StatusBudgetMS != nil {
		return 6144
	}
	limit := int64(4096)
	switch request.Op {
	case "managed-editor", "managed-editor-receipt", "managed-pending", "review-controls", "orchestration-attention", "review-input-history":
		limit = api.PromptResponseLimit
	case "mcp-app", "app-lifecycle", "delegation-parent", "delegation-parent-worktree", "review-thread-references", "prompt-offer", "shell-block":
		limit = api.ReviewResponseLimit
	}
	return limit
}

type EditorEdit struct {
	ClearAttachments bool                        `json:"clearAttachments,omitempty"`
	Attach           *api.ReviewEditorUpload     `json:"attach,omitempty"`
	RemoveAttachment *api.ReviewAttachmentSource `json:"removeAttachment,omitempty"`
	ThreadReferences []api.ReviewThreadReference `json:"threadReferences,omitempty"`
	RequireIdle      bool                        `json:"requireIdle,omitempty"`
	Editor           string                      `json:"editor"`
	ExpectedRevision int64                       `json:"expectedRevision"`
	Start            int                         `json:"start"`
	End              int                         `json:"end"`
	Caret            int                         `json:"caret"`
	Segments         []api.ReviewSegment         `json:"segments"`
}

var ErrReviewThreadChanged = errors.New("review conversation changed")
var ErrReviewWorkUnavailable = errors.New("review work scope unavailable")
var ErrReviewViewIncompatible = errors.New("worker must be updated for the managed conversation view")
var ErrReviewViewOffline = errors.New("managed conversation is offline")
var ErrReviewUpstreamOffline = errors.New("upstream conversation is offline")
var ErrReviewViewStale = errors.New("review epoch changed")
var ErrReviewViewInvalid = errors.New("invalid managed conversation position")
var ErrReviewPositionUnavailable = errors.New("original position unavailable")
var ErrReviewWindowExpired = errors.New("reading position expired · reopen the conversation")
var ErrReviewSeekBusy = errors.New("source busy · try again")

type View struct {
	ScrollProtocol   string           `json:"scroll_protocol"`
	Turns            []api.ReviewTurn `json:"turns"`
	Clock            string           `json:"clock"`
	ExecutionBackend string           `json:"execution_backend"`
	EnvironmentID    string           `json:"environment_id"`
	WorkView
	QueueUpload      string                    `json:"queue_upload"`
	QueuedMessage    *api.ReviewQueuedMessage  `json:"queued_message"`
	WorkInspection   *api.ReviewWorkInspection `json:"work_inspection"`
	WorkID           string                    `json:"work_id"`
	Blocks           []api.ReviewBlock         `json:"blocks"`
	Thread           string                    `json:"thread"`
	OlderCursor      string                    `json:"older_cursor"`
	NewerCursor      string                    `json:"newer_cursor"`
	Epoch            string                    `json:"epoch"`
	Revision         string                    `json:"revision"`
	BaseRevision     string                    `json:"base_revision"`
	RetainBlocks     *int                      `json:"retain_blocks"`
	WindowBlocks     *int                      `json:"window_blocks"`
	Gaps             []string                  `json:"gaps"`
	Reset            bool                      `json:"reset"`
	Unchanged        bool                      `json:"unchanged"`
	CurrentRoot      string                    `json:"current_root"`
	ComposerSequence uint64                    `json:"composer_sequence"`
	Model            string                    `json:"model"`
	Effort           string                    `json:"effort"`
	Activity         string                    `json:"activity"`
	Modes            []string                  `json:"available_modes"`
	AttachmentTypes  map[string][]string       `json:"attachment_types"`
	EditorRevision   int64                     `json:"editor_revision"`
	Editor           *api.ReviewEditor         `json:"editor"`
	SeekState        string                    `json:"seek_state"`
	Continuation     string                    `json:"continuation"`
	Citation         *api.ReviewCitation       `json:"citation"`
	OmittedBefore    bool                      `json:"omitted_before"`

	FeedbackAvailable     bool `json:"feedback_available"`
	FeedbackLogsAvailable bool `json:"feedback_logs_available"`
}

func ReadView(ctx context.Context, path, provider, account string, request api.ReviewPageRequest) (View, error) {
	return readView(ctx, path, provider, account, request, nil)
}

// ReadWriterView admits the page on the very connection that proves its
// writer's OS process incarnation. A rebound socket cannot serve the old visit.
func ReadWriterView(ctx context.Context, path string, actor api.ReviewTarget, request api.ReviewPageRequest) (View, error) {
	expected := process.Observation{PID: process.PID(actor.Foreground.PID), StartIdentity: process.StartIdentity(actor.Foreground.StartIdentity)}
	if expected.PID <= 0 || expected.StartIdentity == "" {
		return View{}, process.ErrForegroundMismatch
	}
	view, err := readView(ctx, path, actor.Foreground.Provider, actor.Account, request, &expected)
	if err == nil && actor.Thread != "" && actor.Thread != view.Thread {
		return View{}, ErrReviewThreadChanged
	}
	if err == nil && request.Epoch != "" && request.Epoch != view.Epoch {
		return View{}, ErrReviewViewStale
	}
	return view, err
}

func readView(ctx context.Context, path, provider, account string, request api.ReviewPageRequest, expected *process.Observation) (View, error) {
	var result struct {
		View
		State             string `json:"state"`
		HistoryProjection int    `json:"history_projection"`
	}
	thread := ""
	if request.Conversation != nil {
		thread = request.Conversation.Thread
	}
	input := Request{Op: "review_page", Account: account, Thread: thread, WorkID: request.WorkID, Latest: request.Latest, Delta: request.Delta, Cursor: request.Cursor, Seek: request.Seek, Since: request.Since}
	if request.ComposerOnly {
		if expected == nil || thread == "" || !api.ValidUUID(request.Epoch) {
			return View{}, ErrReviewViewInvalid
		}
		input = Request{Op: "review-composer", Account: account, Thread: thread, Epoch: request.Epoch, SessionProtocol: api.ManagedSessionProtocol}
	}
	if request.Detail != nil {
		input.Detail, input.Epoch, input.PlanOffset = request.Detail, request.Epoch, request.PlanOffset
		input.Figure, input.RawOffset = request.Figure, request.RawOffset
		if link := request.LinkedFile; link != nil {
			input.LinkedFileIndex = &link.LinkIndex
		}
	}
	if input.Delta && expected == nil && CheckSessionProtocol(ctx, path) != nil {
		input.Delta = false
	}
	if err := exchange(ctx, path, input, &result, api.PromptResponseLimit+1, expected); err != nil {
		if errors.Is(err, io.EOF) && errors.Is(CheckPassageProtocol(ctx, path), ErrPassageProtocol) {
			return View{}, ErrPassageProtocol
		}
		return View{}, err
	}
	switch result.State {
	case "changed":
		return View{}, ErrReviewThreadChanged
	case "stale":
		return View{}, ErrReviewViewStale
	case "offline":
		return View{}, ErrReviewUpstreamOffline
	case "position_unavailable":
		return View{}, ErrReviewPositionUnavailable
	case "oversize":
		return View{}, io.ErrShortBuffer
	case "unavailable":
		if request.WorkID != "" {
			return View{}, ErrReviewWorkUnavailable
		}
		return View{}, ErrReviewViewOffline
	case "invalid":
		if request.WorkID != "" {
			return View{}, ErrReviewWorkUnavailable
		}
		return View{}, ErrReviewViewInvalid
	case "expired":
		return View{}, ErrReviewWindowExpired
	case "busy":
		return View{}, ErrReviewSeekBusy
	case "ready":
		if !request.ComposerOnly || result.SessionProtocol != api.ManagedSessionProtocol || result.ExecutionBackend != ExecutionBackend ||
			result.ComposerSequence == 0 || result.Thread != thread || result.Epoch != request.Epoch ||
			result.Editor == nil || !api.ValidUUID(result.Editor.ID) || result.Editor.Revision <= 0 ||
			result.Editor.Observation != (api.ReviewEditorObservation{Epoch: result.Epoch, Sequence: result.ComposerSequence}) ||
			result.Activity != "idle" && result.Activity != "working" && result.Activity != "needs-input" {
			return View{}, ErrReviewViewIncompatible
		}
		return result.View, nil
	case "page":
		if request.ComposerOnly || result.Blocks == nil || result.Thread == "" || result.Epoch == "" {
			return View{}, ErrReviewViewIncompatible
		}
		if request.Latest && request.Kind == "conversation" && request.WorkID == "" && result.SessionProtocol == api.ManagedSessionProtocol &&
			(result.ComposerSequence == 0 || result.Editor == nil ||
				result.Editor.Observation != (api.ReviewEditorObservation{Epoch: result.Epoch, Sequence: result.ComposerSequence})) {
			return View{}, ErrReviewViewIncompatible
		}
		if result.BaseRevision != "" || result.RetainBlocks != nil {
			if !input.Delta || result.BaseRevision == "" || result.BaseRevision != request.Since ||
				result.RetainBlocks == nil || *result.RetainBlocks < 0 || result.Revision == "" ||
				result.Revision == result.BaseRevision || result.Reset || result.Unchanged {
				return View{}, ErrReviewViewIncompatible
			}
		}
		if thread != "" && result.Thread != thread {
			return View{}, ErrReviewThreadChanged
		}
		if selection := request.Detail; selection != nil {
			if result.Epoch != request.Epoch {
				return View{}, ErrReviewViewStale
			}
			if len(result.Blocks) != 1 || result.Citation != nil || result.OlderCursor != "" || result.NewerCursor != "" ||
				result.Unchanged || result.Reset || result.SeekState != "" || result.Continuation != "" {
				return View{}, ErrReviewViewIncompatible
			}
			block := result.Blocks[0]
			if (block.Figure != nil) != (request.Figure != nil) || (block.Figure != nil && !block.Figure.Matches(*request.Figure)) {
				return View{}, ErrReviewViewIncompatible
			}
			if (block.PlanExport != nil) != (request.PlanOffset != nil) ||
				block.PlanExport != nil && (!block.IsProposedPlan() || !block.PlanExport.Valid(*request.PlanOffset)) {
				return View{}, ErrReviewViewIncompatible
			}
			detail, addressed := block.Detail, block.Source.Item == selection.SourceItemID
			if request.RawOffset != nil {
				key, raw := strings.CutPrefix(selection.SourceItemID, "raw:")
				addressed = raw && api.ValidSHA256(key) && block.Source.Item != "" && block.Source.Item == block.ID
				if block.Raw == nil || block.Step == nil || block.VisibleText != "" ||
					!block.Raw.Matches(*request.RawOffset, *selection) {
					return View{}, ErrReviewViewIncompatible
				}
				detail = block.Step.Raw
			} else if block.Raw != nil {
				return View{}, ErrReviewViewIncompatible
			}
			if detail == nil || *detail != *selection || block.Source.Kind != "item" ||
				(!strings.EqualFold(block.Source.Provider, provider) && !savedAppSource(block.Source)) ||
				(block.Source.OriginThread != "" && block.Source.OriginThread != selection.SourceThreadID) ||
				block.Source.Thread != thread || !addressed {
				return View{}, ErrReviewViewIncompatible
			}
		} else {
			for _, b := range result.Blocks {
				if b.Raw != nil {
					return View{}, ErrReviewViewIncompatible
				}
			}
		}
		if result.WorkID != request.WorkID {
			return View{}, ErrReviewWorkUnavailable
		}
		if request.WorkID != "" {
			for _, block := range result.Blocks {
				if block.WorkID != request.WorkID {
					return View{}, ErrReviewWorkUnavailable
				}
			}
		}
		if queued := result.QueuedMessage; queued != nil && (!request.Latest || request.WorkID == "" || !api.ValidSHA256(queued.Digest) ||
			!api.ValidPromptText(queued.Text) || len(result.Blocks) != 0 || result.WorkInspection != nil) {
			return View{}, ErrReviewViewIncompatible
		}
		if inspection := result.WorkInspection; inspection != nil &&
			(!strings.EqualFold(provider, "claude") || request.WorkID == "" || !request.Latest ||
				!inspection.Matches(request.WorkID) || len(result.Blocks) != 0 ||
				result.Citation != nil || result.OlderCursor != "" || result.NewerCursor != "") {
			return View{}, ErrReviewViewIncompatible
		}
		if result.SeekState == "unavailable" {
			return View{}, ErrReviewPositionUnavailable
		}
		if input.Delta {
			result.SessionProtocol = api.ManagedSessionProtocol
		}
		if result.HistoryProjection != api.ReviewProjectionVersion(provider) {
			return View{}, ErrReviewViewIncompatible
		}
		for _, block := range result.Blocks {
			if !ledgerSource(block.Source, provider) {
				return View{}, ErrReviewViewIncompatible
			}
		}
		if result.Citation != nil {
			for _, part := range result.Citation.Parts {
				if part.Source.DisplayOnly || part.Source.ExportOnly || !ledgerSource(part.Source, provider) {
					return View{}, ErrReviewViewIncompatible
				}
			}
		}
		return result.View, nil
	default:
		return View{}, ErrReviewViewIncompatible
	}
}

func savedAppSource(source api.ReviewSource) bool {
	return api.ValidUUID(source.OriginThread) && api.ValidSHA256(source.Account) &&
		(source.Provider == "claude" || source.Provider == "codex" || source.Provider == "antigravity") && source.Kind == "item" &&
		source.NativeThread == "" && source.Projection == api.ReviewProjectionVersion(source.Provider)
}

func ledgerSource(source api.ReviewSource, provider string) bool {
	if source.OriginThread != "" {
		return savedAppSource(source)
	}
	return strings.EqualFold(source.Provider, provider) &&
		(source.Kind == "pane-output" || source.Kind == "item" && source.Projection == api.ReviewProjectionVersion(source.Provider))
}

type Page struct {
	Blocks        []api.ReviewBlock `json:"blocks"`
	Thread        string            `json:"thread"`
	NextCursor    string            `json:"next_cursor"`
	ClippedBefore bool              `json:"clipped_before"`
	OmittedBefore bool              `json:"omitted_before"`
}

func ReviewPage(ctx context.Context, path, cursor, expectedThread string) (Page, error) {
	var result struct {
		Page
		State string `json:"state"`
	}
	if err := call(ctx, path, Request{Op: "review_history", Cursor: cursor, Thread: expectedThread}, &result, (1<<20)+1); err != nil {
		return Page{}, err
	}
	switch result.State {
	case "changed":
		return Page{}, ErrReviewThreadChanged
	case "oversize":
		return Page{}, io.ErrShortBuffer
	}
	if result.Blocks == nil || result.Thread == "" {
		return Page{}, errors.New("worker could not read conversation page")
	}
	return result.Page, nil
}

// ObserveWriter takes the kernel's identity of the process that served controls.
func ObserveWriter(ctx context.Context, path string) (Response, process.Observation, error) {
	var controls Response
	var worker process.Observation
	err := exchange(ctx, path, Request{Op: "review-controls"}, &controls, api.PromptResponseLimit, &worker)
	return controls, worker, err
}

// CallWriter addresses one kernel-proven generation even if a successor has
// already rebound the same socket.
func CallWriter(ctx context.Context, path string, pid process.PID, start process.StartIdentity, request Request) (Response, error) {
	var response Response
	if pid <= 0 || start == "" {
		return response, process.ErrForegroundMismatch
	}
	expected := process.Observation{PID: pid, StartIdentity: start}
	err := exchange(ctx, path, request, &response, responseLimit(request), &expected)
	return response, err
}

func call(ctx context.Context, path string, request, result any, limit int64) error {
	return exchange(ctx, path, request, result, limit, nil)
}

func exchange(ctx context.Context, path string, request, result any, limit int64, worker *process.Observation) error {
	maximum := 6*api.ReviewPageSize + 1024
	if cmd, ok := request.(Request); ok {
		switch {
		case cmd.Op == "interaction-answer" || cmd.Op == "interaction-answer-observe":
			maximum = api.QuestionAnswerWireLimit
		case cmd.Op == "managed-editor" || cmd.Op == "managed-editor-receipt" || cmd.Op == "review-action" && cmd.Operation == "queue.edit" ||
			cmd.Op == "review-input" && cmd.Automatic == "" && (cmd.Scope == "main" || cmd.Scope == "note"):
			maximum = api.PromptWorkerWireLimit
		case cmd.Op == "review-input" && cmd.Automatic == api.WorktreeContinuation:
			maximum = api.WorktreeContinuationWireLimit
		}
	}
	// Legacy limits include the line delimiter.
	_, err := exchangeBounded(ctx, path, request, result, maximum-1, limit, worker)
	return err
}

func exchangeBounded(ctx context.Context, path string, request, result any, requestLimit int, replyLimit int64, worker *process.Observation) (bool, error) {
	dialer := net.Dialer{Timeout: time.Second}
	connection, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return false, err
	}
	defer connection.Close()
	if worker != nil {
		raw, err := connection.(*net.UnixConn).SyscallConn()
		if err != nil {
			return false, err
		}
		var pid int
		var peerErr error
		if err := raw.Control(func(fd uintptr) { pid, peerErr = peerPID(int(fd)) }); err != nil {
			return false, err
		}
		if peerErr != nil {
			return false, peerErr
		}
		expected := *worker
		*worker, err = process.Observe(process.PID(pid))
		if err != nil {
			return false, err
		}
		if expected.PID != 0 && (worker.PID != expected.PID || worker.StartIdentity != expected.StartIdentity) {
			return false, process.ErrForegroundMismatch
		}
	}
	stop := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stop()
	// Marshal once, checking the encoded bound before the worker receives any bytes.
	encoded, err := api.EncodeJSON(request)
	if err != nil {
		return false, err
	}
	if len(encoded) > requestLimit {
		return false, io.ErrShortBuffer
	}
	if n, err := connection.Write(append(encoded, '\n')); err != nil {
		return n > 0, err
	}
	if err := json.NewDecoder(io.LimitReader(connection, replyLimit)).Decode(result); err != nil {
		return true, err
	}
	if worker != nil {
		after, err := process.Observe(worker.PID)
		if err != nil || after != *worker {
			return true, process.ErrForegroundMismatch
		}
	}
	return true, nil
}
