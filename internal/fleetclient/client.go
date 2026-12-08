// Package fleetclient owns direct peer routing, handle resolution, and exact references.
package fleetclient

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminal"
	"github.com/coder/websocket"
)

const (
	MaximumInputBytes         = api.RequestBodyLimit
	MaximumControlBytes       = 64 * 1024
	MaximumInventoryBytes     = 1024 * 1024
	Timeout                   = 15 * time.Second
	MaximumManagedResultBytes = 6*api.ReviewResultLimit + 4096
)

type Failure struct {
	HTTPStatus   int                     `json:"-"`
	fromGateway  bool                    // decoded from an error response to this request
	ReviewEditor *api.ReviewEditorResult `json:"-"`
	Message      string                  `json:"-"`
	Code         string                  `json:"code"`
	Reason       string                  `json:"reason,omitempty"`
	Dispatch     string                  `json:"dispatch"`
	ActionID     string                  `json:"actionId,omitempty"`
	Target       Ref                     `json:"target,omitzero"`
}

func (failure *Failure) Error() string { return failure.Code }

type Result struct {
	OK bool `json:"ok"`
	// The CLI reports only the selected manifest joined to its verified receipt.
	SelectedAttachments []api.ReviewAttachment `json:"-"`
	// Values are decoded at the owning transport boundary.
	Value any      `json:"result,omitempty"`
	Error *Failure `json:"error,omitempty"`
}

func attachmentReceipt(value any, parts []api.ReviewAttachment) Result {
	result := success(value)
	switch receipt := value.(type) {
	case api.ReviewReceipt:
		if receipt.State == "accepted" || receipt.State == "steered" || receipt.State == "queued" || receipt.State == "applied" {
			result.SelectedAttachments = parts
		}
	case api.ReviewInteractionReceipt:
		if api.RecordedInteractionAnswer(receipt.State, receipt.NativeID) && receipt.Reason == "" {
			result.SelectedAttachments = parts
		}
	}
	return result
}

func Failed(code, dispatch string) Result {
	return Result{Error: &Failure{Code: code, Dispatch: dispatch}}
}
func success(value any) Result {
	return Result{OK: true, Value: value}
}

type Client struct {
	// LegacyStatus selects v0.38 status for existing CLI JSON consumers.
	// Set it before using the client.
	LegacyStatus   bool
	triageSync     atomic.Bool
	quotaLocal     fleet.Local
	peers          []peer
	firstByMachine map[string]int
	defaultMachine Machine
	editor         string
	hub, self      fleet.Target
	http           *http.Client
	mu             sync.RWMutex
	refreshMu      sync.Mutex
	directory      string
}

// Execute runs one operation once. It never retries a write, including after a
// lost acknowledgement.
func (client *Client) Execute(ctx context.Context, request Request) Result {
	if request.Operation == "wait" {
		return client.wait(ctx, request)
	}
	if request.Operation == "result" || request.Operation == "ack" {
		return client.managedResult(ctx, request)
	}
	timeout := Timeout
	if request.Operation == "switch" {
		// One switch first rechecks both native profiles, then waits for the
		// old writer to exit before observing a separately reserved birth.
		timeout = 45 * time.Second
	}
	if request.Operation == "workspace-trust" && request.TrustVerb == "grant" {
		timeout = workspaceTrustGrantTimeout
	}
	// Attachments are paged. Bound each exchange so a large, progressing
	// transfer can finish while cancellation still stops the whole operation.
	if len(request.Attachments) == 0 || request.Operation != "send" && request.Operation != "answer" && request.Operation != "action" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if request.Operation == "switch" && request.Observe && request.Ref.valid() {
		return client.switchProvider(ctx, request.Ref, request)
	}
	switch request.Operation {
	case "saved-conversations":
		peer, ok := client.managedPeer(request)
		if !ok || request.SavedConversations == nil {
			return Failed("machine_unknown", "not_sent")
		}
		return client.ConversationPage(ctx, peer.Machine, *request.SavedConversations)
	case "lifecycle":
		target, ok := client.managedPeer(request)
		if !ok {
			return Failed("machine_unknown", "not_sent")
		}
		out, err := client.ConversationLifecycle(ctx, target.Machine, request.Text, request.ID, request.Lifecycle)
		if err != nil {
			return reviewFailure(err)
		}
		if request.ID == "" {
			return success(out.Lifecycle)
		}
		return success(out)
	case "workflow":
		peer, ok := client.managedPeer(request)
		if !ok {
			return Failed("machine_unknown", "not_sent")
		}
		var out api.WorkflowHooks
		if err := client.Review(ctx, peer.Machine, http.MethodGet, "/v1/workflow-hooks", nil, &out); err != nil {
			return reviewFailure(err)
		}
		if out.Hooks == nil {
			return Failed("protocol_error", "not_sent")
		}
		return success(out)
	case "history":
		return client.appHistory(ctx, request)
	case "reference-read":
		return client.readReference(ctx, request)
	case "project-action":
		return client.projectAction(ctx, request)
	case "worktree-layout":
		return client.worktreeLayout(ctx, request)
	case "workspace-trust":
		return client.workspaceTrust(ctx, request)
	case "list":
		return client.list(ctx, request.Machine, request.GroupFilter)
	case "stop":
		if request.Assignment != nil {
			return client.stopAssignment(ctx, request)
		}
	case "start":
		if request.ID != "" && !request.Delegate {
			return client.managedStart(ctx, request)
		}
		if request.Kind == LaunchAgent {
			return client.startManaged(ctx, request)
		}
		return client.startTerminal(ctx, request)
	case "shell":
		if request.ShellSource == nil {
			return Failed("SessionIdentityMismatch", "not_sent")
		}
		key, receipt, err := client.ShellFrom(ctx, *request.ShellSource, api.OperationKey{})
		if receipt.Phase == api.LaunchOpened && err == nil {
			return success(ObservedLifecycleLaunch(*receipt.Target, "", "", ""))
		}
		result := reviewFailure(err)
		if err == nil {
			result = Failed("launch_unresolved", "unknown")
			if receipt.Phase == api.LaunchRefused || receipt.Phase == api.LaunchCanceled {
				result = Failed("launch_refused", "not_sent")
			}
			result.Error.Message = receipt.Reason
		}
		if key.Valid() {
			result.Error.ActionID = key.String()
		}
		return result
	case "reply":
		return client.reply(ctx, request)
	}
	resolved, failure := client.resolve(ctx, request)
	if failure != nil {
		return Result{Error: failure}
	}
	if request.Operation == "info" {
		if request.Prompt != nil {
			return client.managedPrompt(ctx, resolved.ref, request)
		}
		if request.WorkID != "" {
			return client.managedWorkPage(ctx, resolved.ref, request)
		}
		return client.info(ctx, resolved, request)
	}
	switch request.Operation {
	case "answer":
		return client.answerInteraction(ctx, resolved.ref, request)
	case "switch":
		return client.switchProvider(ctx, resolved.ref, request)
	case "side-chat":
		return client.sideChat(ctx, resolved.ref, request)
	case "input-history":
		return client.inputHistory(ctx, resolved.ref, request)
	case "pull-requests":
		return client.threadPullRequests(ctx, resolved.ref, request)
	case "conversations":
		return client.threadReferences(ctx, resolved.ref, request.Text)
	case "worktrees":
		return client.sessionWorktrees(ctx, resolved)
	case "workspace-reference":
		return client.workspaceReference(ctx, resolved.ref, request)
	case "draft-edit":
		return client.replaceDraft(ctx, resolved.ref, request)
	}
	if request.ID != "" {
		return client.managedWrite(ctx, request, resolved.ref)
	}
	if request.Operation == "send" {
		selection := resolved.observed
		if selection.Machine == "" {
			exact, failure := client.resolve(ctx, Request{Operation: "info", Ref: resolved.ref})
			if failure != nil {
				return Result{Error: failure}
			}
			selection = exact.observed
		}
		agent := selection.Session.Agent
		text, _, failure := client.withReplyAddress(ctx, request)
		if failure != nil {
			return Result{Error: failure}
		}
		if selection.Session.Open.Kind == "terminal" || selection.Session.Open.Kind == "direct" {
			return client.nativeSend(ctx, selection, text, "")
		}
		if selection.Session.Open.Kind != "managed" || agent == nil {
			return Failed("ManagedSessionProtocolMismatch", "not_sent")
		}
		request.ID, request.Mode, request.Text = newActionID(), "direct", text
		actor := api.PeerForeground{Provider: agent.Provider, PID: agent.PID, StartIdentity: agent.StartIdentity}
		if api.ValidPeerForeground(actor) {
			request.ReviewForeground = &actor
		}
		result := client.managedWrite(ctx, request, resolved.ref)
		if result.Error != nil && result.Error.Dispatch == "unknown" {
			result.Error.ActionID = request.ID
			result.Error.Target = Ref{resolved.ref}
		}
		return result
	}
	ref := resolved.ref
	switch request.Operation {
	case "text", "keys", "stop":
		if failure := client.requireRawTerminal(ctx, resolved); failure != nil {
			return Result{Error: failure}
		}
	}
	body := map[string]any{"identityToken": ref.IdentityToken}
	operation := request.Operation
	switch {
	case operation == "group":
		body["group"] = request.Group.String()
	case operation == "rename":
		body["expectedNaming"], body["naming"] = request.ExpectedNaming, request.Naming
	default: // operations on the exact selected pane
		body["paneId"] = ref.PaneID
		if ref.Root != "" {
			body["root"] = ref.Root
		}
		operation = "terminal_" + operation
		switch request.Operation {
		case "read":
			if request.MaxBytes != 0 {
				body["maxBytes"] = request.MaxBytes
			}
		case "text":
			body["text"] = request.Text
		case "keys":
			body["keys"] = request.Keys
		case "stop":
			if ref.Generation != "" {
				body["generation"] = ref.Generation
			}
			if agent := resolved.observed.Session.Agent; agent != nil {
				birth := api.PeerForeground{Provider: agent.Provider, PID: agent.PID, StartIdentity: agent.StartIdentity}
				if !api.ValidPeerForeground(birth) || (ref.Generation == "" && ref.Root == "") {
					return Failed("TerminalTargetChanged", "not_sent")
				}
				body["foreground"] = birth
			}
		}
	}
	encoded, _ := json.Marshal(body)
	if len(encoded) > MaximumInputBytes {
		return Failed("input_limit", "not_sent")
	}
	result := client.call(ctx, resolved.peer, operation, ref.TmuxID, encoded)
	switch {
	case !result.OK:
	case operation == "group":
		result = success(GroupResult{Group: request.Group.String()})
	}
	return result
}

func (client *Client) SearchDirectories(ctx context.Context, handle string, terms []string) Result {
	target, ok := client.peerByMachine(handle)
	if !ok {
		return Failed("machine_unknown", "not_sent")
	}
	body, _ := json.Marshal(struct {
		Terms []string `json:"terms"`
	}{terms})
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return client.call(ctx, target, "directory_search", "", body)
}

// Checkout reads the working directory of the selected session.
func (client *Client) Checkout(ctx context.Context, ref Reference) Result {
	target, ok := client.peerByMachine(ref.Machine)
	if !ok {
		return Failed("machine_unknown", "not_sent")
	}
	body, _ := json.Marshal(map[string]any{"identityToken": ref.IdentityToken, "paneId": ref.PaneID})
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return client.call(ctx, target, "checkout", ref.SessionRef().Address(), body)
}

// CheckoutSteps submits one report's steps against its selected session.
func (client *Client) CheckoutSteps(ctx context.Context, ref Reference, worktree, branch string, steps []string, pullRequestTarget string) Result {
	body, _ := json.Marshal(api.CheckoutStepsRequest{
		IdentityToken: ref.IdentityToken, PaneID: ref.PaneID, Worktree: worktree, Branch: branch, Steps: steps,
		PullRequestTarget: pullRequestTarget,
	})
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return client.callMachine(ctx, ref.Machine, "checkout_steps", ref.SessionRef().Address(), body)
}

// InventoryMachine reads one gateway directly, without fleet context enrichment.
func (client *Client) InventoryMachine(ctx context.Context, handle string) Result {
	return client.CurrentPeer(ctx, handle)
}

// callMachine selects the current route for one request to a captured machine.
func (client *Client) callMachine(ctx context.Context, handle, operation, id string, body []byte) Result {
	target, found := client.peerByMachine(handle)
	if !found {
		return Failed("machine_unknown", "not_sent")
	}
	return client.call(ctx, target, operation, id, body)
}

// inventory reads a selected host directly, or the whole fleet concurrently.
func (client *Client) inventory(ctx context.Context, scope Machine) Result {
	if scope != (Machine{}) {
		var selected peer
		var ok bool
		if scope.Handle != "" {
			selected, ok = client.peerByMachine(scope.Handle)
		} else {
			selected, ok = client.peerByLabel(scope.Label)
		}
		if !ok {
			return Failed("machine_unknown", "not_sent")
		}
		row := client.inventoryPeer(ctx, selected)
		return success(Inventory{Partial: !row.OK || row.TerminalUnavailable, Peers: []Peer{row}})
	}
	peers := client.peerSnapshot()
	rows := make([]Peer, len(peers))
	var pending sync.WaitGroup
	for index, selected := range peers {
		pending.Go(func() { rows[index] = client.inventoryPeer(ctx, selected) })
	}
	pending.Wait()
	partial := slices.ContainsFunc(rows, func(row Peer) bool { return !row.OK || row.TerminalUnavailable })
	return success(Inventory{Partial: partial, Peers: rows})
}

func (client *Client) inventoryPeer(ctx context.Context, selected peer) Peer {
	result := client.InventoryMachine(ctx, selected.Machine)
	if result.OK {
		return result.Value.(Peer)
	}
	return Peer{Label: selected.Label, Machine: selected.Machine, Error: result.Error}
}

// list filters the current host projections. Remote context is a separate action.
func (client *Client) list(ctx context.Context, label string, filter *group.Label) Result {
	result := client.inventory(ctx, Machine{Label: label})
	if !result.OK {
		return result
	}
	value := result.Value.(Inventory)
	if filter != nil {
		for index := range value.Peers {
			peer := &value.Peers[index]
			peer.Sessions = slices.DeleteFunc(peer.Sessions, func(row Session) bool { return row.Group != *filter })
			peer.Pending = slices.DeleteFunc(peer.Pending, func(row api.CurrentRow) bool { return row.Group != filter.String() })
		}
	}
	return success(value)
}

// resolved is one target: its route, the exact reference, and for a handle or
// info its inventory row.
type resolved struct {
	peer     peer
	ref      Reference
	observed ObservedSession
}

// resolve finds a request's target in one inventory of its scope. An exact
// reference needs no inventory except for info and a stop that captures the current foreground.
func (client *Client) resolve(ctx context.Context, request Request) (resolved, *Failure) {
	ref := request.Ref
	if target := request.ReviewTarget; request.Operation == "answer" && target != nil && ref.IsZero() {
		ref = Reference{Machine: target.Session.Machine, ConversationID: target.Session.ConversationID, TmuxID: target.Session.TmuxID, IdentityToken: target.Session.IdentityToken, PaneID: target.PaneID}
		if !ref.valid() || request.Handle != ref.Handle() {
			return resolved{}, Failed("SessionIdentityMismatch", "not_sent").Error
		}
	}
	if !ref.IsZero() && request.Operation != "stop" && (request.Operation != "info" || request.WorkID != "") {
		selected, ok := client.peerByMachine(ref.Machine)
		if !ok {
			return resolved{}, Failed("machine_unknown", "not_sent").Error
		}
		if request.Operation == "answer" && request.ReviewTarget != nil && request.Machine != "" && request.Machine != selected.Label && request.Machine != ref.Machine {
			return resolved{}, Failed("SessionIdentityMismatch", "not_sent").Error
		}
		return resolved{peer: selected, ref: ref}, nil
	}
	discovery := ctx
	if request.Operation == "close" || request.Operation == "parent" {
		// An unresponsive unrelated peer must leave time for authoritative
		// branch requests after fleet handle discovery.
		bounded, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		discovery = bounded
	}
	result := client.inventory(discovery, Machine{Label: request.Machine, Handle: ref.Machine})
	if !result.OK {
		return resolved{}, result.Error
	}
	listed := result.Value.(Inventory)
	needComplete := request.Operation != "close" && request.Operation != "parent" && ref.ConversationID == ""
	if listed.Partial && needComplete && slices.ContainsFunc(listed.Peers, func(peer Peer) bool { return !peer.OK }) {
		return resolved{}, Failed("inventory_incomplete", "not_sent").Error
	}
	matches := []ObservedSession{}
	for _, peer := range listed.Peers {
		for _, row := range peer.Sessions {
			if ref.IsZero() && row.TerminalHandle != request.Handle || !ref.IsZero() && row.Ref.Reference != ref {
				continue
			}
			matches = append(matches, ObservedSession{Label: peer.Label, Machine: peer.Machine, ObservedAt: peer.ObservedAt.Format(time.RFC3339Nano), Session: row})
		}
	}
	switch {
	case len(matches) == 0 && listed.Partial && (needComplete || ref.ConversationID != ""):
		return resolved{}, Failed("inventory_incomplete", "not_sent").Error
	case len(matches) == 0 && !ref.IsZero():
		return resolved{}, Failed("SessionIdentityMismatch", "not_sent").Error
	case len(matches) == 0 && listed.Partial:
		return resolved{}, Failed("inventory_incomplete", "not_sent").Error
	case len(matches) == 0:
		return resolved{}, Failed("handle_not_found", "not_sent").Error
	case len(matches) > 1:
		return resolved{}, Failed("handle_ambiguous", "not_sent").Error
	}
	observed := matches[0]
	// An available gateway can identify its managed writer even when its
	// terminal service cannot answer. Native rows still need complete inventory.
	if listed.Partial && needComplete && observed.Session.Ref.Reference.ConversationID == "" {
		return resolved{}, Failed("inventory_incomplete", "not_sent").Error
	}
	if ref.IsZero() {
		ref = observed.Session.Ref.Reference
	}
	selected, ok := client.peerByMachine(ref.Machine)
	if !ok {
		return resolved{}, Failed("machine_unknown", "not_sent").Error
	}
	return resolved{selected, ref, observed}, nil
}

// info is the resolved row with its display context; explain replaces its
// status with one fresh sample and that sample's evidence.
func (client *Client) info(ctx context.Context, resolved resolved, request Request) Result {
	explain := request.Explain
	observed := resolved.observed
	if observed.Session.Connection != nil {
		rows := []Session{observed.Session}
		client.EnrichContexts(ctx, rows, nil)
		observed.Session = rows[0]
	} else {
		current := Row{Label: observed.Label, Machine: observed.Machine, Session: observed.Session}.Current()
		observed.Session.Execution = &current
	}
	if explain {
		// The explained status replaces the inventory's, so the printed
		// status and its evidence come from one sample. The inspect
		// response carries no clock, so observedAt becomes the client
		// time it arrived.
		inspected := client.inspect(ctx, resolved, true)
		if !inspected.OK {
			return inspected
		}
		value := inspected.Value.(api.Inspect)
		observed.ObservedAt = time.Now().UTC().Format(time.RFC3339Nano)
		observed.Session.TerminalStatus, observed.Diagnostics = value.TerminalStatus, value.Diagnostics
	}
	if observed.Session.Open.Kind == "managed" {
		if view, err := client.managedView(ctx, resolved.ref, nil, ""); err == nil {
			if request.UsageLimits {
				target := view.Target
				in := api.ReviewPageRequest{
					Kind: "conversation", Latest: true, UsageLimits: true, Epoch: view.Epoch,
					Conversation: &api.ReviewConversation{Provider: target.Foreground.Provider, Account: target.Account, Thread: target.Thread},
					Target:       resolved.ref.Target(),
				}
				var response ManagedView
				if err := client.Review(ctx, resolved.ref.Machine, http.MethodPost, "/v1/review-pages", in, &response); err != nil {
					return reviewFailure(err)
				}
				if response.UsageLimits == nil || response.Target == nil || *response.Target != *target || response.Epoch != view.Epoch ||
					response.UsageLimits.Key != target.Profile || response.UsageLimits.Provider != target.Foreground.Provider {
					return Failed("ReviewStale", "not_sent")
				}
				view.UsageLimits = response.UsageLimits
			}
			observed.Managed = &view
		} else {
			observed.ManagedError = reviewFailure(err).Error
		}
	}
	if request.UsageLimits && observed.Managed == nil {
		return Failed("ReviewSourceOffline", "not_sent")
	}
	return success(observed)
}

// ResolveTerminal resolves a handle once; an exact captured reference needs no inventory.
func (client *Client) ResolveTerminal(ctx context.Context, request Request) (Reference, *Failure) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	resolved, failure := client.resolve(ctx, request)
	return resolved.ref, failure
}

// OpenTerminal dials a captured shell generation. The upgrade must affirm the
// same binding before the caller can resize the terminal or send input.
func (client *Client) OpenTerminal(ctx context.Context, target RawTerminalTarget, size terminal.Resize) (*websocket.Conn, *Failure) {
	ref := target.Reference
	if !target.valid() {
		return nil, Failed("TerminalTargetChanged", "not_sent").Error
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	selected, ok := client.peerByMachine(ref.Machine)
	if !ok {
		return nil, Failed("machine_unknown", "not_sent").Error
	}
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+selected.Bearer)
	headers.Set("Skidbladnir-Machine", selected.Machine)
	var binding terminal.Binding = terminal.OwnedBinding(target.Generation)
	if target.Root != "" {
		binding = terminal.ImportedBinding(target.Root)
	}
	path := "/v1/sessions/" + ref.TmuxID + "/terminal"
	var encodedTarget string
	if target.Live == nil {
		headers.Set("Skidbladnir-Session-Identity", ref.IdentityToken)
		headers.Set(terminal.PaneHeader, ref.PaneID)
		terminal.SetBinding(headers, binding)
	} else {
		if !terminal.ValidSize(size.Columns, size.Rows) {
			return nil, Failed("InvalidRequest", "not_sent").Error
		}
		encodedTarget, _ = api.EncodeLifecycleReference(*target.Live)
		path = "/v2/instances/" + string(target.Live.Address.Instance) + "/terminal"
		headers.Set(api.LifecycleProtocolHeader, api.LifecycleProtocol)
		headers.Set(terminal.TargetHeader, encodedTarget)
		headers.Set(terminal.ColumnsHeader, strconv.Itoa(size.Columns))
		headers.Set(terminal.RowsHeader, strconv.Itoa(size.Rows))
	}
	connection, response, err := websocket.Dial(ctx, strings.Replace(selected.Origin, "https://", "wss://", 1)+path, &websocket.DialOptions{
		HTTPClient: client.http, HTTPHeader: headers, Subprotocols: []string{terminal.PaneProtocol}, CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		if response != nil && response.Body != nil {
			defer response.Body.Close()
			encoded, readErr := io.ReadAll(io.LimitReader(response.Body, MaximumControlBytes+1))
			mediaType, _, typeErr := mime.ParseMediaType(response.Header.Get("Content-Type"))
			if readErr == nil && len(encoded) <= MaximumControlBytes && typeErr == nil && mediaType == "application/json" {
				if refusal := decodeFailure("enter", encoded, "not_sent", selected.Machine); refusal != nil {
					return nil, refusal
				}
			}
		}
		return nil, &Failure{Code: "terminal_unavailable", Dispatch: "not_sent"}
	}
	confirmed := terminal.ConfirmsBinding(response.Header, ref.PaneID, binding)
	if target.Live != nil {
		confirmed = slices.Equal(response.Header.Values(terminal.TargetHeader), []string{encodedTarget})
	}
	if !slices.Equal(response.Header.Values("Sec-WebSocket-Protocol"), []string{terminal.PaneProtocol}) || !confirmed {
		connection.CloseNow()
		return nil, Failed("TerminalTargetChanged", "not_sent").Error
	}
	return connection, nil
}

func (client *Client) nativeSend(ctx context.Context, observed ObservedSession, text, initialProfile string) Result {
	s := observed.Session
	open := s.Open
	a := s.Agent
	if a == nil || a.Provider != "Codex" && a.Provider != "Claude" || open.Kind != "terminal" && open.Kind != "direct" {
		return Failed("NativeComposerUnavailable", "not_sent")
	}
	ref := s.Ref.Reference
	body, err := api.EncodeJSON(struct {
		Token      string             `json:"identityToken"`
		Pane       string             `json:"paneId"`
		Generation string             `json:"generation,omitempty"`
		Root       string             `json:"root,omitempty"`
		Foreground api.PeerForeground `json:"foreground"`
		Text       string             `json:"text"`
		Initial    string             `json:"initialProfile,omitempty"`
	}{ref.IdentityToken, ref.PaneID, open.Generation, ref.Root, api.PeerForeground{Provider: a.Provider, PID: a.PID, StartIdentity: a.StartIdentity}, text, initialProfile})
	if err != nil || len(body) > MaximumInputBytes {
		return Failed("input_limit", "not_sent")
	}
	return client.callMachine(ctx, ref.Machine, "terminal_send", ref.TmuxID, body)
}

// A cold legacy agent row cannot authorize a raw fallback. The current
// gateway separately checks the actual foreground at terminal admission.
func (client *Client) controlForeground(ctx context.Context, target resolved, terminalOnly bool) (api.PeerForeground, *Failure) {
	if target.observed.Machine == "" {
		observed, failure := client.resolve(ctx, Request{Operation: "info", Ref: target.ref})
		if failure != nil {
			return api.PeerForeground{}, failure
		}
		target = observed
	}
	return target.observed.Session.controlForeground(terminalOnly)
}

func (row Session) controlForeground(terminalOnly bool) (api.PeerForeground, *Failure) {
	if row.Open.Kind == "unsupported" || row.Open.Kind == "external" {
		return api.PeerForeground{}, Failed("TerminalSurfaceUnavailable", "not_sent").Error
	}
	if terminalOnly {
		return api.PeerForeground{}, nil
	}
	if row.unqualifiedAgent {
		return api.PeerForeground{}, Failed("ManagedSessionProtocolMismatch", "not_sent").Error
	}
	if a := row.Agent; row.Open.Kind == "managed" && a != nil {
		return api.PeerForeground{Provider: a.Provider, PID: a.PID, StartIdentity: a.StartIdentity}, nil
	}
	return api.PeerForeground{}, nil
}

func (client *Client) requireRawTerminal(ctx context.Context, target resolved) *Failure {
	managed, failure := client.controlForeground(ctx, target, false)
	if failure != nil {
		return failure
	}
	if managed.PID != 0 {
		return Failed("ManagedSessionProtocolMismatch", "not_sent").Error
	}
	return nil
}

func (client *Client) peerByLabel(label string) (peer, bool) {
	for _, p := range client.peerSnapshot() {
		if p.Label == label {
			return p, true
		}
	}
	return peer{}, false
}
func (client *Client) peerByMachine(machine string) (peer, bool) {
	client.mu.RLock()
	defer client.mu.RUnlock()
	index, ok := client.firstByMachine[machine]
	if !ok {
		return peer{}, false
	}
	return client.peers[index], true
}

// {id} is a captured tmux, action or connection id.
// A write may take effect once sent: after transmission its failures default to
// dispatch unknown, and nothing ever replays it.
type wireRoute struct {
	method, path string
	write        bool
	status       int
}

var routes = map[string]wireRoute{
	"list":                 {http.MethodGet, "/v1/sessions", false, http.StatusOK},
	"quota_redeem":         {http.MethodPost, api.QuotaProfilesPath + "/{id}/redeem", true, http.StatusOK},
	"terminal_context":     {http.MethodGet, "/v1/terminal-contexts/{id}", false, http.StatusOK},
	"directory_search":     {http.MethodPost, "/v1/directory-searches", false, http.StatusOK},
	"terminal_inspect":     {http.MethodPost, "/v1/sessions/{id}/terminal/inspect", false, http.StatusOK},
	"terminal_explain":     {http.MethodPost, "/v1/sessions/{id}/terminal/inspect", false, http.StatusOK},
	"terminal_read":        {http.MethodPost, "/v1/sessions/{id}/terminal/read", false, http.StatusOK},
	"managed_peer_address": {http.MethodPost, "/v1/sessions/{id}/peer-address", false, http.StatusOK},
	"terminal_address":     {http.MethodPost, "/v1/sessions/{id}/terminal/address", false, http.StatusOK},
	"checkout":             {http.MethodPost, "/v1/sessions/{id}/checkout", false, http.StatusOK},
	"checkout_steps":       {http.MethodPost, "/v1/sessions/{id}/checkout/steps", true, http.StatusNoContent},
	"terminal_stop":        {http.MethodPost, "/v1/sessions/{id}/terminal/stop", true, http.StatusOK},
	"terminal_send":        {http.MethodPost, "/v1/sessions/{id}/terminal/send", true, http.StatusOK},
	"terminal_text":        {http.MethodPost, "/v1/sessions/{id}/terminal/text", true, http.StatusOK},
	"terminal_keys":        {http.MethodPost, "/v1/sessions/{id}/terminal/keys", true, http.StatusOK},
	"close":                {http.MethodPost, "/v1/sessions/{id}/terminal/close", true, http.StatusOK},
	"branch_capability":    {http.MethodGet, "/v1/sessions", false, http.StatusOK},
	"branch_status":        {http.MethodPost, "/v1/sessions/{id}/branch", false, http.StatusOK},
	"branch_decide":        {http.MethodPost, "/v1/sessions/{id}/branch", true, http.StatusOK},
	"branch_complete_edit": {http.MethodPost, "/v1/sessions/{id}/branch", true, http.StatusOK},
	"parent_slot":          {http.MethodGet, "/v1/fleet/parent-edit", false, http.StatusOK},
	"parent_acquire":       {http.MethodPut, "/v1/fleet/parent-edit", true, http.StatusOK},
	"parent_settle":        {http.MethodPost, "/v1/fleet/parent-edit/settle", true, http.StatusOK},
	"branch_inspect":       {http.MethodPost, "/v1/sessions/{id}/branch", false, http.StatusOK},
	"branch_reserve":       {http.MethodPost, "/v1/sessions/{id}/branch", true, http.StatusOK},
	"branch_mutate":        {http.MethodPost, "/v1/sessions/{id}/branch", true, http.StatusNoContent},
	"terminal_close":       {http.MethodDelete, "/v1/sessions/{id}", true, http.StatusNoContent},
	"rename":               {http.MethodPatch, "/v1/sessions/{id}", true, http.StatusNoContent},
	"group":                {http.MethodPut, "/v1/sessions/{id}/group", true, http.StatusNoContent},
	"start":                {http.MethodPost, "/v1/sessions", true, http.StatusCreated},
}

func (client *Client) call(ctx context.Context, target peer, operation, id string, body []byte) Result {
	route, ok := routes[operation]
	if !ok {
		panic("unknown gateway operation " + operation) // justify-defect: operations are package literals.
	}
	route.path = strings.Replace(route.path, "{id}", id, 1)
	limit := MaximumControlBytes
	if operation == "list" || operation == "branch_capability" {
		limit = MaximumInventoryBytes
	}
	encoded, failure := client.exchange(ctx, target, operation, route, body, limit)
	if failure != nil {
		return Result{Error: failure}
	}
	if route.status == http.StatusNoContent {
		return success(nil)
	}
	receivedAt := time.Now()
	value, ok := decodeResponse(operation, encoded, target)
	if !ok {
		return Failed("protocol_error", route.dispatch())
	}
	if operation == "list" {
		observed := value.(Peer)
		observed.ReceivedAt = receivedAt
		value = observed
	}
	return success(value)
}

func (route wireRoute) dispatch() string {
	if route.write {
		return "unknown"
	}
	return "not_sent"
}

// exchange performs one authenticated request to the selected machine. Its caller
// owns the successful document. Dispatch uncertainty belongs here at the transport.
func (client *Client) exchange(ctx context.Context, target peer, operation string, route wireRoute, body []byte, limit int) ([]byte, *Failure) {
	return client.exchangeBound(ctx, target, operation, route, body, limit, "")
}

func (client *Client) exchangeBound(ctx context.Context, target peer, operation string, route wireRoute, body []byte, limit int, binding string) ([]byte, *Failure) {
	response, failure := client.openBoundResponse(ctx, target, operation, route, body, "application/json", binding)
	if failure != nil {
		return nil, failure
	}
	defer response.Body.Close()
	dispatch := route.dispatch()
	encoded, err := io.ReadAll(io.LimitReader(response.Body, int64(limit+1)))
	if err != nil {
		return nil, Failed("unavailable", dispatch).Error
	}
	if len(encoded) > limit {
		return nil, Failed("output_limit", dispatch).Error
	}
	if response.StatusCode == http.StatusNoContent && route.status == http.StatusNoContent {
		if len(encoded) != 0 {
			return nil, Failed("protocol_error", dispatch).Error
		}
		return nil, nil
	}
	mediaType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return nil, &Failure{Code: "protocol_error", Dispatch: dispatch, HTTPStatus: response.StatusCode}
	}
	if response.StatusCode != route.status && !(strings.HasPrefix(route.path, "/v2/") && route.status == http.StatusOK && response.StatusCode == http.StatusAccepted) {
		if failure := decodeFailure(operation, encoded, dispatch, target.Machine); failure != nil {
			failure.HTTPStatus = response.StatusCode
			return nil, failure
		}
		return nil, &Failure{Code: "protocol_error", Dispatch: dispatch, HTTPStatus: response.StatusCode}
	}
	return encoded, nil
}

func (client *Client) openResponse(ctx context.Context, target peer, operation string, route wireRoute, body []byte, accept string) (*http.Response, *Failure) {
	return client.openBoundResponse(ctx, target, operation, route, body, accept, "")
}

func (client *Client) openBoundResponse(ctx context.Context, target peer, operation string, route wireRoute, body []byte, accept, binding string) (*http.Response, *Failure) {
	dispatch := "not_sent"
	if target.Origin == "" || ctx.Err() != nil {
		return nil, Failed("unavailable", dispatch).Error
	}
	var reader io.Reader
	if body != nil {
		// No GetBody: net/http cannot replay a possibly delivered mutation.
		reader = io.NopCloser(bytes.NewReader(body))
	}
	request, err := http.NewRequestWithContext(ctx, route.method, target.Origin+route.path, reader)
	if err != nil {
		return nil, Failed("invalid_input", dispatch).Error
	}
	request.Header.Set("Authorization", "Bearer "+target.Bearer)
	request.Header.Set("Skidbladnir-Machine", target.Machine)
	request.Header.Set("Accept", accept)
	if binding != "" {
		request.Header.Set(terminal.TargetHeader, binding)
	}
	request.Header.Set(api.PassageProtocolHeader, api.PassageProtocol)
	if strings.HasPrefix(route.path, "/v2/") {
		request.Header.Set(api.LifecycleProtocolHeader, api.LifecycleProtocol)
		path, _, _ := strings.Cut(route.path, "?")
		if path == "/v2/capabilities" || path == "/v2/current" || path == "/v2/current/watch" || strings.HasPrefix(path, "/v2/launches/") || strings.HasPrefix(path, "/v2/closes/") {
			request.Header.Set(api.CurrentProtocolHeader, api.CurrentProtocol)
		}
	}
	if !client.LegacyStatus {
		request.Header.Set(api.StatusProtocolHeader, api.ScreenStatusProtocol)
	}
	if reader != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	dispatch = route.dispatch()
	httpClient := *client.http
	if operation == "review_held" || operation == "workspace-trust" || operation == "current-watch" {
		httpClient.Timeout = 0 // the caller supplies the request deadline
	}
	response, err := httpClient.Do(request)
	if err != nil {
		return nil, Failed("unavailable", dispatch).Error
	}
	return response, nil
}

// decodeFailure reads one gateway error envelope. dispatch is the call's default: the body's own
// dispatch wins, else a known rejection was not sent. Only creation carries a created target.
func decodeFailure(operation string, encoded []byte, dispatch, machine string) *Failure {
	var envelope api.Error
	if json.Unmarshal(encoded, &envelope) != nil || envelope.Code == "" {
		return nil
	}
	switch {
	case envelope.Dispatch == "not_sent" || envelope.Dispatch == "unknown":
		dispatch = envelope.Dispatch
	case envelope.Dispatch != "":
		return nil
	case knownRejection(envelope.Code):
		dispatch = "not_sent"
	}
	failure := &Failure{fromGateway: true, Code: envelope.Code, Dispatch: dispatch, Message: envelope.Message}
	if envelope.Code == "AssignmentRefused" || envelope.Code == "AssignmentUnresolved" {
		if !api.ValidUUID(envelope.ActionID) || envelope.Reason == "" || len(envelope.Reason) > 128 || strings.Trim(envelope.Reason, "abcdefghijklmnopqrstuvwxyz0123456789_") != "" || envelope.Code == "AssignmentRefused" && envelope.Dispatch != "not_sent" || envelope.Code == "AssignmentUnresolved" && envelope.Dispatch != "unknown" {
			return nil
		}
		failure.ActionID, failure.Reason = envelope.ActionID, envelope.Reason
	}
	if envelope.Code == "ReviewEditorConflict" {
		var editor api.ReviewEditorResult
		if json.Unmarshal(encoded, &editor) != nil || editor.Editor.ID == "" ||
			(editor.State != "conflict" && editor.State != "pending") {
			return nil
		}
		failure.ReviewEditor = &editor
	}
	if target := envelope.Target; target != nil && operation == "start" {
		ref := Reference{Machine: machine, ConversationID: target.ConversationID, TmuxID: target.TmuxID, IdentityToken: target.IdentityToken, PaneID: target.PaneID}
		if !ref.valid() {
			return nil
		}
		failure.Target = Ref{ref}
	}
	return failure
}

func knownRejection(code string) bool {
	switch code {
	case "Unauthenticated", "MachineIdentityMismatch", "InvalidRequest", "RequestTooLarge", "WorkingDirectoryInvalid", "WorkingDirectoryUnavailable", "ProfileUnknown", "SessionNameInvalid", "ObjectiveInvalid", "GroupInvalid", "SessionNameConflict", "SessionNameChanged", "SessionNotFound", "SessionIdentityMismatch", "TerminalTargetChanged", "TerminalUnavailable", "BranchChanged", "BranchPending", "BranchUnresolved", "BranchConfirmationRequired", "BranchClosing", "BranchProtocolMismatch", "PassageProtocolMismatch", "PassageWorkerMismatch", "ManagedSessionProtocolMismatch", "AgentSessionProtocolMismatch", "AgentLaunchConflict", "WorktreeRemovalConflict", "WorkspaceTrustConflict", "WorkspaceTrustUnavailable", "ReviewStale", "ParentEditConflict", "ParentEditPending":
		return true
	default:
		return false
	}
}

func (result Result) Encode(operation string) ([]byte, error) {
	if len(result.SelectedAttachments) != 0 {
		switch receipt := result.Value.(type) {
		case api.ReviewReceipt:
			result.Value = struct {
				api.ReviewReceipt
				Attachments []api.ReviewAttachment `json:"attachments"`
			}{receipt, result.SelectedAttachments}
		case api.ReviewInteractionReceipt:
			result.Value = struct {
				api.ReviewInteractionReceipt
				Attachments []api.ReviewAttachment `json:"attachments"`
			}{receipt, result.SelectedAttachments}
		}
	}

	var encoded []byte
	if operation == "read" && result.OK {
		read := result.Value.(api.ReadResult)
		encoded = read.EncodeWithin(MaximumControlBytes, func(r api.ReadResult) any { return success(r) })
	} else {
		var err error
		if encoded, err = api.EncodeJSON(result); err != nil {
			return nil, err
		}
	}
	limit := MaximumControlBytes
	if len(result.SelectedAttachments) > 0 && (operation == "send" || operation == "answer" || operation == "action") {
		limit = api.ReviewResponseLimit + 32
	}
	if receipt, ok := result.Value.(api.ReviewInteractionReceipt); operation == "answer" && ok && len(receipt.Attachments) > 0 {
		limit = api.ReviewResponseLimit + 32
	}
	if operation == "list" {
		limit = MaximumInventoryBytes
	}
	if operation == "info" {
		// The CLI joins an inventory row and its managed review page.
		limit = MaximumInventoryBytes + api.PromptResponseLimit
	}
	if operation == "result" {
		limit = MaximumManagedResultBytes
	}
	if operation == "project-action" || operation == "workspace-reference" || operation == "conversations" || operation == "saved-conversations" || operation == "pull-requests" || operation == "worktrees" {
		limit = api.ReviewResponseLimit + 32 // the outer CLI envelope
	}
	if page, ok := result.Value.(api.ThreadPullRequests); ok && page.Selected != nil {
		limit = api.PromptResponseLimit + 32
	}
	if _, page := result.Value.(api.ReviewPage); page || operation == "draft-edit" || operation == "input-history" {
		limit = api.PromptResponseLimit + 32
	}
	if operation != "close" && len(encoded)+1 > limit {
		return nil, errOutputLimit
	}
	return append(encoded, '\n'), nil
}

func (result Result) ExitCode(operation string) int {
	if !result.OK {
		return 1
	}
	switch value := result.Value.(type) {
	case ManagedSideChat:
		if value.Handle == "" {
			return 1
		}
		return 0
	case ManagedLaunch:
		if value.FirstInputID != "" && (value.FirstInput == nil || value.FirstInput.State != api.NativeInputAccepted) {
			return 1
		}
		if (value.State != "created" && value.State != "reattached") || value.AdmissionFailure != nil {
			return 1
		}
		return 0
	case api.AgentWorkspaceTrustView:
		if value.State == "refused" || value.State == "unknown" {
			return 1
		}
		return 0
	case api.ReviewReceipt:
		switch value.State {
		case "applied", "accepted", "steered", "queued":
			return 0
		default:
			return 1
		}
	case api.ReviewInteractionReceipt:
		if value.ResponseMode == "message" {
			switch value.State {
			case "sent", "queued", "dismissed", "superseded", "removed":
				return 0
			default:
				return 1
			}
		}
		if !api.RecordedInteractionAnswer(value.State, value.NativeID) {
			return 1
		}
		return 0
	}
	switch operation {
	case "start":
		value := result.Value.(StartResult)
		if value.Creation != "created" || value.Failure != nil || value.AdmissionFailure != nil {
			return 1
		}
		if value.NativeTaskAdmitted && value.Prompt == "unknown" {
			return 0
		}
		if value.Prompt != "not_requested" && value.Prompt != "accepted" && value.Prompt != "steered" {
			return 1
		}
	case "saved-conversations":
		if len(result.Value.(api.AgentConversationPage).PartialReasons) != 0 {
			return 1
		}
	case "list":
		if result.Value.(Inventory).Partial {
			return 1
		}
	case "send", "reply", "text", "keys", "stop":
		if result.Value.(api.WriteResult).Outcome == "unknown" {
			return 1
		}
	case "wait":
		if result.Value.(WaitResult).Outcome != "matched" {
			return 1
		}
	}
	return 0
}
