package api

// Requests are the provider approvals and questions a managed worker holds
// (docs/approvals-and-reader-focus.md §4-§6), plus message questions (A6).
// This file is their wire contract. Go is canonical; the python worker, the
// kotlin client and jarvis mirror it and decode testdata/requests.
//
// Encoding.
//   - A union is a "kind" string plus exactly one payload object whose key is
//     that kind string. Go holds a union as a struct of pointers, and every
//     decoder refuses a missing, unknown or extra payload, unknown fields,
//     duplicate members and invalid values.
//   - A null member is absent, as strictjson decodes it throughout this
//     package, so a null beside the chosen payload is no payload. Canonical
//     encoding writes null only inside operation input data.
//   - An optional member that is absent or zero ("", 0, false, empty array) is
//     absent, and canonical encoding omits it. A required member is present. A
//     required array is non-empty unless its doc says otherwise.
//   - Integers are exact JSON integers within int64: never a boolean, a
//     fraction or an exponent.
//   - Canonical bytes are Go's: struct field order, map keys sorted, no
//     whitespace, no HTML escaping, and Go's string escapes (\b \f \n \r \t,
//     \u2028, \u2029, and \u00xx for other C0 controls). Python matches with
//     ensure_ascii=False, separators (",", ":"), sorted keys for maps and
//     inputs, and \u2028 and \u2029 escaped.
//   - Operation inputs are provider data. They are re-encoded with sorted keys,
//     and each number keeps its exact value in its producer's spelling; Go
//     keeps the spelling it received. A producer that can't write an input
//     number exactly as a finite JSON number elides the input. Python decodes
//     inputs with parse_float=decimal.Decimal, so no float rounds, and golden
//     input numbers are plain decimals, which a Decimal's str spells as
//     written.
//   - Producers replace each unpaired surrogate with U+FFFD in every string,
//     operation data included, before encoding; Go refuses a document that
//     holds one.
//   - RequestLimit, RequestsLimit, RequestCallLimit and ReceiptLimit count
//     canonical bytes. Every other limit counts the UTF-8 bytes of the decoded
//     string.
//   - Display text (summary, context, preview, details, labels, prompts,
//     names) excludes displaytext.ReplacedOnDisplay (Cc, Cf, Zl, Zp), so every
//     client renders it verbatim. A line excludes all of them; text admits
//     newline and tab. Display text names no keys: each client adds its own
//     affordances. Operation strings are data and unchecked, except a url
//     operation's url. Answer values are data without NUL. A client sanitizes
//     data before showing it.
//   - Request, Answer, Receipt, RequestReply and AnswerOffer validate in their
//     own MarshalJSON and UnmarshalJSON, so no carrier holds or emits an
//     invalid one. Awaiting's decoder drops and counts invalid elements. Every
//     other type has Valid(), which its decoder and sender call.
//   - testdata/requests/<type>.ok.<case>.json holds canonical bytes plus one
//     newline; <type>.as-<case>.<variant>.json decodes to the bytes of
//     <type>.ok.<case>.json; <type>.bad.<case>.json is refused;
//     journal.*.ndjson are journals. Kotlin decodes each list element of an
//     Awaiting on its own with a strict Json (unknown keys refused, no
//     defaults for required members), checks validity, drops and counts an
//     element that fails as Awaiting's decoder does, and keeps operation as raw
//     JSON (A3). It checks ok and as goldens by decoding, not by re-encoding,
//     and skips request.bad.operation-*, *.bad.size-* and *.bad.json-*. A
//     mirror that refuses null members, as jarvis does on skid's canonical
//     output, skips *.as-*.null-*.
//
// Carriers, on the types the cut (below) gives them.
//   - Awaiting is what a session awaits answers to. ReviewPage, ReviewControls,
//     skid info --json's managed object, and the worker's review-controls,
//     review-composer and page replies carry it as "awaiting", absent when
//     empty.
//   - The worker's status reply carries "request" (PendingRequest, the oldest
//     open request) and, whenever it does, "thread". A worker with
//     RequestsCapability reports needs-input exactly while a request is open;
//     agentcontrol maps needs-input without a request to
//     UnknownStatus(ReasonWorkerStatusFailed), and fills
//     TerminalStatus.Decision (a RequestDecision) from the request. A worker
//     without RequestsCapability predates this contract: agentcontrol maps its
//     needs-input to InteractionPermission without a Decision, and pages and
//     controls show the recovery row "this session predates approvals ·
//     restart it to answer". The notifier reads the current page's rows, and
//     today a managed row carries no worker status (fleetclient reads it as
//     native_unobserved), so that status must be published on managed rows
//     for a request to notify.
//   - ReviewStep carries "request", the handle of the open request it raised,
//     in place of the native requestId. It is present only while that request
//     is open; a reraise or a provider replay stamps the new handle.
//   - ReviewBlock.messageQuestion and ThreadReferenceMessage.messageQuestion
//     are a MessageQuestion; the worker writes history rows in that shape and
//     drops the keys MessageQuestion lacks from older rows when serving them.
//   - ReviewAttachmentStage and ReviewAttachmentManifest name the question a
//     staged file answers as "question" (AttachmentQuestion), in place of
//     interactionId. The stage keeps sessionProtocol, target, epoch and page;
//     the manifest keeps target and epoch.
//   - skid wait's needs_answer carries an AnswerOffer as "offer" (needsAnswer).
//
// The cut adds ReviewPage.Awaiting, ReviewControls.Awaiting, ReviewStep.Request,
// ReviewAttachmentStage.Question, ReviewAttachmentManifest.Question and
// HostAdvertisement.Requests in P0b, alongside the legacy members. Later packages
// swap TerminalStatus.Decision to RequestDecision, swap OrchestrationWait's
// waitAttention to needsAnswer, retype ReviewBlock.MessageQuestion and
// ThreadReferenceMessage.MessageQuestion to *MessageQuestion, and make every
// deletion.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

// RequestsCapability is listed in a managed page's and controls'
// capabilities when the session's worker advertises "requests": "requests/1"
// in its session-protocol reply, and in HostAdvertisement.Requests when the
// host relays both routes. A live worker without it predates this contract,
// and the gateway refuses both routes with RequestsUnsupported.
const RequestsCapability = "requests/1"

// The gateway relays two worker socket calls, one per POST route. The route
// bodies are RequestAnswer and RequestObserve, at most QuestionAnswerWireLimit
// bytes, with only the passage protocol header. {session} is the session's
// address, which for a managed session is its conversation id
// (SessionRef.Address). The gateway resolves the live writer with
// ResolveManaged, and the worker checks the handle against its binding. Every
// worker with RequestsCapability is detached and conversation-bound; a
// pane-hosted managed worker predates it (the launch census refuses one), so
// its session fails RequestsUnsupported.
//
// Both routes reply 200 with a Receipt when the worker journaled the action,
// in any state, refusals included, or when the gateway read it from the
// journal alone (RequestJournalFiles). Otherwise they fail with a request
// failure code. A transport failure after the call was sent is dispatch
// unknown: the client observes and never resends.
//
// request-answer journals the action before anything else (A8), journals
// writing before the native write (A9), and replies after the write or a
// refusal. A refusal names the first reason that holds:
//   - ended: the handle isn't in the current binding, never-minted handles
//     included;
//   - withdrawn: the request was withdrawn;
//   - settled: another action won the request, and the receipt names it;
//   - invalid: the answer doesn't fit the request.
//
// A handle is minted when its request opens, never before. The harness
// answers a request its standing grant covers (A13) at raise, before any
// handle exists, so no list, step, journal or receipt names a request the
// harness answered, and an action can only name it with a handle the binding
// never minted. When the grant's scope recheck in the write hook fails, the
// worker writes nothing and opens the request under a fresh handle.
//
// request-observe returns the action's journaled receipt. An action the
// worker never saw is journaled void and can never win; its late arrival gets
// that receipt.
//
// An action id is journaled once. A repeat with the same answer gets the
// journaled receipt; a repeat with another answer or handle, or an observe
// naming another handle, gets RequestCallError reused.
const (
	RequestAnswerOp    = "request-answer"
	RequestObserveOp   = "request-observe"
	RequestAnswerPath  = "/v1/sessions/{session}/managed/request-answer"
	RequestObservePath = "/v1/sessions/{session}/managed/request-observe"
)

// Request failure codes: a route's error code, which skid answer prints as its
// own, as it does every gateway code. All but RequestReplyLost are dispatch
// not_sent.
const (
	RequestsUnsupported      = "RequestsUnsupported"      // the host or the session's worker lacks RequestsCapability
	RequestInvalid           = "RequestInvalid"           // the body doesn't validate, or the worker replied invalid
	RequestReused            = "RequestReused"            // the worker replied reused
	RequestOriginRefused     = "RequestOriginRefused"     // a cli origin from a phone, or a peer the gateway can't verify
	RequestSelectedLogin     = "RequestSelectedLogin"     // an antigravity stock-login session takes a device or --use-selected-login
	RequestWriterUnavailable = "RequestWriterUnavailable" // no writer took the call, and for an observe the journal lock is held
	RequestReplyLost         = "RequestReplyLost"         // dispatch unknown: the call may have reached the worker and no reply came back
)

const (
	RequestLimit     = 256 << 10                       // one Request
	RequestsLimit    = 512 << 10                       // an Awaiting's requests
	RequestCallLimit = QuestionAnswerWireLimit + 2<<10 // a socket call: an answer from the route body, an actor and the op
	ReceiptLimit     = 16 << 10                        // a RequestReply, including its JSON-escaped winner label
	LineLimit        = 1 << 10                         // display summary, context, or preview line
	ChoiceLabelLimit = 4 << 10                         // a complete option, exit, or choice label
	NameLimit        = 256                             // actor names, requester labels, status summaries
	requestIDLimit   = 64                              // option, choice and field ids
	numberLimit      = 64                              // a number answer's literal
)

var errRequests = errors.New("invalid request document")

type RequestKind string

const (
	RequestApproval RequestKind = "approval"
	RequestQuestion RequestKind = "question"
)

// Request is one native request in one writer binding. The worker mints its
// handle. Its content never changes; a changed native request, a provider
// replay or a new binding gets a new handle (A2, A7).
//
// A request fits RequestLimit. A command keeps its complete canonical text
// in Operation (the display summary can be short). Option, exit and choice
// labels fit ChoiceLabelLimit and never elide their scope. The adapter may
// shorten supplementary details and descriptions with an explicit omission.
// An offer that still exceeds the wire bounds is refused, not shortened into
// an apparently complete request.
type Request struct {
	Handle    string      `json:"handle" required:"true"`
	Requester Requester   `json:"requester" required:"true"`
	Display   Display     `json:"display" required:"true"`
	Kind      RequestKind `json:"kind" required:"true"`
	Approval  *Approval   `json:"approval,omitempty"`
	Question  *Question   `json:"question,omitempty"`
}

func (r Request) Valid() bool {
	if !ValidUUID(r.Handle) || !r.Requester.valid() || !r.Display.valid() || payloads(r.Approval != nil, r.Question != nil) != 1 {
		return false
	}
	switch r.Kind {
	case RequestApproval:
		return r.Approval != nil && r.Approval.valid()
	case RequestQuestion:
		return r.Question != nil && r.Question.valid()
	default:
		return false
	}
}

type requestDocument Request

func (r Request) MarshalJSON() ([]byte, error) {
	if !r.Valid() {
		return nil, errRequests
	}
	data, err := EncodeJSON(requestDocument(r))
	if err == nil && len(data) > RequestLimit {
		return nil, errRequests
	}
	return data, err
}

// UnmarshalJSON canonicalizes operation inputs, then checks validity and the
// limit on the canonical encoding. The raw bound only caps the work.
func (r *Request) UnmarshalJSON(data []byte) error {
	if len(data) > 8*RequestLimit {
		return errRequests
	}
	var doc requestDocument
	if err := strictjson.Decode(data, &doc); err != nil {
		return err
	}
	if doc.Approval != nil && !doc.Approval.Operation.canonicalize() {
		return errRequests
	}
	if _, err := Request(doc).MarshalJSON(); err != nil {
		return errRequests
	}
	*r = Request(doc)
	return nil
}

// Requester says who asked. Work is the id of the ReviewWork the request
// belongs to on the same page, or empty for the main turn; it is never matched
// against a turn id. An app's request (claude's app-iframe mcp_call) belongs
// to the work hosting the app. Label is worker copy naming the requester
// ("main turn", "child · reviewer", "app · linear") for the cli listing and
// notifications; display.context repeats it on the card.
type Requester struct {
	Work  string `json:"work" required:"true"`
	Label string `json:"label" required:"true"`
}

func (r Requester) valid() bool {
	return (r.Work == "" || ValidReviewWorkID(r.Work) && validLine(r.Work, NameLimit)) && validName(r.Label)
}

// Display is the worker's copy for the card (A3): the operation line, the
// context line, at most three preview rows, and the details shown on demand.
// Only details span lines. Clients wrap the focused card's rows and cut every
// one-line form (an unfocused card, the cli listing, a notification) at its
// end with an ellipsis, so the summary leads with the verb and the decisive
// part (basename, host). A line that would exceed LineLimit ends in an elision
// saying how much it hides. A multi-line command puts its first line in the
// summary and the next ones in preview rows; when lines remain, the last row
// says how many ("… 17 more lines"). Details carry everything the request
// carries, every elided line and an other option's raw native value included,
// and say how much they elide.
type Display struct {
	Summary string   `json:"summary" required:"true"`
	Context string   `json:"context" required:"true"`
	Preview []string `json:"preview,omitempty"`
	Details string   `json:"details" required:"true"`
}

func (d Display) valid() bool {
	if d.Summary == "" || !validLine(d.Summary, LineLimit) || !validLine(d.Context, LineLimit) ||
		len(d.Preview) > 3 || !validText(d.Details, RequestLimit) {
		return false
	}
	for _, row := range d.Preview {
		if row == "" || !validLine(row, LineLimit) {
			return false
		}
	}
	return true
}

// Approval offers exactly the native choices in the provider's order, except
// that when the provider leads with an option enter must not take (a standing
// or other one), the first option enter may take moves to the front. Enter
// takes the first option exactly when its kind leads, which it does whenever
// any option's does (O17, §8.3).
type Approval struct {
	Operation Operation `json:"operation" required:"true"`
	Options   []Option  `json:"options" required:"true"`
}

func (a Approval) valid() bool {
	if !a.Operation.valid() || len(a.Options) == 0 || !validOptions(a.Options) {
		return false
	}
	for _, option := range a.Options {
		if option.Kind.Leads() {
			return a.Options[0].Kind.Leads()
		}
	}
	return true
}

type OptionKind string

const (
	OptionAllowOnce    OptionKind = "allow_once"
	OptionAllowAlways  OptionKind = "allow_always" // any grant beyond this request, mode escalation included
	OptionRejectOnce   OptionKind = "reject_once"
	OptionRejectAlways OptionKind = "reject_always"
	OptionStop         OptionKind = "stop"  // deny and end the turn
	OptionOther        OptionKind = "other" // a provider shape skid can't classify; the label is the provider's
)

func (k OptionKind) valid() bool {
	switch k {
	case OptionAllowOnce, OptionAllowAlways, OptionRejectOnce, OptionRejectAlways, OptionStop, OptionOther:
		return true
	default:
		return false
	}
}

// Leads reports whether enter may take an option of this kind: one whose
// effect ends with this request.
func (k OptionKind) Leads() bool {
	switch k {
	case OptionAllowOnce, OptionRejectOnce, OptionStop:
		return true
	case OptionAllowAlways, OptionRejectAlways, OptionOther:
		return false
	default:
		return false
	}
}

// Option is one native choice; the adapter maps its id back to the native
// value. Note says whether a note may accompany it. A label must fit
// ChoiceLabelLimit with its full matcher and scope.
type Option struct {
	ID    string     `json:"id" required:"true"`
	Kind  OptionKind `json:"kind" required:"true"`
	Label string     `json:"label" required:"true"`
	Note  bool       `json:"note" required:"true"`
}

func (o Option) valid() bool {
	return validRequestID(o.ID) && o.Kind.valid() && o.Label != "" && validLine(o.Label, ChoiceLabelLimit)
}

func validOptions(options []Option) bool {
	ids := map[string]bool{}
	for _, option := range options {
		if !option.valid() || ids[option.ID] {
			return false
		}
		ids[option.ID] = true
	}
	return true
}

type OperationKind string

const (
	OperationCommand     OperationKind = "command"
	OperationStdin       OperationKind = "stdin"
	OperationNetwork     OperationKind = "network"
	OperationPermissions OperationKind = "permissions"
	OperationFiles       OperationKind = "files"
	OperationTool        OperationKind = "tool"     // claude tools other than Bash and edits
	OperationMCPTool     OperationKind = "mcp_tool" // an mcp tool call
	OperationPlan        OperationKind = "plan"
	OperationURL         OperationKind = "url"     // an mcp server asks to open a url
	OperationUnknown     OperationKind = "unknown" // the provider's own words, quoted
)

// Operation is what the request would do, typed for the cli and jarvis. Its
// bulk (a command, stdin text, a diff, a tool input, plan markdown, unknown
// text) may be elided to fit RequestLimit, and a reader then treats that
// payload as inexact. A string's Omitted counts the UTF-8 bytes cut from its
// end, at a rune boundary; an elided input's Omitted is its size in bytes as
// the producer measured it. Provider fields without a member here (codex's
// globScanMaxDepth, say) live in display.details only.
type Operation struct {
	Kind        OperationKind         `json:"kind" required:"true"`
	Command     *CommandOperation     `json:"command,omitempty"`
	Stdin       *StdinOperation       `json:"stdin,omitempty"`
	Network     *NetworkOperation     `json:"network,omitempty"`
	Permissions *PermissionsOperation `json:"permissions,omitempty"`
	Files       *FilesOperation       `json:"files,omitempty"`
	Tool        *ToolOperation        `json:"tool,omitempty"`
	MCPTool     *MCPToolOperation     `json:"mcp_tool,omitempty"`
	Plan        *PlanOperation        `json:"plan,omitempty"`
	URL         *URLOperation         `json:"url,omitempty"`
	Unknown     *UnknownOperation     `json:"unknown,omitempty"`
}

func (o Operation) valid() bool {
	if payloads(o.Command != nil, o.Stdin != nil, o.Network != nil, o.Permissions != nil, o.Files != nil,
		o.Tool != nil, o.MCPTool != nil, o.Plan != nil, o.URL != nil, o.Unknown != nil) != 1 {
		return false
	}
	switch o.Kind {
	case OperationCommand:
		c := o.Command
		return c != nil && c.Text != "" && c.Omitted >= 0 && (c.Permissions == nil || c.Permissions.valid())
	case OperationStdin:
		s := o.Stdin
		return s != nil && s.Target != "" && s.Omitted >= 0 && (s.Permissions == nil || s.Permissions.valid())
	case OperationNetwork:
		return o.Network != nil && o.Network.Host != "" && o.Network.Protocol != ""
	case OperationPermissions:
		p := o.Permissions
		return p != nil && Permissions{Paths: p.Paths, Network: p.Network}.valid()
	case OperationFiles:
		return o.Files != nil && o.Files.valid()
	case OperationTool:
		return o.Tool != nil && o.Tool.Name != "" && validInput(o.Tool.Input, o.Tool.Omitted)
	case OperationMCPTool:
		m := o.MCPTool
		return m != nil && m.Server != "" && m.Tool != "" && validInput(m.Input, m.Omitted)
	case OperationPlan:
		return o.Plan != nil && o.Plan.Markdown != "" && o.Plan.Omitted >= 0
	case OperationURL:
		return o.URL != nil && o.URL.Server != "" && validWebURL(o.URL.URL)
	case OperationUnknown:
		return o.Unknown != nil && o.Unknown.Method != "" && o.Unknown.Omitted >= 0
	default:
		return false
	}
}

// canonicalize re-encodes a tool input with sorted keys. It reports false for
// an input that isn't a JSON object; null is absent.
func (o *Operation) canonicalize() bool {
	var input *json.RawMessage
	switch {
	case o.Tool != nil:
		input = &o.Tool.Input
	case o.MCPTool != nil:
		input = &o.MCPTool.Input
	default:
		return true
	}
	if *input == nil || string(*input) == "null" {
		*input = nil
		return true
	}
	canonical, ok := canonicalObject(*input)
	*input = canonical
	return ok
}

// CommandOperation runs Text, in CWD when the provider names one. Permissions
// is extra sandbox the command asks for.
type CommandOperation struct {
	Text        string       `json:"text" required:"true"`
	CWD         string       `json:"cwd,omitempty"`
	Reason      string       `json:"reason,omitempty"`
	Permissions *Permissions `json:"permissions,omitempty"`
	Omitted     int          `json:"omitted,omitempty"`
}

// StdinOperation types Text into the running process Target.
type StdinOperation struct {
	Target      string       `json:"target" required:"true"`
	Text        string       `json:"text" required:"true"`
	Permissions *Permissions `json:"permissions,omitempty"`
	Omitted     int          `json:"omitted,omitempty"`
}

// NetworkOperation names the connection a command needs: a host and the
// provider's protocol name (codex: http, https, socks5Tcp, socks5Udp).
type NetworkOperation struct {
	Host     string `json:"host" required:"true"`
	Protocol string `json:"protocol" required:"true"`
	Command  string `json:"command,omitempty"`
}

// Permissions is sandbox beyond the current policy: paths, network, or both,
// as a command's or stdin's escalation. How long a grant lasts is an option's
// scope, never the request's.
type Permissions struct {
	Paths   []PermissionPath `json:"paths,omitempty"`
	Network bool             `json:"network" required:"true"`
}

func (p Permissions) valid() bool {
	if len(p.Paths) == 0 && !p.Network {
		return false
	}
	for _, path := range p.Paths {
		if !path.valid() {
			return false
		}
	}
	return true
}

// PermissionsOperation asks for sandbox beyond the current policy on its own,
// as Permissions does, from CWD and for Reason when the provider says.
type PermissionsOperation struct {
	Paths   []PermissionPath `json:"paths,omitempty"`
	Network bool             `json:"network" required:"true"`
	CWD     string           `json:"cwd,omitempty"`
	Reason  string           `json:"reason,omitempty"`
}

type PathKind string

const (
	PathLiteral PathKind = "path"    // an absolute path
	PathGlob    PathKind = "glob"    // a glob pattern
	PathSpecial PathKind = "special" // a provider-named place, e.g. codex's tmpdir or project_roots/<subpath>
)

type PathAccess string

const (
	AccessRead  PathAccess = "read"
	AccessWrite PathAccess = "write"
	AccessDeny  PathAccess = "deny"
)

type PermissionPath struct {
	Kind   PathKind   `json:"kind" required:"true"`
	Path   string     `json:"path" required:"true"`
	Access PathAccess `json:"access" required:"true"`
}

func (p PermissionPath) valid() bool {
	switch {
	case p.Kind != PathLiteral && p.Kind != PathGlob && p.Kind != PathSpecial:
		return false
	case p.Access != AccessRead && p.Access != AccessWrite && p.Access != AccessDeny:
		return false
	default:
		return p.Path != ""
	}
}

type FileChangeKind string

const (
	FileCreate FileChangeKind = "create"
	FileEdit   FileChangeKind = "edit"
	FileDelete FileChangeKind = "delete"
)

// FileChange creates, edits or deletes Path. An edit with From moves the file
// from From to Path. Omitted counts the diff's elided bytes.
type FileChange struct {
	Path    string         `json:"path" required:"true"`
	From    string         `json:"from,omitempty"`
	Change  FileChangeKind `json:"change" required:"true"`
	Added   int            `json:"added" required:"true"`
	Removed int            `json:"removed" required:"true"`
	Diff    string         `json:"diff" required:"true"`
	Omitted int            `json:"omitted,omitempty"`
}

// FilesOperation applies Changes, for Reason when the provider says. GrantRoot
// is a root the provider asks to write under for the rest of the session
// (codex's grantRoot); the option that grants it names it too.
type FilesOperation struct {
	Changes   []FileChange `json:"changes" required:"true"`
	Reason    string       `json:"reason,omitempty"`
	GrantRoot string       `json:"grantRoot,omitempty"`
}

func (f FilesOperation) valid() bool {
	if len(f.Changes) == 0 {
		return false
	}
	for _, c := range f.Changes {
		switch {
		case c.Path == "" || c.Added < 0 || c.Removed < 0 || c.Omitted < 0:
			return false
		case c.Change == FileEdit:
			if c.From == c.Path {
				return false
			}
		case c.Change == FileCreate || c.Change == FileDelete:
			if c.From != "" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// ToolOperation is a claude tool call. Input is its JSON object, absent when
// the provider sent none or when it was elided.
type ToolOperation struct {
	Name    string          `json:"name" required:"true"`
	Input   json.RawMessage `json:"input,omitempty"`
	Omitted int             `json:"omitted,omitempty"`
}

// MCPToolOperation calls Tool on Server; Input is as ToolOperation's.
type MCPToolOperation struct {
	Server  string          `json:"server" required:"true"`
	Tool    string          `json:"tool" required:"true"`
	Input   json.RawMessage `json:"input,omitempty"`
	Omitted int             `json:"omitted,omitempty"`
}

// PlanOperation asks to leave planning with Markdown, the plan.
type PlanOperation struct {
	Markdown string `json:"markdown" required:"true"`
	Omitted  int    `json:"omitted,omitempty"`
}

// URLOperation asks the person to open URL for Server. URL is a display line
// within RequestLimit that starts with http:// or https://, the scheme in
// any ASCII case, and has a non-empty authority (the text up to the first /,
// ? or #). Nothing else is checked, so every mirror decides the same. It is
// the one operation field kotlin reads from its raw operation: the phone
// opens it.
type URLOperation struct {
	Server string `json:"server" required:"true"`
	URL    string `json:"url" required:"true"`
}

// UnknownOperation quotes a request skid can't type: its native method and
// text.
type UnknownOperation struct {
	Method  string `json:"method" required:"true"`
	Text    string `json:"text" required:"true"`
	Omitted int    `json:"omitted,omitempty"`
}

// Question is one native question request, whatever its number of fields.
// Exits are its native non-answers in provider order (a skip; mcp's decline
// and cancel), never allow kinds. An answer takes one exit or answers the
// fields. A native form with no fields (an mcp elicitation with an empty
// schema) is an approval instead: an unknown operation quoting the server's
// message, offering accept (allow_once), then each persist scope its _meta
// offers (allow_always: this session, then always), then decline and cancel.
type Question struct {
	Fields []Field  `json:"fields" required:"true"`
	Exits  []Option `json:"exits,omitempty"`
}

func (q Question) valid() bool {
	if len(q.Fields) == 0 || !validOptions(q.Exits) {
		return false
	}
	for _, exit := range q.Exits {
		if exit.Kind == OptionAllowOnce || exit.Kind == OptionAllowAlways {
			return false
		}
	}
	ids := map[string]bool{}
	for _, field := range q.Fields {
		if !field.valid() || ids[field.ID] {
			return false
		}
		ids[field.ID] = true
	}
	return true
}

type FieldKind string

const (
	FieldChoice  FieldKind = "choice"
	FieldText    FieldKind = "text"
	FieldNumber  FieldKind = "number"
	FieldBoolean FieldKind = "boolean"
)

// Field is one question field. Prompt carries the provider's question and
// its format and bounds as text. Default is a displayed initial value, never
// an implicit answer. A required field must still be supplied.
type Field struct {
	ID       string        `json:"id" required:"true"`
	Prompt   string        `json:"prompt" required:"true"`
	Required bool          `json:"required" required:"true"`
	Kind     FieldKind     `json:"kind" required:"true"`
	Choice   *ChoiceField  `json:"choice,omitempty"`
	Text     *TextField    `json:"text,omitempty"`
	Number   *NumberField  `json:"number,omitempty"`
	Boolean  *BooleanField `json:"boolean,omitempty"`
	Default  *FieldAnswer  `json:"default,omitempty"`
}

func (f Field) valid() bool {
	if !validRequestID(f.ID) || f.Prompt == "" || !validText(f.Prompt, RequestLimit) ||
		payloads(f.Choice != nil, f.Text != nil, f.Number != nil, f.Boolean != nil) != 1 {
		return false
	}
	switch f.Kind {
	case FieldChoice:
		if f.Choice == nil || !f.Choice.valid() {
			return false
		}
	case FieldText:
		if f.Text == nil {
			return false
		}
	case FieldNumber:
		if f.Number == nil {
			return false
		}
	case FieldBoolean:
		if f.Boolean == nil {
			return false
		}
	default:
		return false
	}
	d := f.Default
	return d == nil || f.Fits(*d) &&
		(d.Choice == nil || d.Choice.Note == "" && len(d.Choice.Attachments) == 0) &&
		(d.Text == nil || len(d.Text.Attachments) == 0)
}

// Fits checks the typed field boundary. Provider-specific bounds are checked
// by the worker's adapter before the answer can win.
func (f Field) Fits(a FieldAnswer) bool {
	if a.Kind != f.Kind || !a.valid() {
		return false
	}
	switch f.Kind {
	case FieldChoice:
		q, c := f.Choice, a.Choice
		if q == nil || c.Other != "" && !q.Other || c.Note != "" && !q.Note ||
			len(c.Attachments) != 0 && !q.Attachments {
			return false
		}
		count := len(c.Chosen)
		if c.Other != "" {
			count++
		}
		if !q.Multi && count != 1 {
			return false
		}
		for _, id := range c.Chosen {
			found := false
			for _, choice := range q.Choices {
				if choice.ID == id {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		return true
	case FieldText:
		return f.Text != nil && (len(a.Text.Attachments) == 0 || f.Text.Attachments)
	case FieldNumber:
		return f.Number != nil && (!f.Number.Integer || !strings.ContainsAny(a.Number.Value, ".eE"))
	case FieldBoolean:
		return f.Boolean != nil
	default:
		return false
	}
}

// ChoiceField offers Choices, one or Multi. Other admits free text beside
// them, and Secret makes that text secret. Note admits a note. Attachments
// admits files (A16).
type ChoiceField struct {
	Choices     []Choice `json:"choices" required:"true"`
	Multi       bool     `json:"multi" required:"true"`
	Other       bool     `json:"other" required:"true"`
	Secret      bool     `json:"secret" required:"true"`
	Note        bool     `json:"note" required:"true"`
	Attachments bool     `json:"attachments" required:"true"`
}

func (c ChoiceField) valid() bool {
	if len(c.Choices) == 0 || c.Secret && !c.Other {
		return false
	}
	ids := map[string]bool{}
	for _, choice := range c.Choices {
		if !validRequestID(choice.ID) || ids[choice.ID] || choice.Label == "" || !validLine(choice.Label, ChoiceLabelLimit) ||
			!validText(choice.Description, RequestLimit) {
			return false
		}
		ids[choice.ID] = true
	}
	return true
}

// Choice is one offered value; the adapter maps its id back to the native
// value.
type Choice struct {
	ID          string `json:"id" required:"true"`
	Label       string `json:"label" required:"true"`
	Description string `json:"description,omitempty"`
}

// TextField takes free text. Attachments admits files (A16).
type TextField struct {
	Secret      bool `json:"secret" required:"true"`
	Attachments bool `json:"attachments" required:"true"`
}

type NumberField struct {
	Integer bool `json:"integer" required:"true"`
}

type BooleanField struct{}

type AnswerKind string

const (
	AnswerOption AnswerKind = "option"
	AnswerFields AnswerKind = "fields"
)

// Answer is one action on one request: an option (an approval's option or a
// question's exit, with a note only where that option allows one) or the
// question's fields, keyed by field id, possibly none. Before it journals the
// action as the winner, the worker checks the answer against the request and
// against every check the request's adapter makes on native values (an mcp
// schema's bounds and patterns, a text field standing in for choices), and
// refuses a misfit as invalid, naming the first field that fails. An answer
// that fits is never refused later. Clients mint a fresh action per answer
// and never resend it: they observe it.
//
// skid answer (§3, A4); --json prints an OrchestrationEnvelope:
//   - SESSION_REF, the conversation's saved reference (s2.…) as skid read
//     takes it, prints result AnswerListing.
//   - REQUEST_REF --option ID [--note TEXT] sends an approval's option or a
//     question's exit (skip, decline, cancel).
//   - REQUEST_REF --stdin [--attach FIELD=PATH]... sends fields: stdin is
//     exactly the FieldAnswers object without attachments, and each --attach
//     appends one file, in flag order, to FIELD's answer, which stdin must
//     hold. The cli validates only the merged answer, so a text field answered
//     by files alone is {"kind":"text","text":{"value":""}} on stdin.
//   - REQUEST_REF --observe prints the action's receipt.
//   - QUESTION_REF --stdin [--attach PATH]... answers a message question as
//     today, minus responseMode: stdin {"decision", "mode"?, "fields"?:
//     [{"ordinal", "values", "attachmentCount"?}]}, files in field order.
//     QUESTION_REF --observe prints its MessageQuestionReceipt.
//   - Sends and observes take --id KEY, the scoped key
//     <storeIncarnation>.<action>, whose incarnation must be the host's store.
//     --json requires it; otherwise a send without --id mints one and prints
//     the observe command first. --use-selected-login rides on a send to an
//     antigravity stock-login session.
//   - Before sending, the cli reads the host's advertisement and fails
//     RequestsUnsupported without RequestsCapability, as it does when the
//     session's worker lacks it; the listing is never silently empty.
//   - A request send or observe prints result Receipt, or error {code,
//     dispatch, ref}: a request failure code with dispatch not_sent, or
//     RequestReplyLost with dispatch unknown and the request ref, after which
//     the caller observes.
//   - Exit status is 0 for a listing and for a responded receipt, else 1: on
//     an observe, recorded and writing mean check again.
type Answer struct {
	Handle string        `json:"handle" required:"true"`
	Action string        `json:"action" required:"true"`
	Kind   AnswerKind    `json:"kind" required:"true"`
	Option *OptionAnswer `json:"option,omitempty"`
	Fields *FieldAnswers `json:"fields,omitempty"`
}

type OptionAnswer struct {
	ID   string `json:"id" required:"true"`
	Note string `json:"note,omitempty"`
}

// FieldAnswers maps field ids to answers. Optional fields may be absent, and
// so may every field.
type FieldAnswers map[string]FieldAnswer

func (a Answer) Valid() bool {
	if !ValidUUID(a.Handle) || !ValidUUID(a.Action) || payloads(a.Option != nil, a.Fields != nil) != 1 {
		return false
	}
	switch a.Kind {
	case AnswerOption:
		return a.Option != nil && validRequestID(a.Option.ID) && validData(a.Option.Note, ReviewTextLimit)
	case AnswerFields:
		return a.Fields != nil && *a.Fields != nil && a.Fields.valid()
	default:
		return false
	}
}

func (fields FieldAnswers) valid() bool {
	text, files, images := 0, 0, 0
	for id, field := range fields {
		if !validRequestID(id) || !field.valid() {
			return false
		}
		var attachments []ReviewAttachment
		switch {
		case field.Choice != nil:
			text += len(field.Choice.Other) + len(field.Choice.Note)
			attachments = field.Choice.Attachments
		case field.Text != nil:
			text += len(field.Text.Value)
			attachments = field.Text.Attachments
		}
		for _, attachment := range attachments {
			files++
			if attachment.Kind == "image" {
				images += attachment.Length
			}
		}
	}
	return text <= ReviewTextLimit && files <= QuestionAttachmentCount && images <= QuestionImagesTotalLimit
}

// FieldAnswer answers one field; its kind is the field's. A choice answer
// names choice ids in byte order, other text, or both where the field is
// multi; a single choice takes exactly one of one id or other text. An empty
// text or multi choice is distinct from no field. A number is a JSON literal,
// without fraction or exponent for an integer field. Choice and text answers
// carry files (AttachmentQuestion).
type FieldAnswer struct {
	Kind    FieldKind      `json:"kind" required:"true"`
	Choice  *ChoiceAnswer  `json:"choice,omitempty"`
	Text    *TextAnswer    `json:"text,omitempty"`
	Number  *NumberAnswer  `json:"number,omitempty"`
	Boolean *BooleanAnswer `json:"boolean,omitempty"`
}

type ChoiceAnswer struct {
	Chosen      []string           `json:"chosen,omitempty"`
	Other       string             `json:"other,omitempty"`
	Note        string             `json:"note,omitempty"`
	Attachments []ReviewAttachment `json:"attachments,omitempty"`
}

type TextAnswer struct {
	Value       string             `json:"value" required:"true"`
	Attachments []ReviewAttachment `json:"attachments,omitempty"`
}

type NumberAnswer struct {
	Value string `json:"value" required:"true"`
}

type BooleanAnswer struct {
	Value bool `json:"value" required:"true"`
}

func (f FieldAnswer) valid() bool {
	if payloads(f.Choice != nil, f.Text != nil, f.Number != nil, f.Boolean != nil) != 1 {
		return false
	}
	switch f.Kind {
	case FieldChoice:
		c := f.Choice
		if c == nil || len(c.Chosen) == 0 && c.Other == "" && (c.Note != "" || len(c.Attachments) != 0) || !validData(c.Other, ReviewTextLimit) ||
			!validData(c.Note, ReviewTextLimit) || !validQuestionFiles(c.Attachments) {
			return false
		}
		for i, id := range c.Chosen {
			if !validRequestID(id) || i > 0 && c.Chosen[i-1] >= id {
				return false
			}
		}
		return true
	case FieldText:
		t := f.Text
		return t != nil && validData(t.Value, ReviewTextLimit) &&
			validQuestionFiles(t.Attachments)
	case FieldNumber:
		return f.Number != nil && validNumber(f.Number.Value)
	case FieldBoolean:
		return f.Boolean != nil
	default:
		return false
	}
}

type answerDocument Answer

func (a Answer) MarshalJSON() ([]byte, error) {
	if !a.Valid() {
		return nil, errRequests
	}
	return EncodeJSON(answerDocument(a))
}

func (a *Answer) UnmarshalJSON(data []byte) error {
	var doc answerDocument
	if err := strictjson.Decode(data, &doc); err != nil {
		return err
	}
	if !Answer(doc).Valid() {
		return errRequests
	}
	*a = Answer(doc)
	return nil
}

// RequestAnswerDigest is the lowercase hex sha256 of the answer's canonical
// encoding with its free text emptied: every note, text value and choice other
// text. It depends on the answer alone, so a writer computes it for any
// action, and it never derives from a secret. Two answers that differ only in
// free text share a digest.
func RequestAnswerDigest(a Answer) string {
	if a.Option != nil {
		option := *a.Option
		option.Note = ""
		a.Option = &option
	}
	if a.Fields != nil {
		fields := FieldAnswers{}
		for id, field := range *a.Fields {
			switch {
			case field.Choice != nil:
				choice := *field.Choice
				choice.Other, choice.Note = "", ""
				field.Choice = &choice
			case field.Text != nil:
				text := *field.Text
				text.Value = ""
				field.Text = &text
			}
			fields[id] = field
		}
		a.Fields = &fields
	}
	encoded, _ := EncodeJSON(answerDocument(a)) // plain data always encodes
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// ReceiptState is an action's journal state (§6). Recorded and writing are
// transient: observe again later. Every other state is final, and a client
// drops its journal entry on one. Void and refused both mean the action never
// won: one action may read void from the journal alone and refused/ended once
// a later binding journals its late arrival.
type ReceiptState string

const (
	ReceiptRecorded  ReceiptState = "recorded"  // the action won; the native write has not begun
	ReceiptWriting   ReceiptState = "writing"   // the native write has begun
	ReceiptResponded ReceiptState = "responded" // the native response was written; what follows it (claude's guidance after an allow with a note) lies outside the action
	ReceiptClosed    ReceiptState = "closed"    // the request ended first; the provider heard nothing
	ReceiptUnknown   ReceiptState = "unknown"   // the write was interrupted; it may have reached the provider
	ReceiptRefused   ReceiptState = "refused"   // the worker saw the action and didn't apply it
	ReceiptVoid      ReceiptState = "void"      // observed before the worker saw it; it can never win
)

func (s ReceiptState) Final() bool {
	switch s {
	case ReceiptResponded, ReceiptClosed, ReceiptUnknown, ReceiptRefused, ReceiptVoid:
		return true
	case ReceiptRecorded, ReceiptWriting:
		return false
	default:
		return false
	}
}

// won reports the states of an action that won its request (the model's Won).
func (s ReceiptState) won() bool {
	switch s {
	case ReceiptRecorded, ReceiptWriting, ReceiptResponded, ReceiptClosed, ReceiptUnknown:
		return true
	default:
		return false
	}
}

// ReceiptReason qualifies closed (withdrawn, ended) and refused (all four).
type ReceiptReason string

const (
	ReasonSettled   ReceiptReason = "settled"   // another action won the request
	ReasonWithdrawn ReceiptReason = "withdrawn" // the provider cancelled the request or the turn ended
	ReasonEnded     ReceiptReason = "ended"     // the handle isn't in the current binding: a rebind or restart ended it, or it never was
	ReasonInvalid   ReceiptReason = "invalid"   // the answer doesn't fit the request
)

// Receipt is the worker's account of one action; it never rewrites the
// action's handle or actor. Actor is who sent the action, or who observed it
// void. Field is the first field an invalid answer fails, when the misfit is a
// field's. Winner names the action that won a request this one lost.
//
// A client journals an action before sending it: the route (machine and
// conversation), the handle, the action id, display.summary and, for an option
// answer, the chosen option's id, kind and label. It may keep a snapshot of
// the Request. It never persists a field value, and never a secret field's
// value in any store, drafts included. It keeps the card it acted on, from
// that entry, until it has painted the action's final receipt and the person
// has moved away, whatever the page says, since the request leaves the page as
// soon as an action wins it. The kept card holds its painted place among the
// requests, takes no decision keys, and doesn't make the draft's foot read
// "shift+tab answer" (amending §3, which keeps the card until the provider
// closes it).
//
// What a client says is a function of the receipt alone (§8.5, one table for
// tui, phone and cli; the words are the provider designers'):
//   - recorded, writing: sending, with its option;
//   - responded: sent, with its option; no other state says sent;
//   - closed or refused, withdrawn: withdrawn, not sent;
//   - closed or refused, ended: not sent, the session restarted;
//   - unknown: it may have reached the provider;
//   - refused, settled: already answered on the winner's device or by its
//     name, with the winner's option label when it has one;
//   - refused, invalid: not sent, naming the field when there is one;
//   - void: not sent.
//
// A call with no receipt (RequestReplyLost) is a different thing: the reply
// was lost, and the client offers to check.
//
// The gateway stamps actors (A15) from the authenticated fleet member and the
// AnswerOrigin, passing each name through RequestName:
//   - a device origin from a computer: owner, device desktop, named by the
//     machine's fleet display name;
//   - a device origin from a phone: owner, device phone, no name;
//   - a cli origin with a verified peer: author, device computer, named by the
//     peer session's sender;
//   - a cli origin without one: author, device computer, "cli on <machine
//     display name>".
type Receipt struct {
	Action string        `json:"action" required:"true"`
	Handle string        `json:"handle" required:"true"`
	State  ReceiptState  `json:"state" required:"true"`
	Reason ReceiptReason `json:"reason,omitempty"`
	Field  string        `json:"field,omitempty"`
	Winner *Winner       `json:"winner,omitempty"`
	Actor  ReviewActor   `json:"actor" required:"true"`
}

func (r Receipt) Valid() bool {
	if !ValidUUID(r.Action) || !ValidUUID(r.Handle) || !validRequestActor(r.Actor) ||
		r.Field != "" && (r.Reason != ReasonInvalid || !validRequestID(r.Field)) {
		return false
	}
	switch r.State {
	case ReceiptRecorded, ReceiptWriting, ReceiptResponded, ReceiptUnknown, ReceiptVoid:
		return r.Reason == "" && r.Winner == nil
	case ReceiptClosed:
		return (r.Reason == ReasonWithdrawn || r.Reason == ReasonEnded) && r.Winner == nil
	case ReceiptRefused:
		switch r.Reason {
		case ReasonSettled:
			return r.Winner != nil && r.Winner.valid() && r.Winner.Action != r.Action
		case ReasonWithdrawn, ReasonEnded, ReasonInvalid:
			return r.Winner == nil
		default:
			return false
		}
	default:
		return false
	}
}

type requestReceiptDocument Receipt

func (r Receipt) MarshalJSON() ([]byte, error) {
	if !r.Valid() {
		return nil, errRequests
	}
	return EncodeJSON(requestReceiptDocument(r))
}

func (r *Receipt) UnmarshalJSON(data []byte) error {
	var doc requestReceiptDocument
	if err := strictjson.Decode(data, &doc); err != nil {
		return err
	}
	if !Receipt(doc).Valid() {
		return errRequests
	}
	*r = Receipt(doc)
	return nil
}

// Winner is the action that won, so a client can say what happened after the
// request has left the page. Option is the option it took; a question answered
// by its fields has none.
type Winner struct {
	Action string        `json:"action" required:"true"`
	Actor  ReviewActor   `json:"actor" required:"true"`
	Option *WinnerOption `json:"option,omitempty"`
}

type WinnerOption struct {
	ID    string     `json:"id" required:"true"`
	Kind  OptionKind `json:"kind" required:"true"`
	Label string     `json:"label" required:"true"`
}

func (w Winner) valid() bool {
	o := w.Option
	return ValidUUID(w.Action) && validRequestActor(w.Actor) &&
		(o == nil || validRequestID(o.ID) && o.Kind.valid() && o.Label != "" && validLine(o.Label, ChoiceLabelLimit))
}

// A harness stamps only an automatic answer inside the worker.
func validRequestActor(a ReviewActor) bool {
	switch {
	case a.Kind == ReviewOwner && a.Device == "phone":
		return a.Name == ""
	case a.Kind == ReviewHarness:
		return a.Device == "" && a.Name == "skid standing grant"
	case a.Kind == ReviewOwner && a.Device == "desktop", a.Kind == ReviewAuthor && a.Device == "computer":
		return validName(a.Name)
	default:
		return false
	}
}

// RequestName makes a non-empty stamped or summarized name valid: each
// displaytext.ReplacedOnDisplay rune becomes a space, and a name over
// NameLimit is cut at a rune boundary to end in "…". The gateway passes every
// actor name through it, and the worker every PendingRequest summary and
// requester.
func RequestName(s string) string {
	s = displaytext.SingleLine(s)
	if len(s) <= NameLimit {
		return s
	}
	cut := NameLimit - len("…")
	for !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// RequestJournalFiles names a conversation's requests journal and its lock in
// managedworker.ResultDirectory; thread is the conversation's app thread, as
// the worker's status names it.
//
// The journal is append-only: one canonical RequestJournalEntry and a newline
// per transition, written and fsynced before the step it records. A writer
// waits for an exclusive flock on the lock file and holds it until it exits.
// It reads the journal, settles its predecessors' transient entries (recorded
// becomes closed/ended, writing becomes unknown) and compacts the journal to
// one line per action by atomic replace, all before it reports any state but
// starting, so the gateway never resolves a writer that can't serve. Entries
// are never pruned: a forgotten action would read void, though it may have
// won. Only client actions are journaled, so it grows at the rate people and
// agents answer. After an action's final line, and after end_binding settles a
// binding's transient actions, the writer appends nothing more for it.
//
// A journal the writer can't read (ReadRequestJournal refuses it) or append
// to stops the writer as a crash does: it exits naming the journal's path and
// leaves the file as evidence, so the session reads failed until the owner
// moves the file aside, knowing every action in it then reads void.
//
// When no writer took the call, the gateway answers request-observe from the
// journal alone, and only while it holds the lock itself, taken without
// blocking and released after the read: recorded reads closed/ended, writing
// reads unknown, and an absent action reads void, unjournaled, which is safe
// because no writer is live and every later binding refuses the handle with
// ended. A held lock means a live writer, and the observe fails with
// RequestWriterUnavailable.
func RequestJournalFiles(thread string) (journal, lock string) {
	sum := sha256.Sum256([]byte(thread))
	name := "requests-" + hex.EncodeToString(sum[:])
	return name + ".ndjson", name + ".lock"
}

// RequestJournalEntry is one journal line. Answer is the action's
// RequestAnswerDigest, by which the writer recognises a repeat; a void entry
// has none. The journal holds no field value.
type RequestJournalEntry struct {
	Receipt Receipt `json:"receipt" required:"true"`
	Answer  string  `json:"answer,omitempty"`
}

func (e RequestJournalEntry) Valid() bool {
	void := e.Receipt.State == ReceiptVoid
	return e.Receipt.Valid() && void == (e.Answer == "") && (void || ValidSHA256(e.Answer))
}

// ReadRequestJournal replays a journal into its entries by action: an action's
// last line is its state. It ignores a final line without its newline, a torn
// append. It refuses an invalid line; a line that changes an action's handle,
// actor or answer, or moves it other than recorded to writing or closed and
// writing to responded or unknown; a second winner on a handle; and a settled
// receipt whose winner isn't its handle's winner, actor included.
func ReadRequestJournal(data []byte) (map[string]RequestJournalEntry, error) {
	entries := map[string]RequestJournalEntry{}
	for raw := range bytes.Lines(data) {
		line, complete := bytes.CutSuffix(raw, []byte("\n"))
		if !complete {
			break
		}
		var e RequestJournalEntry
		if err := strictjson.Decode(line, &e); err != nil || !e.Valid() {
			return nil, errRequests
		}
		if prior, ok := entries[e.Receipt.Action]; ok {
			p, r := prior.Receipt, e.Receipt
			moves := p.State == ReceiptRecorded && (r.State == ReceiptWriting || r.State == ReceiptClosed) ||
				p.State == ReceiptWriting && (r.State == ReceiptResponded || r.State == ReceiptUnknown)
			if p.Handle != r.Handle || p.Actor != r.Actor || prior.Answer != e.Answer || !moves {
				return nil, errRequests
			}
		}
		entries[e.Receipt.Action] = e
	}
	winners := map[string]Receipt{}
	for _, e := range entries {
		if e.Receipt.State.won() {
			if _, taken := winners[e.Receipt.Handle]; taken {
				return nil, errRequests
			}
			winners[e.Receipt.Handle] = e.Receipt
		}
	}
	for _, e := range entries {
		if w := e.Receipt.Winner; w != nil {
			won, ok := winners[e.Receipt.Handle]
			if !ok || won.Action != w.Action || won.Actor != w.Actor {
				return nil, errRequests
			}
		}
	}
	return entries, nil
}

type OriginKind string

const (
	OriginDevice OriginKind = "device" // a person's gesture in a skid client's card
	OriginCLI    OriginKind = "cli"    // skid answer
)

// AnswerOrigin is the client's claim about how an answer or observe was made.
// A phone is always a device.
type AnswerOrigin struct {
	Kind   OriginKind    `json:"kind" required:"true"`
	Device *DeviceOrigin `json:"device,omitempty"`
	CLI    *CLIOrigin    `json:"cli,omitempty"`
}

type DeviceOrigin struct{}

// CLIOrigin: Peer names the skid session the cli runs in, when it runs in one.
// SelectedLogin is the person's --use-selected-login claim on a send:
// antigravity's stock-login sessions take answers only from a device or from a
// cli with it.
type CLIOrigin struct {
	Peer          *ReviewPeerOrigin `json:"peer,omitempty"`
	SelectedLogin bool              `json:"selectedLogin,omitempty"`
}

func (o AnswerOrigin) valid() bool {
	if payloads(o.Device != nil, o.CLI != nil) != 1 {
		return false
	}
	switch o.Kind {
	case OriginDevice:
		return o.Device != nil
	case OriginCLI:
		return o.CLI != nil && (o.CLI.Peer == nil || ValidPeerForeground(o.CLI.Peer.Foreground))
	default:
		return false
	}
}

// RequestAnswer is the request-answer route's body.
type RequestAnswer struct {
	Answer Answer       `json:"answer" required:"true"`
	Origin AnswerOrigin `json:"origin" required:"true"`
}

func (r RequestAnswer) Valid() bool { return r.Answer.Valid() && r.Origin.valid() }

// RequestObserve is the request-observe route's body; an observe makes no
// selected-login claim.
type RequestObserve struct {
	Handle string       `json:"handle" required:"true"`
	Action string       `json:"action" required:"true"`
	Origin AnswerOrigin `json:"origin" required:"true"`
}

func (r RequestObserve) Valid() bool {
	return ValidUUID(r.Handle) && ValidUUID(r.Action) && r.Origin.valid() && (r.Origin.CLI == nil || !r.Origin.CLI.SelectedLogin)
}

// RequestAnswerCall is the request-answer socket call, with the actor the
// gateway stamped. The worker reads a call of at most RequestCallLimit bytes
// and replies with one RequestReply.
type RequestAnswerCall struct {
	Op     string      `json:"op" required:"true"`
	Answer Answer      `json:"answer" required:"true"`
	Actor  ReviewActor `json:"actor" required:"true"`
}

func (c RequestAnswerCall) Valid() bool {
	return c.Op == RequestAnswerOp && c.Answer.Valid() && validRequestActor(c.Actor)
}

// RequestObserveCall is the request-observe socket call; Actor stamps a void
// entry. The worker replies as to RequestAnswerCall.
type RequestObserveCall struct {
	Op     string      `json:"op" required:"true"`
	Handle string      `json:"handle" required:"true"`
	Action string      `json:"action" required:"true"`
	Actor  ReviewActor `json:"actor" required:"true"`
}

func (c RequestObserveCall) Valid() bool {
	return c.Op == RequestObserveOp && ValidUUID(c.Handle) && ValidUUID(c.Action) && validRequestActor(c.Actor)
}

type ReplyKind string

const (
	ReplyReceipt ReplyKind = "receipt"
	ReplyError   ReplyKind = "error"
)

// RequestReply is the worker's reply to either call, within ReceiptLimit: the
// action's Receipt, or a RequestCallError for a call it did not journal.
type RequestReply struct {
	Kind    ReplyKind         `json:"kind" required:"true"`
	Receipt *Receipt          `json:"receipt,omitempty"`
	Error   *RequestCallError `json:"error,omitempty"`
}

func (r RequestReply) Valid() bool {
	if payloads(r.Receipt != nil, r.Error != nil) != 1 {
		return false
	}
	switch r.Kind {
	case ReplyReceipt:
		return r.Receipt != nil && r.Receipt.Valid()
	case ReplyError:
		return r.Error != nil && r.Error.Valid()
	default:
		return false
	}
}

type requestReplyDocument RequestReply

func (r RequestReply) MarshalJSON() ([]byte, error) {
	if !r.Valid() {
		return nil, errRequests
	}
	return EncodeJSON(requestReplyDocument(r))
}

func (r *RequestReply) UnmarshalJSON(data []byte) error {
	var doc requestReplyDocument
	if err := strictjson.Decode(data, &doc); err != nil {
		return err
	}
	if !RequestReply(doc).Valid() {
		return errRequests
	}
	*r = RequestReply(doc)
	return nil
}

type CallErrorState string

const (
	CallInvalid CallErrorState = "invalid" // the call doesn't decode or validate
	CallReused  CallErrorState = "reused"  // its action is journaled with another answer or handle
)

// RequestCallError says why the worker did not journal a call. The gateway
// maps invalid to RequestInvalid and reused to RequestReused.
type RequestCallError struct {
	State CallErrorState `json:"state" required:"true"`
}

func (e RequestCallError) Valid() bool { return e.State == CallInvalid || e.State == CallReused }

// RequestRef addresses one request across hosts as request/<saved>/<handle>,
// where <saved> is the conversation's canonical s2. reference. JSON carries
// the string. Composing it from a saved address and a handle equals copying it
// from a listing or a wait.
type RequestRef struct {
	Conversation SavedAddress
	Handle       string
}

func (r RequestRef) Ref() (string, error) {
	if !ValidUUID(r.Handle) {
		return "", errRequests
	}
	saved, err := EncodeLifecycleReference(r.Conversation)
	if err != nil {
		return "", err
	}
	return "request/" + saved + "/" + r.Handle, nil
}

func (r RequestRef) Valid() bool {
	_, err := r.Ref()
	return err == nil
}

func ParseRequestRef(value string) (RequestRef, error) {
	tail, ok := strings.CutPrefix(value, "request/")
	saved, handle, found := strings.Cut(tail, "/")
	if !ok || !found || !ValidUUID(handle) {
		return RequestRef{}, errRequests
	}
	ref, err := DecodeLifecycleReference(saved)
	address, isSaved := ref.(SavedAddress)
	if err != nil || !isSaved {
		return RequestRef{}, errRequests
	}
	return RequestRef{address, handle}, nil
}

func (r RequestRef) MarshalJSON() ([]byte, error) {
	ref, err := r.Ref()
	if err != nil {
		return nil, err
	}
	return EncodeJSON(ref)
}

func (r *RequestRef) UnmarshalJSON(data []byte) error {
	var text string
	if err := strictjson.Decode(data, &text); err != nil {
		return err
	}
	ref, err := ParseRequestRef(text)
	if err != nil {
		return err
	}
	*r = ref
	return nil
}

// PendingRequest is the status-sized summary of the oldest open request.
// Summary is RequestName of its display.summary and Requester RequestName of
// its requester's label. agentcontrol maps an approval to
// InteractionPermission and a question to InteractionQuestion. Message
// questions never appear here.
type PendingRequest struct {
	Handle    string      `json:"handle" required:"true"`
	Kind      RequestKind `json:"kind" required:"true"`
	Summary   string      `json:"summary" required:"true"`
	Requester string      `json:"requester" required:"true"`
}

func (p PendingRequest) Valid() bool {
	return ValidUUID(p.Handle) && (p.Kind == RequestApproval || p.Kind == RequestQuestion) &&
		validName(p.Summary) && validName(p.Requester)
}

// RequestDecision names one open request for the notifier and the phone. It
// replaces PendingDecision in TerminalStatus.Decision, attention.Session and
// the phone's notification extras, under a new key there. The notifier's
// state file moves to observer format 3: the notifier reads a format-2 file
// with each record's cause dropped, the only member holding a PendingDecision,
// keeps the rest, and never fails on one. Summary and Requester are the
// PendingRequest's, so the notification can show them (§3); clients cut them
// to fit.
type RequestDecision struct {
	Account   string `json:"account" required:"true"`
	Thread    string `json:"thread" required:"true"`
	Handle    string `json:"handle" required:"true"`
	Summary   string `json:"summary" required:"true"`
	Requester string `json:"requester" required:"true"`
}

func (d RequestDecision) Valid() bool {
	return ValidSHA256(d.Account) && ValidReviewWorkID(d.Thread) && ValidUUID(d.Handle) &&
		validName(d.Summary) && validName(d.Requester)
}

type AttachmentQuestionKind string

const (
	AttachmentRequest         AttachmentQuestionKind = "request"
	AttachmentMessageQuestion AttachmentQuestionKind = "message_question"
)

// AttachmentQuestion is the question a staged file answers: a native question
// request's field (A16), or a message question. A staged file without one
// belongs to an ordinary input.
type AttachmentQuestion struct {
	Kind            AttachmentQuestionKind `json:"kind" required:"true"`
	Request         *RequestFile           `json:"request,omitempty"`
	MessageQuestion *MessageQuestionFile   `json:"message_question,omitempty"`
}

func (q AttachmentQuestion) Valid() bool {
	if payloads(q.Request != nil, q.MessageQuestion != nil) != 1 {
		return false
	}
	switch q.Kind {
	case AttachmentRequest:
		return q.Request != nil && ValidUUID(q.Request.Handle) && validRequestID(q.Request.Field)
	case AttachmentMessageQuestion:
		return q.MessageQuestion != nil && ValidUUID(q.MessageQuestion.ID)
	default:
		return false
	}
}

// RequestFile keys a native question file by request and field. Its stage and
// manifest carry the epoch of the page that listed the request. An answer's
// files upload as <action>/<index>, index counting across the canonical
// answer: fields in id order, then each field's files in order. The gateway
// stages without checking the handle. The worker refuses as invalid an answer
// whose staged manifests don't name its handle and the field each file rides
// on, or whose field takes no files; it ignores the epoch, since the handle
// names its binding.
type RequestFile struct {
	Handle string `json:"handle" required:"true"`
	Field  string `json:"field" required:"true"`
}

// MessageQuestionFile keys a message question's file by its group id; its
// files upload as today, concatenated in field order.
type MessageQuestionFile struct {
	ID string `json:"id" required:"true"`
}

// Awaiting is what a session awaits answers to: its open requests, oldest
// raise first, then its open message questions, oldest first. Requests are the
// current writer binding's, from raise until an action wins one or it is
// withdrawn; their encoding fits RequestsLimit, and a request that doesn't fit
// waits, unlisted, until an older one leaves. A message question is listed
// while it has no status; once it has one, it shows in the transcript only
// (ReviewBlock.messageQuestion). Handles and ids are unique. Any change to
// Awaiting changes the page's revision.
//
// Unshown counts the elements a decoder dropped on the way: the gateway, a go
// client and kotlin each drop an element that doesn't validate (with a log
// line) or repeats a handle or id, and add it to Unshown, so one bad element
// never makes the rest unreadable. Clients show a nonzero Unshown as a
// recovery row, "a request can't be shown · see the gateway log", and wait
// reports it (needsAnswer).
//
// In the pending order (O6), open message questions follow requests. Only
// requests make the draft's foot read "shift+tab answer".
type Awaiting struct {
	Requests         []Request         `json:"requests,omitempty"`
	MessageQuestions []MessageQuestion `json:"messageQuestions,omitempty"`
	Unshown          int               `json:"unshown,omitempty"`
	Drops            []AwaitingDrop    `json:"-"`
}

// AwaitingDrop names the invalid array slot without retaining provider data.
type AwaitingDrop struct {
	List, Reason string
	Index        int
}

func (a Awaiting) IsZero() bool {
	return len(a.Requests) == 0 && len(a.MessageQuestions) == 0 && a.Unshown == 0
}

func (a Awaiting) Valid() bool {
	handles, ids := map[string]bool{}, map[string]bool{}
	for _, r := range a.Requests {
		if !r.Valid() || handles[r.Handle] {
			return false
		}
		handles[r.Handle] = true
	}
	for _, q := range a.MessageQuestions {
		if !q.Valid() || q.Status != "" || ids[q.ID] {
			return false
		}
		ids[q.ID] = true
	}
	encoded, err := EncodeJSON(a.Requests)
	return a.Unshown >= 0 && err == nil && len(encoded) <= RequestsLimit
}

// UnmarshalJSON keeps each valid element and counts each one it drops into
// Unshown. Null is empty; only a malformed Awaiting object fails.
func (a *Awaiting) UnmarshalJSON(data []byte) error {
	if bytes.Equal(data, []byte("null")) {
		*a = Awaiting{}
		return nil
	}
	var doc struct {
		Requests         []json.RawMessage `json:"requests"`
		MessageQuestions []json.RawMessage `json:"messageQuestions"`
		Unshown          int               `json:"unshown"`
	}
	// Check the envelope here and each element at its own decoder. Checking
	// duplicates recursively at the envelope would reject every sibling of a
	// request with an ambiguous member.
	decoder := json.NewDecoder(bytes.NewReader(data))
	if start, err := decoder.Token(); err != nil || start != json.Delim('{') {
		return errRequests
	}
	seen := map[string]bool{}
	for decoder.More() {
		token, err := decoder.Token()
		name, ok := token.(string)
		if err != nil || !ok || seen[name] {
			return errRequests
		}
		seen[name] = true
		switch name {
		case "requests":
			err = decoder.Decode(&doc.Requests)
		case "messageQuestions":
			err = decoder.Decode(&doc.MessageQuestions)
		case "unshown":
			err = decoder.Decode(&doc.Unshown)
		default:
			return errRequests
		}
		if err != nil {
			return errRequests
		}
	}
	if end, err := decoder.Token(); err != nil || end != json.Delim('}') || doc.Unshown < 0 ||
		len(bytes.TrimSpace(data[decoder.InputOffset():])) != 0 {
		return errRequests
	}
	out := Awaiting{Unshown: doc.Unshown}
	drop := func(list, reason string, index int) {
		out.Drops = append(out.Drops, AwaitingDrop{List: list, Reason: reason, Index: index})
	}
	handles, ids := map[string]bool{}, map[string]bool{}
	for i, raw := range doc.Requests {
		var r Request
		switch {
		case r.UnmarshalJSON(raw) != nil:
			drop("requests", "invalid", i)
			continue
		case handles[r.Handle]:
			drop("requests", "repeated_handle", i)
			continue
		}
		handles[r.Handle] = true
		out.Requests = append(out.Requests, r)
	}
	for i, raw := range doc.MessageQuestions {
		var q MessageQuestion
		switch {
		case strictjson.Decode(raw, &q) != nil || !q.Valid() || q.Status != "":
			drop("messageQuestions", "invalid", i)
			continue
		case ids[q.ID]:
			drop("messageQuestions", "repeated_id", i)
			continue
		}
		ids[q.ID] = true
		out.MessageQuestions = append(out.MessageQuestions, q)
	}
	out.Unshown += len(out.Drops)
	if out.Unshown < 0 {
		return errRequests
	}
	*a = out
	return nil
}

// MessageQuestionState is a message question's delivery state, as its status
// and as its receipt's state.
type MessageQuestionState string

const (
	MessageQuestionSent       MessageQuestionState = "sent"
	MessageQuestionSuperseded MessageQuestionState = "superseded"
	MessageQuestionRemoved    MessageQuestionState = "removed"
	MessageQuestionClaimed    MessageQuestionState = "claimed"
	MessageQuestionQueued     MessageQuestionState = "queued"
	MessageQuestionDismissed  MessageQuestionState = "dismissed"
	MessageQuestionRefused    MessageQuestionState = "refused"
	MessageQuestionUnknown    MessageQuestionState = "unknown"
)

// MessageQuestion is a codex agent message that asks an ordered group of
// questions (A6). It never blocks the provider, survives writer epochs, and is
// answered by an ordinary note through the gateway's review store. It keeps
// its old keys minus kind and responseMode, and its refusal reason is now
// reason. Status, answers, answerRoot and reason are the gateway's projection
// of the review store; an open question has none of them.
type MessageQuestion struct {
	ID                string                 `json:"id" required:"true"`
	WorkID            string                 `json:"workId" required:"true"`
	Message           string                 `json:"message" required:"true"`
	Fields            []ReviewQuestionField  `json:"fields" required:"true"`
	AllowsAttachments bool                   `json:"allowsAttachments,omitempty"`
	Status            MessageQuestionState   `json:"status,omitempty"`
	Answers           []ReviewQuestionAnswer `json:"answers,omitempty"`
	AnswerRoot        string                 `json:"answerRoot,omitempty"`
	Reason            string                 `json:"reason,omitempty"`
}

func (q MessageQuestion) Valid() bool {
	if !ValidUUID(q.ID) || !ValidReviewWorkID(q.WorkID) || q.Message == "" || len(q.Fields) == 0 ||
		len(q.Answers) != 0 && len(q.Answers) != len(q.Fields) || !validQuestionAnswers(q.Answers) {
		return false
	}
	for i, field := range q.Fields {
		if field.Ordinal != i || field.Question == "" || !validChoices(field.Choices) {
			return false
		}
	}
	switch q.Status {
	case "":
		return len(q.Answers) == 0 && q.AnswerRoot == "" && q.Reason == ""
	case MessageQuestionRefused:
		return true
	case MessageQuestionSent, MessageQuestionSuperseded, MessageQuestionRemoved, MessageQuestionClaimed,
		MessageQuestionQueued, MessageQuestionDismissed, MessageQuestionUnknown:
		return q.Reason == ""
	default:
		return false
	}
}

func validChoices(choices []string) bool {
	for _, choice := range choices {
		if choice == "" {
			return false
		}
	}
	return true
}

// Answers to a message question are ordered by ordinal, one per field. A
// field's values may be empty.
func validQuestionAnswers(answers []ReviewQuestionAnswer) bool {
	for i, answer := range answers {
		if answer.Ordinal != i || answer.Values == nil {
			return false
		}
		for _, attachment := range answer.Attachments {
			if !attachment.validNameAndDigest() {
				return false
			}
		}
	}
	return true
}

// MessageQuestionRef is the question/<saved>/<writerEpoch>/<id> reference
// that skid answer and skid wait use for a message question, as a JSON string.
type MessageQuestionRef OrchestrationQuestion

func (r MessageQuestionRef) Valid() bool { return OrchestrationQuestion(r).valid() }

func (r MessageQuestionRef) MarshalJSON() ([]byte, error) {
	ref, err := OrchestrationQuestion(r).Ref()
	if err != nil {
		return nil, err
	}
	return EncodeJSON(ref)
}

func (r *MessageQuestionRef) UnmarshalJSON(data []byte) error {
	var text string
	if err := strictjson.Decode(data, &text); err != nil {
		return err
	}
	ref, err := ParseOrchestrationQuestion(text)
	if err != nil {
		return err
	}
	*r = MessageQuestionRef(ref)
	return nil
}

// MessageQuestionAnswerPath: PUT takes a MessageQuestionAnswer, which answers
// or dismisses the group; POST takes a MessageQuestionObserve. Both reply with
// a MessageQuestionReceipt. {session} is the body target's session address,
// which for a managed session is its conversation id, as on the request
// routes. Behaviour is unchanged, except that observing by resending the
// whole answer goes (§9).
const MessageQuestionAnswerPath = "/v1/sessions/{session}/managed/message-questions/{id}/answer"

type MessageQuestionDecision string

const (
	MessageQuestionAnswerDecision  MessageQuestionDecision = "answer"
	MessageQuestionDismissDecision MessageQuestionDecision = "dismiss"
)

type MessageQuestionMode string

const (
	MessageQuestionDirect MessageQuestionMode = "direct"
	MessageQuestionQueue  MessageQuestionMode = "queue"
)

// MessageQuestionAnswer is the message half of the old answer body:
// responseMode, receiptOnly and the native fields go. An answer carries a mode
// and one field answer per offered field; a dismissal carries neither.
type MessageQuestionAnswer struct {
	ActionID        string                  `json:"actionId" required:"true"`
	SessionProtocol string                  `json:"sessionProtocol" required:"true"`
	Target          ReviewTarget            `json:"target" required:"true"`
	Epoch           string                  `json:"epoch" required:"true"`
	Decision        MessageQuestionDecision `json:"decision" required:"true"`
	Mode            MessageQuestionMode     `json:"mode,omitempty"`
	Fields          []ReviewQuestionAnswer  `json:"fields,omitempty"`
	Composer        bool                    `json:"composer,omitempty"` // a person pressed send in a composer
}

func (a MessageQuestionAnswer) Valid() bool {
	if !ValidUUID(a.ActionID) || !ValidUUID(a.Epoch) || a.SessionProtocol != ManagedSessionProtocol || !validQuestionAnswers(a.Fields) {
		return false
	}
	switch a.Decision {
	case MessageQuestionDismissDecision:
		return a.Mode == "" && len(a.Fields) == 0
	case MessageQuestionAnswerDecision:
		return (a.Mode == MessageQuestionDirect || a.Mode == MessageQuestionQueue) && len(a.Fields) != 0
	default:
		return false
	}
}

// MessageQuestionObserve asks for the receipt of one action on the group.
type MessageQuestionObserve struct {
	ActionID        string       `json:"actionId" required:"true"`
	SessionProtocol string       `json:"sessionProtocol" required:"true"`
	Target          ReviewTarget `json:"target" required:"true"`
	Epoch           string       `json:"epoch" required:"true"`
}

func (o MessageQuestionObserve) Valid() bool {
	return ValidUUID(o.ActionID) && ValidUUID(o.Epoch) && o.SessionProtocol == ManagedSessionProtocol
}

// MessageQuestionReceipt is the message half of the old receipt:
// interactionId becomes questionId; responseMode and nativeId go.
type MessageQuestionReceipt struct {
	ActionID       string               `json:"actionId" required:"true"`
	QuestionID     string               `json:"questionId" required:"true"`
	Epoch          string               `json:"epoch" required:"true"`
	State          MessageQuestionState `json:"state" required:"true"`
	Reason         string               `json:"reason,omitempty"`
	WinnerActionID string               `json:"winnerActionId,omitempty"`
	ActualRoot     string               `json:"actualRoot,omitempty"`
	AcceptedItem   string               `json:"acceptedItem,omitempty"`
	Attachments    []ReviewAttachment   `json:"attachments,omitempty"`
}

func (r MessageQuestionReceipt) Valid() bool {
	if !ValidUUID(r.ActionID) || !ValidUUID(r.QuestionID) || !ValidUUID(r.Epoch) ||
		r.WinnerActionID != "" && !ValidUUID(r.WinnerActionID) {
		return false
	}
	switch r.State {
	case MessageQuestionSent:
		for _, attachment := range r.Attachments {
			if !attachment.validNameAndDigest() {
				return false
			}
		}
		return r.ActualRoot != "" && r.AcceptedItem != ""
	case MessageQuestionSuperseded, MessageQuestionRemoved, MessageQuestionClaimed, MessageQuestionQueued,
		MessageQuestionDismissed, MessageQuestionRefused, MessageQuestionUnknown:
		return r.ActualRoot == "" && r.AcceptedItem == "" && len(r.Attachments) == 0
	default:
		return false
	}
}

type OfferKind string

const (
	OfferRequest         OfferKind = "request"
	OfferMessageQuestion OfferKind = "message_question"
)

// AnswerOffer is one thing awaiting an answer, with the exact reference skid
// answer takes.
type AnswerOffer struct {
	Kind            OfferKind             `json:"kind" required:"true"`
	Request         *RequestOffer         `json:"request,omitempty"`
	MessageQuestion *MessageQuestionOffer `json:"message_question,omitempty"`
}

type RequestOffer struct {
	Ref     RequestRef `json:"ref" required:"true"`
	Request Request    `json:"request" required:"true"`
}

type MessageQuestionOffer struct {
	Ref      MessageQuestionRef `json:"ref" required:"true"`
	Question MessageQuestion    `json:"question" required:"true"`
}

func (o AnswerOffer) Valid() bool {
	if payloads(o.Request != nil, o.MessageQuestion != nil) != 1 {
		return false
	}
	switch o.Kind {
	case OfferRequest:
		p := o.Request
		return p != nil && p.Ref.Valid() && p.Request.Valid() && p.Ref.Handle == p.Request.Handle
	case OfferMessageQuestion:
		p := o.MessageQuestion
		return p != nil && p.Ref.Valid() && p.Question.Valid() && p.Ref.InteractionID == p.Question.ID && p.Question.Status == ""
	default:
		return false
	}
}

type answerOfferDocument AnswerOffer

func (o AnswerOffer) MarshalJSON() ([]byte, error) {
	if !o.Valid() {
		return nil, errRequests
	}
	return EncodeJSON(answerOfferDocument(o))
}

func (o *AnswerOffer) UnmarshalJSON(data []byte) error {
	var doc answerOfferDocument
	if err := strictjson.Decode(data, &doc); err != nil {
		return err
	}
	if !AnswerOffer(doc).Valid() {
		return errRequests
	}
	*o = AnswerOffer(doc)
	return nil
}

// AnswerListing is skid answer SESSION_REF's result: the session's Awaiting
// as offers, in its order, and its Unshown count. Offers may be empty.
type AnswerListing struct {
	Offers  []AnswerOffer `json:"offers" required:"true"`
	Unshown int           `json:"unshown,omitempty"`
}

func (l AnswerListing) Valid() bool {
	for _, offer := range l.Offers {
		if !offer.Valid() {
			return false
		}
	}
	return l.Offers != nil && l.Unshown >= 0
}

// needsAnswer is the needs_answer wait payload (the cut swaps it in for
// waitAttention). It carries the first offer the rules below admit, in
// Awaiting's order.
//   - A request is attention for any open request in the waited session. Its
//     scope is the waited input's own current scope (the input while queued,
//     then its receiving turn and dispatch epoch) and claims nothing about
//     which turn raised the request; the gateway checks request attention
//     before a queued input's control blocks.
//   - A message question is attention, as today, only for a dispatched input
//     and only when it belongs to the receiving turn: its workId is the turn's
//     receivingTurn and its ref's writer epoch is the turn's.
//   - When no offer is admitted and the session's Awaiting has a nonzero
//     Unshown, wait reports BlockedWait(subject, session, "request_unshown")
//     in place of attention.
type needsAnswer struct {
	Subject OrchestrationSubject `json:"subject" required:"true"`
	Scope   OrchestrationScope   `json:"scope" required:"true"`
	Offer   AnswerOffer          `json:"offer" required:"true"`
}

func (p needsAnswer) valid() bool {
	if !p.Subject.Valid() || !p.Offer.Valid() {
		return false
	}
	if input, ok := p.Scope.Input(); ok {
		return p.Offer.Kind == OfferRequest && input.Address() == p.Offer.Request.Ref.Conversation &&
			(p.Subject.Kind() == "task" || input.Matches(p.Subject))
	}
	turn, ok := p.Scope.Turn()
	if !ok || p.Subject.Kind() != "task" && p.Subject.Address() != turn.Conversation {
		return false
	}
	switch p.Offer.Kind {
	case OfferRequest:
		return p.Offer.Request.Ref.Conversation == turn.Conversation
	case OfferMessageQuestion:
		q := p.Offer.MessageQuestion
		return q.Ref.Conversation == turn.Conversation && q.Ref.WriterEpoch == turn.WriterEpoch &&
			q.Question.WorkID == turn.ReceivingTurn
	default:
		return false
	}
}

// payloads counts the present payloads of a union.
func payloads(present ...bool) int {
	n := 0
	for _, p := range present {
		if p {
			n++
		}
	}
	return n
}

// A line is display text without newline or tab; text may hold both.
func validLine(s string, limit int) bool {
	return len(s) <= limit && utf8.ValidString(s) && !strings.ContainsFunc(s, displaytext.ReplacedOnDisplay)
}

func validText(s string, limit int) bool {
	return len(s) <= limit && utf8.ValidString(s) &&
		!strings.ContainsFunc(s, func(r rune) bool { return displaytext.ReplacedOnDisplay(r) && r != '\n' && r != '\t' })
}

func validName(s string) bool { return s != "" && validLine(s, NameLimit) }

// validData checks an answer value: any UTF-8 but NUL.
func validData(s string, limit int) bool {
	return len(s) <= limit && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func validQuestionFiles(attachments []ReviewAttachment) bool {
	for _, attachment := range attachments {
		if !attachment.ValidQuestionFile() {
			return false
		}
	}
	return true
}

// Option, choice and field ids are adapter-minted tokens, safe as flags and
// JSON keys.
func validRequestID(id string) bool {
	if id == "" || len(id) > requestIDLimit {
		return false
	}
	for _, c := range []byte(id) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

// validNumber accepts one JSON number literal and nothing around it.
func validNumber(s string) bool {
	return s != "" && len(s) <= numberLimit && (s[0] == '-' || s[0] >= '0' && s[0] <= '9') &&
		s[len(s)-1] >= '0' && s[len(s)-1] <= '9' && json.Valid([]byte(s))
}

// canonicalObject re-encodes a JSON object with sorted keys, keeping each
// number's spelling. It reports false for anything but one object.
func canonicalObject(raw json.RawMessage) (json.RawMessage, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var object map[string]any
	if err := decoder.Decode(&object); err != nil || object == nil || decoder.More() {
		return nil, false
	}
	canonical, err := EncodeJSON(object)
	return canonical, err == nil
}

func validInput(raw json.RawMessage, omitted int) bool {
	if raw == nil {
		return omitted >= 0
	}
	canonical, ok := canonicalObject(raw)
	return ok && omitted == 0 && bytes.Equal(canonical, raw)
}

// validWebURL is URLOperation's rule. No rune but an ASCII letter lowers to
// h, t, p or s, so ToLower checks the scheme's ASCII case alone, where
// strings.EqualFold would also fold ſ to s.
func validWebURL(value string) bool {
	scheme, rest, found := strings.Cut(value, "://")
	lower := strings.ToLower(scheme)
	authority := len(rest)
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		authority = end
	}
	return found && (lower == "http" || lower == "https") && authority > 0 && validLine(value, RequestLimit)
}
