package api

import (
	"strings"
	"unicode"
)

// ReviewFile identifies one displayed checkout row. The host admits it again before reading git.
type ReviewFile struct {
	Code string `json:"code"`
	Path string `json:"path"`
	From string `json:"from,omitempty"`
}

// ReviewCheckout selects a displayed section or one commit in that section.
type ReviewCheckout struct {
	Section string `json:"section"`
	OID     string `json:"oid,omitempty"`
}

func (r ReviewCheckout) Valid() bool {
	switch r.Section {
	case "uncommitted", "behind":
		return r.OID == ""
	case "committed", "pushed":
		return r.OID == "" || (len(r.OID) == 40 || len(r.OID) == 64) && strings.Trim(r.OID, "0123456789abcdef") == ""
	default:
		return false
	}
}

type ReviewPageRequest struct {
	LinkedFile        *LinkedFileSelection            `json:"linkedFile,omitempty"`
	CodeQuote         *ReviewCodeQuote                `json:"codeQuote,omitempty"`
	AttachmentPreview *ReviewAttachmentPreviewRequest `json:"attachmentPreview,omitempty"`

	Figure       *ReviewFigureSelection `json:"figure,omitempty"`
	DiffBase     string                 `json:"diffBase,omitempty"`
	UsageLimits  bool                   `json:"usageLimits,omitempty"`
	Prompt       *ReviewBindingItem     `json:"prompt,omitempty"`
	RawOffset    *int                   `json:"rawOffset,omitempty"`
	PlanOffset   *int                   `json:"planOffset,omitempty"`
	FileRevision string                 `json:"fileRevision,omitempty"`
	FileAssets   string                 `json:"fileAssets,omitempty"`
	Detail       *ReviewItemDetail      `json:"detail,omitempty"`
	Epoch        string                 `json:"epoch,omitempty"`
	WorkID       string                 `json:"workId,omitempty"`
	Turn         string                 `json:"turn,omitempty"`
	WorkspaceCWD string                 `json:"workspaceCwd,omitempty"`
	Latest       bool                   `json:"latest,omitempty"`
	ComposerOnly bool                   `json:"composerOnly,omitempty"`
	Delta        bool                   `json:"delta,omitempty"`
	Conversation *ReviewConversation    `json:"conversation,omitempty"`
	Seek         *ReviewSeek            `json:"seek,omitempty"`
	Since        string                 `json:"since,omitempty"`
	Target       Target                 `json:"target"`
	Kind         string                 `json:"kind"`
	Worktree     string                 `json:"worktree,omitempty"`
	File         *ReviewFile            `json:"file,omitempty"`
	Checkout     *ReviewCheckout        `json:"checkout,omitempty"`
	Cursor       string                 `json:"cursor,omitempty"`

	// CompleteSource uses the mobile text limits for source pages and rendered markdown or tables.
	CompleteSource bool `json:"completeSource,omitempty"`

	// FileDependency reads an eligible sibling of the selected HTML revision.
	FileDependency string `json:"fileDependency,omitempty"`
}

// ReviewConversation identifies a provider conversation independent of its live pane.
type ReviewConversation struct {
	Provider string `json:"provider"`
	Account  string `json:"account"`
	Thread   string `json:"thread"`
}

// MatchesAccount treats provider names as labels and account scope as identity.
// The worker verifies Thread independently against its native conversation.
func (c ReviewConversation) MatchesAccount(provider, account string) bool {
	return strings.EqualFold(c.Provider, provider) && c.Account == account
}

// ReviewAnchor addresses selected bytes in one finished visible item. During
// capture, Text is the viewer's observed range. A saved anchor has PrefixDigest.
type ReviewAnchor struct {
	Source       ReviewSource `json:"source"`
	StartByte    int          `json:"startByte"`
	EndByte      int          `json:"endByte"`
	PrefixDigest string       `json:"prefixDigest,omitempty"`
	Text         string       `json:"text,omitempty"`
}

type ReviewCitation struct {
	ID     string         `json:"id"`
	Text   string         `json:"text"`
	Parts  []ReviewAnchor `json:"parts"`
	Route  SessionRef     `json:"route"`
	WorkID string         `json:"workId,omitempty"`
}

const ReviewSeekPartsLimit = 64

type ReviewSeek struct {
	Seal         bool           `json:"seal,omitempty"`
	Parts        []ReviewAnchor `json:"parts"`
	Continuation string         `json:"continuation,omitempty"`
	Cancel       bool           `json:"cancel,omitempty"`
}

// A message question is an ordered group. Its reply is an ordinary conversation input.
type ReviewQuestionField struct {
	Ordinal           int      `json:"ordinal" required:"true"`
	Question          string   `json:"question"`
	Choices           []string `json:"choices,omitempty"`
	AllowsAttachments bool     `json:"allowsAttachments,omitempty"`
}
type ReviewQuestionAnswer struct {
	Ordinal     int                `json:"ordinal" required:"true"`
	Values      []string           `json:"values" required:"true"`
	Attachments []ReviewAttachment `json:"attachments,omitempty"`
}

type ReviewInteraction struct {
	ResponseMode            string                 `json:"responseMode,omitempty"`
	Form                    *ReviewActionForm      `json:"form,omitempty"`
	Fields                  []ReviewQuestionField  `json:"fields,omitempty"`
	Status                  string                 `json:"status,omitempty"`
	Answers                 []ReviewQuestionAnswer `json:"answers,omitempty"`
	AnswerRoot              string                 `json:"answerRoot,omitempty"`
	ID                      string                 `json:"id"`
	Kind                    string                 `json:"kind"`
	Message                 string                 `json:"message"`
	Instructions            string                 `json:"instructions,omitempty"`
	RequestID               string                 `json:"requestId,omitempty"`
	WorkID                  string                 `json:"workId,omitempty"`
	Choices                 []string               `json:"choices,omitempty"`
	AllowsAttachments       bool                   `json:"allowsAttachments,omitempty"`
	AllowsText              bool                   `json:"allowsText,omitempty"`
	AllowsNote              bool                   `json:"allowsNote,omitempty"`
	AllowsSkip              bool                   `json:"allowsSkip,omitempty"`
	AnswerUnavailableReason string                 `json:"answerUnavailableReason,omitempty"`
}

// ReviewProjectionVersion identifies the worker's ledger contract, including
// the bytes and offsets against which a citation was admitted.
func ReviewProjectionVersion(provider string) int {
	if strings.EqualFold(provider, "codex") {
		return 4
	}
	return 2
}

const ReviewProjectionUnverified = "provider_projection_unverified"

// A source describes the words as displayed. A stored copy supplies no fork or write authority.
type ReviewSource struct {
	ExportOnly   bool              `json:"exportOnly,omitempty"`  // Previously visible text that was never a transfer source.
	DisplayOnly  bool              `json:"displayOnly,omitempty"` // Additional ledger data, never a transfer source.
	Code         *ReviewCodeOrigin `json:"code,omitempty"`        // Present only on a captured code comment.
	Kind         string            `json:"kind"`
	PaneID       string            `json:"paneId,omitempty"`
	Scope        string            `json:"scope,omitempty"`
	Provider     string            `json:"provider,omitempty"`
	Thread       string            `json:"thread,omitempty"`
	NativeThread string            `json:"nativeThread,omitempty"`
	OriginThread string            `json:"originThread,omitempty"` // Original native root of a retained provider visit.
	Account      string            `json:"account,omitempty"`
	Projection   int               `json:"projection,omitempty"`
	Turn         string            `json:"turn,omitempty"`
	Item         string            `json:"item,omitempty"`
	ItemKind     string            `json:"itemKind,omitempty"`
	Cutoff       string            `json:"cutoff,omitempty"`
	Worktree     string            `json:"worktree,omitempty"`
	BaseOID      string            `json:"baseOid,omitempty"` // absent on an unborn branch
	OldPath      string            `json:"oldPath,omitempty"`
	NewPath      string            `json:"newPath,omitempty"`
	Hunk         string            `json:"hunk,omitempty"`
	OldStart     int               `json:"oldStart,omitempty"`
	OldCount     int               `json:"oldCount,omitempty"`
	NewStart     int               `json:"newStart,omitempty"`
	NewCount     int               `json:"newCount,omitempty"`
	AsideID      string            `json:"asideId,omitempty"`
	ExchangeID   string            `json:"exchangeId,omitempty"`
}

// ReviewItemDetail identifies the observed version of one upstream item.
type ReviewItemDetail struct {
	SourceThreadID string `json:"sourceThreadId"`
	SourceItemID   string `json:"sourceItemId"`
	Revision       string `json:"revision"`
}

func (d ReviewItemDetail) Valid() bool {
	for _, value := range [...]string{d.SourceThreadID, d.SourceItemID, d.Revision} {
		if value == "" || strings.TrimSpace(value) != value || strings.ContainsFunc(value, unicode.IsControl) {
			return false
		}
	}
	return true
}

type ReviewPromptEdit struct {
	AttachmentCount int  `json:"attachmentCount"`
	RestoreFiles    bool `json:"restoreFiles"`
}

// ReviewPromptOffer describes one immutable user item in its current session.
type ReviewPromptOffer struct {
	Target       ReviewTarget      `json:"target"`
	Epoch        string            `json:"epoch"`
	Prompt       ReviewBindingItem `json:"prompt"`
	EditFromHere *ReviewPromptEdit `json:"editFromHere,omitempty"`
}

type ReviewTemplate struct {
	Label string `json:"label"`
	Text  string `json:"text"`
}

type ReviewRole string

const (
	ReviewPrompt  ReviewRole = "prompt"
	ReviewReply   ReviewRole = "reply"
	ReviewWorkRow ReviewRole = "step"
)

type ReviewVerb string

const (
	ReviewThink  ReviewVerb = "think"
	ReviewPlan   ReviewVerb = "plan"
	ReviewRead   ReviewVerb = "read"
	ReviewSearch ReviewVerb = "search"
	ReviewRun    ReviewVerb = "run"
	ReviewEdit   ReviewVerb = "edit"
	ReviewWrite  ReviewVerb = "write"
	ReviewWeb    ReviewVerb = "web"
	ReviewFetch  ReviewVerb = "fetch"
	ReviewCall   ReviewVerb = "call"
	ReviewAsk    ReviewVerb = "ask"
	ReviewSee    ReviewVerb = "see"
	ReviewAllow  ReviewVerb = "allow"
	ReviewDeny   ReviewVerb = "deny"
	ReviewAnswer ReviewVerb = "answer"
	ReviewSys    ReviewVerb = "sys"
	ReviewOther  ReviewVerb = "other"
)

type ReviewStepState string

const (
	ReviewRunning  ReviewStepState = "running"
	ReviewDone     ReviewStepState = "done"
	ReviewFailed   ReviewStepState = "failed"
	ReviewDeclined ReviewStepState = "declined"
	ReviewStopped  ReviewStepState = "stopped"
	ReviewUnknown  ReviewStepState = "unknown"
)

type ReviewTimeSource string

const (
	ReviewProviderTime ReviewTimeSource = "provider"
	ReviewObservedTime ReviewTimeSource = "observed"
)

type ReviewAt struct {
	Value  string           `json:"value"`
	Source ReviewTimeSource `json:"source"`
}

type ReviewDuration struct {
	Millis int64            `json:"millis"`
	Source ReviewTimeSource `json:"source"`
}

type ReviewActorKind string

const (
	ReviewOwner   ReviewActorKind = "owner"
	ReviewAuthor  ReviewActorKind = "author"
	ReviewAgent   ReviewActorKind = "agent"
	ReviewChild   ReviewActorKind = "child"
	ReviewHarness ReviewActorKind = "harness"
)

type ReviewActor struct {
	Kind   ReviewActorKind `json:"kind"`
	Name   string          `json:"name,omitempty"`
	Device string          `json:"device,omitempty"`
}

type ReviewCount struct {
	Value int    `json:"value"`
	Unit  string `json:"unit"`
}

type ReviewPlanProgress struct {
	Current int `json:"current"`
	Total   int `json:"total"`
}

// ReviewStep identifies a ledger row across its provider records. Ranges address
// the original projected UTF-8 bytes, independently of pagination.
type ReviewStep struct {
	ID        string              `json:"id"`
	Verb      ReviewVerb          `json:"verb,omitempty"`
	Object    string              `json:"object,omitempty"`
	State     ReviewStepState     `json:"state,omitempty"`
	Actor     *ReviewActor        `json:"actor,omitempty"`
	At        *ReviewAt           `json:"at,omitempty"`
	Took      *ReviewDuration     `json:"took,omitempty"`
	Exit      *int                `json:"exit,omitempty"`
	Added     *int                `json:"added,omitempty"`
	Removed   *int                `json:"removed,omitempty"`
	Count     *ReviewCount        `json:"count,omitempty"`
	Plan      *ReviewPlanProgress `json:"plan,omitempty"`
	Paths     []string            `json:"paths,omitempty"`
	Body      *ReviewByteRange    `json:"body,omitempty"`
	Input     *ReviewByteRange    `json:"input,omitempty"`
	Output    *ReviewByteRange    `json:"output,omitempty"`
	Diff      *ReviewByteRange    `json:"diff,omitempty"`
	Child     string              `json:"child,omitempty"`
	RequestID string              `json:"requestId,omitempty"`
	Request   string              `json:"request,omitempty"`
	Directory string              `json:"directory,omitempty"`
	Sandbox   string              `json:"sandbox,omitempty"`
	Raw       *ReviewItemDetail   `json:"raw,omitempty"`
}

func (s ReviewStep) Valid() bool {
	return s.Request == "" || ValidUUID(s.Request)
}

type ReviewByteRange struct {
	StartByte int `json:"startByte"`
	EndByte   int `json:"endByte"`
}
type ReviewTurnUsage struct {
	Input          *int `json:"input,omitempty"`
	Output         *int `json:"output,omitempty"`
	ContextPercent *int `json:"contextPercent,omitempty"`
}

type ReviewTurn struct {
	Took      *ReviewDuration     `json:"took,omitempty"`
	Model     string              `json:"model,omitempty"`
	Effort    string              `json:"effort,omitempty"`
	Usage     *ReviewTurnUsage    `json:"usage,omitempty"`
	ID        string              `json:"id"`
	Origin    *ReviewConversation `json:"origin,omitempty"` // A retained visit, never the active root.
	State     string              `json:"state"`
	StartedAt string              `json:"startedAt,omitempty"`
	EndedAt   string              `json:"endedAt,omitempty"`
}
type ReviewBlock struct {
	Unplaced         bool                  `json:"unplaced,omitempty"` // Observed, without a proved native position.
	Role             ReviewRole            `json:"role,omitempty"`
	Raw              *ReviewRawPage        `json:"raw,omitempty"`
	Step             *ReviewStep           `json:"step,omitempty"`
	LinkedFileNotice string                `json:"linkedFileNotice,omitempty"`
	LinkedFiles      []LinkedFileLink      `json:"linkedFiles,omitempty"`
	CodeUnavailable  bool                  `json:"-"`                        // The source reader replaced undecodable bytes.
	AuthoredAction   string                `json:"authoredAction,omitempty"` // Private native user-input binding, removed from the public page.
	CodeIndex        int                   `json:"codeIndex,omitempty"`      // One-based block in this source revision, including across page windows.
	CodeFiles        []ReviewCodeFile      `json:"codeFiles,omitempty"`      // Exact provider-supplied patch extents within the original block.
	MessageQuestion  *ReviewInteraction    `json:"messageQuestion,omitempty"`
	MCPApp           *ReviewMCPApp         `json:"mcpApp,omitempty"`
	Figures          []ReviewFigure        `json:"figures,omitempty"`
	Figure           *ReviewFigurePage     `json:"figure,omitempty"`
	ShellCommands    []ReviewShellCommand  `json:"shellCommands,omitempty"`
	Templates        []ReviewTemplate      `json:"templates,omitempty"`
	EditFromHere     *ReviewPromptEdit     `json:"editFromHere,omitempty"`
	PlanExport       *ReviewPlanExportPage `json:"planExport,omitempty"`
	EditFiles        []string              `json:"editFiles,omitempty"` // Provider-reported paths on a completed native edit.
	Detail           *ReviewItemDetail     `json:"detail,omitempty"`
	StartByte        int                   `json:"startByte,omitempty"` // offset of this visible window in the frozen block
	ID               string                `json:"id"`
	WorkID           string                `json:"workId,omitempty"`
	Source           ReviewSource          `json:"source"`
	VisibleText      string                `json:"visibleText"`
	Sealed           bool                  `json:"sealed,omitempty"`
	MoreInItem       bool                  `json:"moreInItem,omitempty"`
}

func (b ReviewBlock) HasPatch() bool {
	return b.Source.Kind == "item" && b.Step != nil &&
		(b.Step.Diff != nil || len(b.CodeFiles) != 0 || len(b.EditFiles) != 0) &&
		(b.Step.Verb == ReviewEdit || b.Step.Verb == ReviewWrite)
}

// Continues reports whether adjoining windows show consecutive bytes of one item or pane print.
func (b ReviewBlock) Continues(previous ReviewBlock) bool {
	p, s := previous.Source, b.Source
	if b.StartByte <= 0 || b.StartByte != previous.StartByte+len(previous.VisibleText) {
		return false
	}
	if s.Kind == "pane-output" {
		return s == p && b.ID == previous.ID && b.WorkID == previous.WorkID
	}
	return s.Kind == "item" && p.Kind == "item" && s.Provider == p.Provider && s.Thread == p.Thread &&
		s.NativeThread == p.NativeThread && s.OriginThread == p.OriginThread && s.Account == p.Account && s.Projection == p.Projection &&
		s.Turn == p.Turn && s.Item == p.Item && s.ItemKind == p.ItemKind
}

// ReviewWorkInspection is the native workflow dashboard scope. Its script,
// result and progress are not transcript blocks or citation sources.
type ReviewWorkInspection struct {
	ID        string                `json:"id"`
	RunID     string                `json:"runId"`
	Kind      string                `json:"kind"`
	ArchiveID string                `json:"archiveId,omitempty"`
	Work      []ReviewInspectedWork `json:"work"`
	Script    string                `json:"script,omitempty"`
	Result    string                `json:"result,omitempty"`
	Error     string                `json:"error,omitempty"`
	Logs      []string              `json:"logs,omitempty"`
	Omissions []string              `json:"omissions,omitempty"`
}

type ReviewInspectedWork struct {
	ReviewWork
	NativeID string `json:"nativeId,omitempty"`
	Output   string `json:"output,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

// Matches checks the exact selected row and parentage of every member.
func (w ReviewWorkInspection) Matches(scope string) bool {
	if w.ID != scope || !ValidReviewWorkID(w.RunID) || len(w.Work) == 0 {
		return false
	}
	root := w.Work[0]
	if root.ID != scope || root.Kind != w.Kind {
		return false
	}
	switch w.Kind {
	case "step", "question":
		return strings.HasPrefix(w.RunID, "host-workflow/") && root.ParentID == w.RunID && strings.HasPrefix(scope, w.RunID+"/"+w.Kind+"/") &&
			len(w.Work) == 1 && w.Script == "" && w.Result == "" && w.Error == "" && len(w.Logs) == 0
	case "workflow-definition":
		return scope == w.RunID && strings.HasPrefix(scope, "workflow-file/") && root.ParentID == "" && len(w.Work) == 1
	case "workflow":
		if scope != w.RunID || root.ParentID != "" {
			return false
		}
	case "phase":
		if root.ParentID != w.RunID || !strings.HasPrefix(scope, w.RunID+"/phase/") ||
			w.Script != "" || w.Result != "" || w.Error != "" || len(w.Logs) != 0 {
			return false
		}
	default:
		return false
	}
	kinds := map[string]string{scope: w.Kind}
	for _, row := range w.Work[1:] {
		if !ValidReviewWorkID(row.ID) || kinds[row.ID] != "" {
			return false
		}
		switch row.Kind {
		case "step":
			if w.Kind != "workflow" || !strings.HasPrefix(scope, "host-workflow/") || row.ParentID != scope || !strings.HasPrefix(row.ID, scope+"/step/") {
				return false
			}
		case "phase":
			if w.Kind != "workflow" || row.ParentID != scope || !strings.HasPrefix(row.ID, w.RunID+"/phase/") {
				return false
			}
		case "subagent":
			kind := kinds[row.ParentID]
			if kind != "phase" && kind != "workflow" || !strings.HasPrefix(row.ID, w.RunID+"/agent/") {
				return false
			}
		default:
			return false
		}
		kinds[row.ID] = row.Kind
	}
	return true
}

// ReviewQueuedMessage is returned only when opening the selected waiting input.
type ReviewQueuedMessage struct {
	RichEdit         bool                    `json:"richEdit,omitempty"`
	Attachments      []ReviewAttachment      `json:"attachments,omitempty"`
	ThreadReferences []ReviewThreadReference `json:"threadReferences,omitempty"`
	Model            string                  `json:"model,omitempty"`
	Models           []string                `json:"models,omitempty"`
	Text             string                  `json:"text"`
	Digest           string                  `json:"digest"`
}

type ReviewPromptSuggestion struct {
	RunID string `json:"runId"`
	Text  string `json:"text"`
}

type ReviewResumeCompaction struct {
	Item       string `json:"item"`
	Turn       string `json:"turn"`
	UsedTokens int64  `json:"usedTokens"`
	UpdatedAt  string `json:"updatedAt"`
}

type ReviewPage struct {
	OrchestrationModes []OrchestrationDeliveryMode  `json:"orchestrationModes,omitempty"`
	SavedRef           string                       `json:"savedRef,omitempty"`
	RunningTurnRef     string                       `json:"runningTurnRef,omitempty"`
	Turns              []ReviewTurn                 `json:"turns,omitempty"`
	Clock              string                       `json:"clock,omitempty"`
	CodeRevision       string                       `json:"codeRevision,omitempty"`
	CodeRepository     string                       `json:"-"`
	CodeWorkspace      string                       `json:"-"` // Scope of a retained native edit, when established by its provider.
	ReviewComment      *ReviewComment               `json:"reviewComment,omitempty"`
	AttachmentPreview  *ReviewAttachmentPreviewPage `json:"attachmentPreview,omitempty"`

	DiffBase            string                   `json:"diffBase,omitempty"`
	DiffRefs            []string                 `json:"diffRefs,omitempty"`
	UsageLimits         *QuotaProfileView        `json:"usageLimits,omitempty"`
	WorktreeHandoff     *WorktreeHandoffOrigin   `json:"worktreeHandoff,omitempty"`
	FilePreview         *WorkspaceFilePreview    `json:"filePreview,omitempty"`
	ResumeCompaction    *ReviewResumeCompaction  `json:"resumeCompaction,omitempty"`
	PromptSuggestion    *ReviewPromptSuggestion  `json:"promptSuggestion,omitempty"`
	Issues              []WorkflowIssueLink      `json:"issues,omitempty"`
	Lifecycle           *AppLifecycle            `json:"lifecycle,omitempty"`
	QueuedMessage       *ReviewQueuedMessage     `json:"queuedMessage,omitempty"`
	EnvironmentID       string                   `json:"environmentId,omitempty"`
	WorkInspection      *ReviewWorkInspection    `json:"workInspection,omitempty"`
	ReadRevision        string                   `json:"readRevision,omitempty"`
	RecalledNotes       []string                 `json:"recalledNotes,omitempty"`
	WorkID              string                   `json:"workId,omitempty"`
	Turn                string                   `json:"turn,omitempty"`
	AttachmentLimits    []ReviewAttachmentLimits `json:"attachmentLimits,omitempty"`
	AttachmentTypes     map[string][]string      `json:"attachmentTypes,omitempty"`
	Work                []ReviewWork             `json:"work,omitempty"`
	AvailableActions    []ReviewAvailableAction  `json:"availableActions,omitempty"`
	Commands            []ReviewCommand          `json:"commands,omitempty"`
	Target              *ReviewTarget            `json:"target,omitempty"`
	Conversation        *ReviewConversation      `json:"conversation,omitempty"`
	OlderCursor         string                   `json:"olderCursor,omitempty"`
	NewerCursor         string                   `json:"newerCursor,omitempty"`
	Epoch               string                   `json:"epoch,omitempty"`
	Revision            string                   `json:"revision,omitempty"`
	BaseRevision        string                   `json:"baseRevision,omitempty"`
	RetainBlocks        *int                     `json:"retainBlocks,omitempty"`
	Gaps                []string                 `json:"gaps,omitempty"`
	Reset               bool                     `json:"reset,omitempty"`
	Unchanged           bool                     `json:"unchanged,omitempty"`
	CurrentRoot         string                   `json:"currentRoot,omitempty"`
	ComposerSequence    uint64                   `json:"composerSequence,omitempty"`
	Model               string                   `json:"model,omitempty"`
	Effort              string                   `json:"effort,omitempty"`
	Activity            string                   `json:"activity,omitempty"`
	Modes               []string                 `json:"modes,omitempty"`
	UnavailableModes    map[string]string        `json:"unavailableModes,omitempty"`
	EditorRevision      int64                    `json:"editorRevision,omitempty"`
	Editor              *ReviewEditor            `json:"editor,omitempty"`
	Interaction         *ReviewInteraction       `json:"interaction,omitempty"`
	PendingInteractions []ReviewInteraction      `json:"pendingInteractions,omitempty"`
	Awaiting            Awaiting                 `json:"awaiting,omitzero"`
	SeekState           string                   `json:"seekState,omitempty"`
	Continuation        string                   `json:"continuation,omitempty"`
	Citation            *ReviewCitation          `json:"citation,omitempty"`
	Capabilities        []string                 `json:"capabilities"`
	Session             SessionRef               `json:"session"`
	WorkspaceLabel      string                   `json:"workspaceLabel,omitempty"`
	WorkspaceCWD        string                   `json:"workspaceCwd,omitempty"`
	TabLabel            string                   `json:"tabLabel"`
	ClippedBefore       bool                     `json:"clippedBefore"`
	OmittedBefore       bool                     `json:"omittedBefore,omitempty"` // an unrepresentable grapheme separates this window from the preceding one
	ClippedAfter        bool                     `json:"clippedAfter"`
	Blocks              []ReviewBlock            `json:"blocks"`
}
