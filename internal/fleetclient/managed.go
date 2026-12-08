package fleetclient

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/auth"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

func newActionID() string { return api.NewUUID() }

type ManagedLaunch struct {
	api.AgentLaunchReceipt
	Machine          string   `json:"machine"`
	Handle           string   `json:"handle,omitempty"`
	Ref              Ref      `json:"ref,omitzero"`
	InspectionRef    Ref      `json:"inspectionRef,omitzero"`
	AdmissionFailure *Failure `json:"admissionFailure,omitempty"`
}

func (birth ManagedLaunch) Refusal() *Failure {
	dispatch := "not_sent"
	if birth.NativeArchiveRestored {
		dispatch = "partially_applied"
	}
	return &Failure{Code: "launch_refused", Dispatch: dispatch, Message: cmp.Or(birth.Message, birth.Reason)}
}

type ManagedProposedPlan struct {
	Detail  api.ReviewItemDetail `json:"detail"`
	Preview string               `json:"preview"`
}

type ManagedView struct {
	UsageLimits         *api.QuotaProfileView        `json:"usageLimits,omitempty"`
	ProposedPlans       []ManagedProposedPlan        `json:"proposedPlans,omitempty"`
	ResumeCompaction    *api.ReviewResumeCompaction  `json:"resumeCompaction,omitempty"`
	Lifecycle           *api.AppLifecycle            `json:"lifecycle,omitempty"`
	EnvironmentID       string                       `json:"environmentId,omitempty"`
	Target              *api.ReviewTarget            `json:"target,omitempty"`
	Epoch               string                       `json:"epoch,omitempty"`
	Work                []api.ReviewWork             `json:"work,omitempty"`
	AvailableActions    []api.ReviewAvailableAction  `json:"availableActions,omitempty"`
	Commands            []api.ReviewCommand          `json:"commands,omitempty"`
	CurrentRoot         string                       `json:"currentRoot,omitempty"`
	Capabilities        []string                     `json:"capabilities,omitempty"`
	AttachmentLimits    []api.ReviewAttachmentLimits `json:"attachmentLimits,omitempty"`
	AttachmentTypes     map[string][]string          `json:"attachmentTypes,omitempty"`
	Revision            string                       `json:"revision,omitempty"`
	Model               string                       `json:"model,omitempty"`
	Activity            string                       `json:"activity,omitempty"`
	Modes               []string                     `json:"modes,omitempty"`
	UnavailableModes    map[string]string            `json:"unavailableModes,omitempty"`
	Gaps                []string                     `json:"gaps,omitempty"`
	PendingInteractions []api.ReviewInteraction      `json:"pendingInteractions,omitempty"`
	RecalledInput       *api.ReviewRecalledInput     `json:"recalledInput,omitempty"`
}

func (client *Client) managedPeer(request Request) (peer, bool) {
	if id := request.MachineID.String(); id != "" {
		return client.peerByMachine(id)
	}
	if request.Operation != "start" {
		if id, err := machine.Parse(request.Machine); err == nil {
			return client.peerByMachine(id.String())
		}
	}
	return client.peerByLabel(request.Machine)
}

func (client *Client) checkManagedSession(ctx context.Context, machine string) error {
	var support api.PassageSupport
	if err := client.Review(ctx, machine, http.MethodGet, "/v1/passage-protocol", nil, &support); err != nil {
		var failure *Failure
		if !errors.As(err, &failure) {
			return err
		}
		// Older gateways answer an unrecognized route with this admission error.
		_, missingRoute := auth.AdmissionInvalid.Response()
		if !failure.fromGateway || failure.Code != string(auth.AdmissionInvalid) || failure.Message != missingRoute {
			failure.Dispatch = "not_sent" // this probe never submits the operation
			return failure
		}
	} else if strings.TrimSpace(support.Gateway) == "" {
		return Failed("protocol_error", "not_sent").Error
	}
	if support.ManagedGateway != api.ManagedSessionProtocol || support.ManagedWorker != api.ManagedSessionProtocol {
		return Failed("ManagedSessionProtocolMismatch", "not_sent").Error
	}
	return nil
}

// An assignment stop is answered by its execution host; no terminal is touched here.
func (client *Client) stopAssignment(ctx context.Context, request Request) Result {
	host, found := client.managedPeer(request)
	if !found {
		return Failed("machine_unknown", "not_sent")
	}
	var receipt json.RawMessage
	if err := client.Review(ctx, host.Machine, http.MethodPut, "/v1/agent-sessions/"+request.ID+"/stops/"+request.StopID, struct{}{}, &receipt); err != nil {
		return reviewFailure(err)
	}
	// No host qualifies an assignment stop yet. Any success is unexpected.
	return Failed("protocol_error", "unknown")
}

func reviewFailure(err error) Result {
	var failure *Failure
	if errors.As(err, &failure) {
		return Result{Error: failure}
	}
	return Failed("protocol_error", "unknown")
}

// AgentLaunch describes the exact wire selection for an identified managed birth.
func (request Request) AgentLaunch() api.AgentLaunchRequest {
	if request.Assignment != nil {
		return api.AgentLaunchRequest{LaunchProtocol: api.AgentLaunchProtocol, Interface: api.LaunchNative, Profile: request.Profile, CWD: request.CWD, Model: request.Model, Effort: request.Effort, ExpectedAccount: request.ExpectedAccount, Assignment: request.Assignment}
	}
	cwd := request.CWD
	if cwd == "" && request.ResumeFrom == "" && !request.Scratch {
		cwd = "~"
	}
	body := api.AgentLaunchRequest{
		LaunchProtocol: api.AgentLaunchProtocol, Interface: request.Interface, Profile: request.Profile, CWD: cwd,
		Model: request.Model, Effort: request.Effort, Parent: request.Parent, DelegationModes: request.DelegationModes, DelegatedWorktree: request.DelegatedWorktree,
		Conversation: request.Conversation, ForkFrom: request.ForkFrom, RestoreArchive: request.RestoreArchive, NewWorktree: request.NewWorktree, Scratch: request.Scratch,
		SelectedRetained: request.SelectedRetained,
		ExpectedAccount:  request.ExpectedAccount,
		DefaultsRevision: request.DefaultsRevision,
		ResumeFrom:       request.ResumeFrom,
		Interactive:      request.Interactive && request.Parent == nil && !request.Delegate,

		RequireGitProject: request.RequireGitProject, WorktreeRepositories: request.WorktreeRepositories, WorktreeBranch: request.WorktreeBranch, WorktreeBaseRef: request.WorktreeBaseRef,
		AdditionalDirectories: request.AdditionalDirectories,
		TrustAdditionalDirs:   request.TrustAdditionalDirs,
	}
	if request.Interface == api.LaunchManaged || request.ResumeFrom != "" {
		body.SessionProtocol = api.ManagedSessionProtocol
	}
	if request.Name != "" {
		body.OptionalTmuxName = &request.Name
	}
	if request.Objective != "" {
		body.Objective = &request.Objective
	}
	if !request.Group.IsUnassigned() {
		body.Group = new(request.Group.String())
	}
	if request.Parent != nil {
		body.Admission = strings.ReplaceAll(request.ID, "-", "")
	}
	return body
}

func (client *Client) managedStart(ctx context.Context, request Request) Result {
	host, found := client.managedPeer(request)
	if !found {
		return Failed("machine_unknown", "not_sent")
	}
	if !request.Observe && request.ParentHandle != "" {
		resolved, failure := client.resolve(ctx, Request{Operation: "parent", Handle: request.ParentHandle})
		if failure != nil {
			return Result{Error: failure}
		}
		exact := resolved.ref.SessionRef()
		request.Parent = &exact
	}
	return client.launchSelected(ctx, host, request.ID, request.AgentLaunch(), request.Observe)
}

// CheckAgentLaunch verifies the execution host before a caller claims a parent
// or publishes a delegated task. An exact reopen has no caller-selected profile.
func (client *Client) CheckAgentLaunch(ctx context.Context, machine, profile string, mode api.LaunchMode) (api.Profile, *Failure) {
	var support api.PassageSupport
	if err := client.Review(ctx, machine, http.MethodGet, "/v1/passage-protocol", nil, &support); err != nil {
		f := reviewFailure(err).Error
		f.Dispatch = "not_sent"
		return api.Profile{}, f
	}
	if support.AgentLaunch != api.AgentLaunchProtocol {
		return api.Profile{}, Failed("AgentLaunchProtocolMismatch", "not_sent").Error
	}
	if mode == api.LaunchManaged && (support.ManagedGateway != api.ManagedSessionProtocol || support.ManagedWorker != api.ManagedSessionProtocol) {
		return api.Profile{}, Failed("ManagedSessionProtocolMismatch", "not_sent").Error
	}
	if profile == "" {
		return api.Profile{}, nil
	}
	profiles := support.Profiles
	if profiles == nil {
		inventory := client.InventoryMachine(ctx, machine)
		if !inventory.OK {
			return api.Profile{}, inventory.Error
		}
		profiles = inventory.Value.(Peer).Profiles
	} else if !normalizeProfiles(profiles) {
		return api.Profile{}, Failed("protocol_error", "not_sent").Error
	}
	for _, p := range profiles {
		if p.Key == profile {
			if p.Supports(mode) {
				return p, nil
			}
			if reason := p.Unavailable[mode]; mode.Valid() && knownProfileProvider(p.Provider) && profileKeyPattern.MatchString(reason) {
				return api.Profile{}, Failed(reason, "not_sent").Error
			}
			break
		}
	}
	return api.Profile{}, Failed("unsupported_interface", "not_sent").Error
}

// LaunchSelected replays a saved draft's original launch id and full selection.
func (client *Client) LaunchSelected(ctx context.Context, machine, id string, body api.AgentLaunchRequest) Result {
	host, found := client.peerByMachine(machine)
	if !found || !api.ValidUUID(id) {
		return Failed("invalid_request", "not_sent")
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	return client.launchSelected(ctx, host, id, body, false)
}

func (client *Client) launchSelected(ctx context.Context, host peer, id string, body api.AgentLaunchRequest, observe bool) Result {
	path := "/v1/agent-sessions/" + id
	read := func(ctx context.Context) (api.AgentLaunchReceipt, error) {
		var receipt api.AgentLaunchReceipt
		err := client.Review(ctx, host.Machine, http.MethodGet, path, nil, &receipt)
		return receipt, err
	}
	var receipt api.AgentLaunchReceipt
	var err error
	observedBirth := observe
	parent := body.Parent
	admission := strings.ReplaceAll(id, "-", "")
	if observe {
		receipt, err = read(ctx)
	} else {
		if !body.ValidInterface() {
			return Failed("invalid_launch_interface", "not_sent")
		}
		if _, failure := client.CheckAgentLaunch(ctx, host.Machine, body.Profile, body.Interface); failure != nil {
			return Result{Error: failure}
		}
		if parent != nil {
			encoded, err := api.EncodeJSON(body)
			if err != nil || len(encoded) > MaximumInputBytes {
				return Failed("input_limit", "not_sent")
			}
			if parent.Machine != host.Machine {
				if err := client.checkManagedSession(ctx, parent.Machine); err != nil {
					return reviewFailure(err)
				}
				if failure := client.checkBranchWriter(ctx, parent.Machine); failure != nil {
					return Result{Error: failure}
				}
			}
			if failure := client.checkBranchWriter(ctx, host.Machine); failure != nil {
				return Result{Error: failure}
			}
			_, readErr := read(ctx)
			if asideFailure(readErr, "AgentLaunchNotFound") {
				reserved := client.branch(ctx, *parent, api.BranchRequest{Action: "reserve", ID: admission, Machine: host.Machine})
				if !reserved.OK {
					return reserved
				}
				slot := reserved.Value.(api.BranchReservation)
				if slot.ID != admission || slot.Parent != *parent || slot.Machine != host.Machine ||
					slot.Disposition != api.BranchReserved || slot.Grant != nil || slot.BirthRevision != "" || slot.Registration != nil {
					return Failed("BranchUnresolved", "not_sent")
				}
			} else if readErr != nil {
				return reviewFailure(readErr)
			}
		}
		err = client.Review(ctx, host.Machine, http.MethodPut, path, body, &receipt)
		if err != nil && reviewFailure(err).Error.Dispatch == "unknown" {
			// A failed transport says nothing about birth. Probe its original id.
			probe, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			if observed, readErr := read(probe); readErr == nil {
				receipt, err = observed, nil
				observedBirth = true
			}
			cancel()
		}
		for err == nil && receipt.LaunchID == id &&
			(receipt.State == "claimed" || receipt.State == "unknown") {
			timer := time.NewTimer(300 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
			case <-timer.C:
			}
			if ctx.Err() != nil {
				break
			}
			if observed, readErr := read(ctx); readErr == nil {
				receipt = observed
				observedBirth = true
			}
		}
	}
	if err != nil {
		return reviewFailure(err)
	}
	if receipt.LaunchID != id || !observe && body.Interface != "" && receipt.Interface != body.Interface {
		return Failed("protocol_error", "unknown")
	}
	out := ManagedLaunch{AgentLaunchReceipt: receipt, Machine: host.Machine}
	if out.Terminal != nil {
		if out.State != "refused" {
			return Failed("protocol_error", "unknown")
		}
		ref := Reference{Machine: host.Machine, TmuxID: out.Terminal.TmuxID, IdentityToken: out.Terminal.IdentityToken, PaneID: out.Terminal.PaneID}
		if !ref.valid() {
			return Failed("protocol_error", "unknown")
		}
		out.InspectionRef = Ref{ref}
	}
	switch out.State {
	case "created", "reattached":
		if out.Target == nil {
			return Failed("protocol_error", "unknown")
		}
		ref := Reference{Machine: host.Machine, ConversationID: out.Target.ConversationID, TmuxID: out.Target.TmuxID, IdentityToken: out.Target.IdentityToken, PaneID: out.Target.PaneID}
		if out.Open != nil && out.Open.Kind == "terminal" {
			ref.Generation = out.Open.Generation
		}
		ref.Root = out.Target.Root
		if !ref.valid() {
			return Failed("protocol_error", "unknown")
		}
		if out.Interface == api.LaunchNative && out.Open != nil && out.Open.Kind == "unsupported" {
			// The native birth is real, but this process may display another thread.
			// No routing reference can be derived from the receipt.
			if parent != nil {
				out.AdmissionFailure = Failed("native_target_unverified", "not_sent").Error
			}
			return success(out)
		}
		out.Ref, out.Handle = Ref{ref}, ref.Handle()
		if parent != nil && out.State == "reattached" {
			out.AdmissionFailure = Failed("BranchChanged", "not_sent").Error
		} else if parent != nil {
			out.AdmissionFailure = client.completeLaunchChild(ctx, *parent, admission, ref.SessionRef(), observedBirth)
		}
	case "refused":
		if out.Target != nil {
			return Failed("protocol_error", "unknown")
		}
		if parent != nil {
			if !out.InspectionRef.IsZero() {
				out.AdmissionFailure = client.completeLaunchChild(ctx, *parent, admission, out.InspectionRef.SessionRef(), observedBirth)
			} else if !observedBirth {
				out.AdmissionFailure = client.completeAdmission(ctx, *parent, admission, nil)
			}
		}
	case "claimed", "unknown":
		out.Target = nil
	default:
		return Failed("protocol_error", "unknown")
	}
	return success(out)
}

func (client *Client) completeLaunchChild(ctx context.Context, parent api.SessionRef, admission string, child api.SessionRef, observe bool) *Failure {
	if observe {
		// A launch GET does not name its parent. Only the child's recorded birth proves the slot.
		proof := client.branch(ctx, child, api.BranchRequest{Action: "inspect"})
		if !proof.OK {
			return proof.Error
		}
		node := proof.Value.(api.BranchNode)
		if node.Target.ConversationID != child.ConversationID || node.Target.TmuxID != child.TmuxID || node.Target.IdentityToken != child.IdentityToken ||
			node.BirthAdmission != admission || node.Relationship.Revision != admission || !api.SameParent(node.Relationship.Parent, &parent) {
			return Failed("BranchChanged", "not_sent").Error
		}
	}
	return client.completeAdmission(ctx, parent, admission, &child)
}

func sameConversation(target api.ReviewTarget, expected *api.ReviewConversation) bool {
	return expected == nil || expected.MatchesAccount(target.Foreground.Provider, target.Account) && expected.Thread == target.Thread
}

func managedTargetMatches(ref Reference, target api.ReviewTarget) bool {
	return target.Session == ref.SessionRef() && target.PaneID == ref.PaneID &&
		api.ValidPeerForeground(target.Foreground) && target.Profile != "" && target.Account != "" && target.Thread != ""
}

func (client *Client) managedView(ctx context.Context, ref Reference, expected *api.ReviewConversation, epoch string) (ManagedView, error) {
	out, err := client.managedPage(ctx, ref, expected, epoch)
	if out.Editor != nil {
		out.ManagedView.RecalledInput = out.Editor.RecalledInput
	}
	if err != nil {
		return out.ManagedView, err
	}
	seen := make(map[api.ReviewItemDetail]bool)
	for _, block := range out.Blocks {
		if !block.IsProposedPlan() || !block.Detail.Valid() || !api.ValidSHA256(block.Detail.Revision) || seen[*block.Detail] {
			continue
		}
		seen[*block.Detail] = true
		text := block.VisibleText
		if block.StartByte > 0 {
			text = "…" + text
		}
		preview := []rune(text)
		if len(preview) > 160 {
			preview = append(preview[:160], '…')
		}
		out.ProposedPlans = append(out.ProposedPlans, ManagedProposedPlan{Detail: *block.Detail, Preview: string(preview)})
	}
	return out.ManagedView, nil
}

type managedPage struct {
	ManagedView
	Blocks []api.ReviewBlock `json:"blocks"`
	Editor *api.ReviewEditor `json:"editor"`
}

func (client *Client) managedPage(ctx context.Context, ref Reference, expected *api.ReviewConversation, epoch string) (managedPage, error) {
	in := api.ReviewPageRequest{
		Kind: "conversation", Latest: true, Conversation: expected, Epoch: epoch,
		Target: ref.Target(),
	}
	var out managedPage
	if err := client.Review(ctx, ref.Machine, http.MethodPost, "/v1/review-pages", in, &out); err != nil {
		return managedPage{}, err
	}
	if out.Target == nil || !managedTargetMatches(ref, *out.Target) ||
		!sameConversation(*out.Target, expected) || !api.ValidUUID(out.Epoch) || epoch != "" && out.Epoch != epoch {
		return managedPage{}, Failed("ReviewStale", "not_sent").Error
	}
	return out, nil
}

func (client *Client) managedPrompt(ctx context.Context, ref Reference, request Request) Result {
	in := api.ReviewPageRequest{Kind: "conversation", Conversation: request.Conversation, Epoch: request.Epoch, Prompt: request.Prompt,
		Target: ref.Target()}
	var out api.ReviewPromptOffer
	if err := client.Review(ctx, ref.Machine, http.MethodPost, "/v1/review-pages", in, &out); err != nil {
		return reviewFailure(err)
	}
	if !managedTargetMatches(ref, out.Target) || !sameConversation(out.Target, request.Conversation) || out.Epoch != request.Epoch || out.Prompt != *request.Prompt {
		return Failed("ReviewStale", "not_sent")
	}
	return success(out)
}

func (client *Client) managedWorkPage(ctx context.Context, ref Reference, request Request) Result {
	in := api.ReviewPageRequest{
		Kind: "conversation", Latest: true, Conversation: request.Conversation, WorkID: request.WorkID, Epoch: request.Epoch,
		Target: ref.Target(),
	}
	var out api.ReviewPage
	if err := client.Review(ctx, ref.Machine, http.MethodPost, "/v1/review-pages", in, &out); err != nil {
		return reviewFailure(err)
	}
	if in.Conversation == nil || out.Conversation == nil || *out.Conversation != *in.Conversation ||
		out.Session != ref.SessionRef() || out.WorkID != in.WorkID || !api.ValidUUID(out.Epoch) || in.Epoch != "" && out.Epoch != in.Epoch ||
		out.Target != nil || out.Editor != nil || out.Interaction != nil || out.CurrentRoot != "" ||
		len(out.AvailableActions) != 0 || len(out.Commands) != 0 || len(out.PendingInteractions) != 0 || len(out.Modes) != 0 ||
		slices.ContainsFunc(out.Blocks, func(b api.ReviewBlock) bool { return b.WorkID != in.WorkID }) {
		return Failed("ReviewStale", "not_sent")
	}
	return success(out)
}

func managedInputPath(id string) string { return "/v1/review-input/" + id }

func (client *Client) managedWrite(ctx context.Context, request Request, ref Reference) Result {
	inputPath := managedInputPath(request.ID)
	threadReferences, err := commandLineThreadReferences(request.ID, request.ThreadReferences)
	if err != nil {
		return reviewFailure(err)
	}
	for _, reference := range threadReferences {
		if request.Text != "" {
			request.Text += " "
		}
		request.Text += ThreadReferenceLink(reference)
	}
	if len(request.ThreadRecords) != 0 {
		threadReferences = request.ThreadRecords
	}
	var pullSegments []api.ReviewSegment
	var pullPositions []api.PositionedPullRequest
	if len(request.PullRequests) > 0 {
		if request.Operation != "send" || request.Observe {
			return Failed("invalid_input", "not_sent")
		}
		if request.Text != "" {
			pullSegments = append(pullSegments, api.ReviewSegment{Text: new(request.Text)})
		}
		for _, pr := range request.PullRequests {
			if !pr.Valid() {
				return Failed("invalid_input", "not_sent")
			}
			if request.Text != "" {
				request.Text += "\n"
				pullSegments = append(pullSegments, api.ReviewSegment{Text: new("\n")})
			}
			pullSegments = append(pullSegments, api.ReviewSegment{PullRequest: &pr})
			start := len(request.Text)
			request.Text += pr.Prompt()
			pullPositions = append(pullPositions, api.PositionedPullRequest{Offset: start, End: len(request.Text), PullRequest: pr})
		}
	}
	originalText := request.Text
	if request.Operation == "send" {
		if !api.ValidPromptString(request.Text) {
			return Failed("invalid_input", "not_sent")
		}
		if len(pullPositions) == 0 {
			request.Text = api.FitPromptText(request.Text)
		}
		if !api.ValidPromptText(request.Text) {
			return Failed("input_limit", "not_sent")
		}
	}
	var compactCommand, goalCommand bool
	var action api.ReviewAction
	if request.Operation == "action" && !request.Observe {
		if err := strictjson.Decode([]byte(request.Text), &action); err != nil || action.Operation == "" {
			return Failed("invalid_input", "not_sent")
		}
	}
	if request.Operation == "send" && len(request.Attachments) == 0 && len(threadReferences) == 0 && len(pullPositions) == 0 {
		compactCommand = api.IsCompactCommand(request.Text)
		goalCommand = api.IsGoalCommand(request.Text)
		if (compactCommand || goalCommand) && (request.FreshContext || request.CompactBeforeSend != "") {
			return Failed("invalid_input", "not_sent")
		}
	}
	matchesTarget := func(target api.ReviewTarget) bool {
		return managedTargetMatches(ref, target) && sameConversation(target, request.Conversation) &&
			(request.ReviewForeground == nil || target.Foreground == *request.ReviewForeground) &&
			(request.ReviewTarget == nil || target == *request.ReviewTarget)
	}
	validReceipt := func(r api.ReviewReceipt) bool {
		if r.ActionID != request.ID || !api.ValidSHA256(r.Digest) || !api.ValidUUID(r.Epoch) ||
			request.Epoch != "" && r.Epoch != request.Epoch ||
			r.NativeID != "" && request.Operation == "send" && request.Mode == "direct" && !request.FreshContext && !compactCommand && !goalCommand ||
			!matchesTarget(r.Target) {
			return false
		}
		switch r.State {
		case "accepted", "steered":
			return request.Operation == "send" && !goalCommand && (r.State != "steered" || request.Mode != "queue" && !request.FreshContext && request.CompactBeforeSend == "" && !compactCommand) &&
				r.ActualRoot != "" && r.AcceptedItem != ""
		case "queued":
			if request.Operation == "action" {
				return r.ActualRoot == "" && r.AcceptedItem == "" && (action.Operation == "goal.clear" || request.Observe && r.Reason == api.ReviewGoalClearQueued)
			}
			return request.Operation == "send" && r.Reason != api.ReviewGoalClearQueued && (request.Mode != "direct" || request.FreshContext || compactCommand || goalCommand) && r.ActualRoot == "" && r.AcceptedItem == ""
		case "applied":
			return (request.Operation == "action" || goalCommand) && r.NativeID != "" && r.ActualRoot == "" && r.AcceptedItem == ""
		case "claimed", "unknown", "refused", "failed", "interrupted", "invalid", "conflict":
			return r.ActualRoot == "" && r.AcceptedItem == ""
		default:
			return false
		}
	}
	observe := func(ctx context.Context) (api.ReviewReceipt, error) {
		var out api.ReviewReceipt
		err := client.Review(ctx, ref.Machine, http.MethodGet, inputPath, nil, &out)
		if err == nil && !validReceipt(out) {
			err = Failed("protocol_error", "not_sent").Error
		}
		return out, err
	}
	if request.Observe && request.Operation == "action" {
		out, err := observe(ctx)
		if err != nil {
			return reviewFailure(err)
		}
		return success(out)
	}
	if !request.Observe {
		if err := client.checkManagedSession(ctx, ref.Machine); err != nil {
			return reviewFailure(err)
		}
	}
	deliveryPath := "/v1/reviews/" + ref.Handle() + "/deliveries/" + request.ID
	submit := func(input api.ReviewInput) (api.ReviewReceipt, error) {
		body := api.ReviewDeliveryRequest{
			CompactBeforeSend: input.CompactBeforeSend, CompactCommand: input.CompactCommand, GoalCommand: input.GoalCommand,
			SessionProtocol: input.SessionProtocol, WantResult: input.WantResult, FreshContext: input.FreshContext, Scope: input.Scope,
			Epoch: input.Epoch, Session: &input.Target.Session, Attachments: input.Attachments,
			Target: input.Target, Mode: input.Mode, ObservedRoot: input.ObservedRoot, ThreadReferences: input.ThreadReferences,
			Interactive: input.Interactive,
		}
		if input.Payload != "" {
			if len(input.PullRequests) > 0 {
				body.Segments = pullSegments
			} else {
				body.Segments = []api.ReviewSegment{{Text: &input.Payload}}
			}
		}
		var delivery api.ReviewDelivery
		err := client.Review(ctx, ref.Machine, http.MethodPut, deliveryPath, body, &delivery)
		if err == nil {
			if delivery.ID != request.ID || delivery.Receipt == nil || delivery.Digest != delivery.Receipt.Digest || delivery.Input.CompactCommand != input.CompactCommand || delivery.Input.GoalCommand != input.GoalCommand {
				err = Failed("protocol_error", "unknown").Error
			} else {
				return *delivery.Receipt, nil
			}
		}
		return api.ReviewReceipt{}, err
	}
	var attachments []api.ReviewAttachment
	if request.Operation == "send" {
		var prior api.ReviewDelivery
		err := client.Review(ctx, ref.Machine, http.MethodGet, deliveryPath, nil, &prior)
		if err == nil {
			if prior.ID != request.ID || !api.ValidSHA256(prior.Digest) || !matchesTarget(prior.Input.Target) ||
				request.Epoch != "" && prior.Input.Epoch != request.Epoch || prior.Input.Home != ref.Handle() ||
				prior.Input.SessionProtocol != api.ManagedSessionProtocol || prior.Input.Action != nil ||
				prior.Input.Mode != "queue" && prior.Input.Mode != "direct" {
				return Failed("ReviewStale", "not_sent")
			}
			if !request.Observe {
				// An exact replay is checked against the original receiving route.
				// A different current turn or provider cannot change its payload.
				operation := api.ReviewAttachmentOperation(prior.Input.Mode, prior.Input.ObservedRoot, prior.Input.FreshContext)
				if len(request.Attachments) != len(prior.Input.Attachments) {
					return Failed("ReviewStale", "not_sent")
				}
				for i, file := range request.Attachments {
					route := AttachmentRoute{Provider: prior.Input.Target.Foreground.Provider, Operation: operation, Types: []string{prior.Input.Attachments[i].MediaType}}
					for _, earlier := range attachments {
						route.Types = append(route.Types, earlier.MediaType)
					}
					if err := file.resolve(ctx, []AttachmentRoute{route}, attachments); err != nil {
						if errors.Is(err, review.ErrImageHelper) {
							return selectionFailure(err)
						}
						return Failed("ReviewStale", "not_sent")
					}
					attachments = append(attachments, file.Descriptor)
				}
			}
			if request.Observe {
				// An observer supplies the action id. Its disposition belongs to the sealed send.
				request.Mode, request.FreshContext = prior.Input.Mode, prior.Input.FreshContext
				request.CompactBeforeSend = prior.Input.CompactBeforeSend
				compactCommand, goalCommand = prior.Input.CompactCommand, prior.Input.GoalCommand
			} else if prior.Input.Payload != request.Text && prior.Input.Payload != originalText || prior.Input.Mode != request.Mode ||
				prior.Input.WantResult != request.WantResult || prior.Input.FreshContext != request.FreshContext ||
				prior.Input.Interactive != (request.Interactive && prior.Input.Target.Foreground.Provider == "Antigravity") ||
				prior.Input.CompactBeforeSend != request.CompactBeforeSend || prior.Input.CompactCommand != compactCommand || prior.Input.GoalCommand != goalCommand ||
				!slices.EqualFunc(prior.Input.PullRequests, pullPositions, func(a, b api.PositionedPullRequest) bool { return reflect.DeepEqual(a, b) }) || !slices.Equal(prior.Input.Attachments, attachments) || !slices.Equal(prior.Input.ThreadReferences, threadReferences) ||
				prior.Input.Scope != "note" || len(prior.Citations) != 0 {
				return Failed("ReviewStale", "not_sent")
			}
			encoded, err := api.EncodeJSON(prior.Input)
			proof := sha256.Sum256(encoded)
			if err != nil || prior.Digest != hex.EncodeToString(proof[:]) {
				return Failed("protocol_error", "unknown")
			}
			out, err := observe(ctx)
			if !request.Observe && asideFailure(err, "ReviewNotFound") && prior.Input.Automatic == "" && len(prior.Input.OutputSchema) == 0 {
				// The home reservation survived before its execution claim.
				// Resubmit the sealed note under the original action and epoch.
				out, err = submit(prior.Input)
			}
			if err != nil {
				return Failed("delivery_unresolved", "unknown")
			}
			if !validReceipt(out) || out.Digest != prior.Digest || out.Epoch != prior.Input.Epoch || out.Target != prior.Input.Target {
				return Failed("protocol_error", "unknown")
			}
			return attachmentReceipt(out, prior.Input.Attachments)
		}
		if request.Observe || !asideFailure(err, "ReviewNotFound") {
			return reviewFailure(err)
		}
	}
	view, err := client.managedView(ctx, ref, request.Conversation, request.Epoch)
	if err != nil {
		return reviewFailure(err)
	}
	if !slices.Contains(view.Capabilities, api.ManagedSessionProtocol) {
		return Failed("ManagedSessionProtocolMismatch", "not_sent")
	}
	if goalCommand && !slices.Contains(view.Capabilities, api.ReviewComposerGoalCapability) {
		return Failed("ReviewComposerGoalUnavailable", "not_sent")
	}
	if compactCommand && !slices.Contains(view.Capabilities, api.ReviewComposerCompactionCapability) {
		return Failed("ReviewComposerCompactionUnavailable", "not_sent")
	}
	if len(pullPositions) > 0 && !slices.Contains(view.Capabilities, api.ReviewPullRequestsCapability) {
		return Failed("ReviewPullRequestsUnavailable", "not_sent")
	}
	if request.FreshContext && !slices.Contains(view.Capabilities, api.ReviewFreshContextCapability) {
		return Failed("ManagedSessionProtocolMismatch", "not_sent")
	}
	if !matchesTarget(*view.Target) {
		return Failed("ReviewStale", "not_sent")
	}
	if request.Operation == "send" {
		operation := api.ReviewAttachmentOperation(request.Mode, view.CurrentRoot, request.FreshContext)
		route := AttachmentRoute{Provider: view.Target.Foreground.Provider, Operation: operation, Types: view.AttachmentTypes[operation]}
		attachments, err = request.selectedAttachments(ctx, []AttachmentRoute{route})
		if err != nil {
			return selectionFailure(err)
		}
	}
	if request.Operation == "send" && len(attachments) == 0 && len(threadReferences) == 0 && len(pullPositions) == 0 {
		if strings.EqualFold(api.TrimPromptText(request.Text), "/usage-limits") {
			return Failed("UseSessionUsageLimits", "not_sent")
		}
		if _, feedback := api.ComposerFeedbackReason(request.Text); feedback && view.Target.Foreground.Provider == "Codex" {
			return Failed("FeedbackConsentRequired", "not_sent")
		}
	}
	if len(threadReferences) != 0 {
		if !api.ValidConversationID(view.EnvironmentID) || !slices.Contains(view.Capabilities, api.ReviewThreadReferencesCapability) {
			return Failed("ReviewThreadReferencesUnavailable", "not_sent")
		}
		if !api.ValidReviewThreadReferences(request.Text, threadReferences) ||
			slices.ContainsFunc(threadReferences, func(ref api.ReviewThreadReference) bool {
				return ref.EnvironmentID == view.EnvironmentID && ref.ThreadID == view.Target.Thread
			}) {
			return Failed("invalid_input", "not_sent")
		}
	}
	if len(attachments) != 0 && request.Operation == "send" {
		if !slices.Contains(view.Capabilities, api.ReviewAttachmentsCapability) {
			return Failed("ReviewAttachmentsUnavailable", "not_sent")
		}
		provider := view.Target.Foreground.Provider
		operation := api.ReviewAttachmentOperation(request.Mode, view.CurrentRoot, request.FreshContext)
		if api.ReviewAttachmentLimitError(provider, attachments) != "" || !api.ReviewAttachmentFitsFrame(provider, operation, attachments) {
			return Failed("ReviewAttachmentLimit", "not_sent")
		}
		for _, descriptor := range attachments {
			if !descriptor.Valid(provider) {
				return Failed("invalid_attachment", "not_sent")
			}
			if !slices.Contains(view.AttachmentTypes[operation], descriptor.MediaType) {
				return Failed("ReviewAttachmentsUnavailable", "not_sent")
			}
		}
		for index, file := range request.Attachments {
			if err := client.UploadReviewAttachment(ctx, *view.Target, view.Epoch, request.ID, index, file); err != nil {
				// Only staging ran. The input id has made no provider contact.
				return Failed(reviewFailure(err).Error.Code, "not_sent")
			}
		}
	}
	var out api.ReviewReceipt
	input := api.ReviewInput{SessionProtocol: api.ManagedSessionProtocol, Target: *view.Target, Epoch: view.Epoch}
	if request.Operation == "send" {
		input.Attachments = attachments
		input.Scope, input.Home = "note", ref.Handle()
		input.Interactive = request.Interactive && view.Target.Foreground.Provider == "Antigravity"
		input.FreshContext = request.FreshContext
		input.CompactBeforeSend = request.CompactBeforeSend
		input.CompactCommand, input.GoalCommand = compactCommand, goalCommand
		input.Mode, input.ObservedRoot, input.Payload, input.WantResult = request.Mode, view.CurrentRoot, request.Text, request.WantResult
		input.ThreadReferences = threadReferences
		input.PullRequests = pullPositions
		out, err = submit(input)
	} else {
		if len(request.Attachments)+len(request.QueueParts) != 0 {
			if err := client.stageQueueParts(ctx, ref, request, view, &action); err != nil {
				return reviewFailure(err)
			}
			if err := json.Unmarshal(action.Arguments["attachments"], &attachments); err != nil {
				return Failed("invalid_attachment", "not_sent")
			}
		}
		input.Action = &action
		body := struct {
			SessionProtocol string           `json:"sessionProtocol"`
			Target          api.ReviewTarget `json:"target"`
			Epoch           string           `json:"epoch"`
			Action          api.ReviewAction `json:"action"`
		}{input.SessionProtocol, input.Target, input.Epoch, action}
		err = client.Review(ctx, ref.Machine, http.MethodPut, inputPath, body, &out)
	}
	encoded, _ := api.EncodeJSON(input)
	digest := sha256.Sum256(encoded)
	if err != nil && reviewFailure(err).Error.Dispatch == "unknown" {
		read, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		if observed, readErr := observe(read); readErr == nil {
			out, err = observed, nil
		}
		cancel()
	}
	if err != nil {
		return reviewFailure(err)
	}
	if !validReceipt(out) || out.Target != *view.Target || out.Epoch != view.Epoch || out.Digest != hex.EncodeToString(digest[:]) {
		return Failed("protocol_error", "unknown")
	}
	return attachmentReceipt(out, attachments)
}

type ManagedResult struct {
	FinalItem   string                 `json:"finalItem,omitempty"`
	NoticeCount *int                   `json:"noticeCount,omitempty"`
	Assignment  *api.AssignmentBinding `json:"assignment,omitempty"`
	ActionID    string                 `json:"actionId"`
	ActualRoot  string                 `json:"actualRoot"`
	State       api.ReviewResultState  `json:"state"`
	Reason      string                 `json:"reason,omitempty"`
	Length      int                    `json:"length" required:"true"`
	SHA256      string                 `json:"sha256"`
	Answer      string                 `json:"answer" required:"true"`
}

// Verify the seal against the same bytes Jarvis will retain before ack.
func (result ManagedResult) valid(id string) bool {
	if result.Assignment != nil {
		binding := result.Assignment
		if (result.State == api.ReviewResultAnswered) != (result.FinalItem != "") || len(result.FinalItem) > 256 || result.NoticeCount == nil || *result.NoticeCount < 0 || binding.InputID != id || !api.ValidSHA256(binding.BriefSHA256) || !api.ValidUUID(binding.ConversationID) || binding.AcceptedItem == "" || binding.ActualRoot == "" || binding.ActualRoot != result.ActualRoot {
			return false
		}
	} else if result.NoticeCount != nil || result.FinalItem != "" {
		return false
	}
	return result.ActionID == id && result.State.Terminal() && (result.ActualRoot != "" || result.State == api.ReviewResultInterrupted && api.CancelledBeforeDispatch(result.Reason) && result.Length == 0) &&
		result.Length == len(result.Answer) && result.Length <= api.ReviewResultLimit &&
		(result.State != api.ReviewResultAnswered || result.Length != 0) && utf8.ValidString(result.Answer) &&
		!strings.ContainsRune(result.Answer, 0) && result.digestMatches()
}

func (result ManagedResult) digestMatches() bool {
	digest := sha256.Sum256([]byte(result.Answer))
	return hex.EncodeToString(digest[:]) == result.SHA256
}

// ReadManagedResult checks every page and the complete seal for one machine and input.
func (client *Client) ReadManagedResult(ctx context.Context, host fleet.Target, id string) (ManagedResult, error) {
	var seal api.ReviewAsideResult
	var binding *api.AssignmentBinding
	var noticeCount *int
	var finalItem string
	path := managedInputPath(id) + "/result?offset="
	var answer bytes.Buffer
	for {
		var page api.ReviewAsidePage
		read, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := client.reviewAt(read, peer{Target: host}, http.MethodGet, path+strconv.Itoa(answer.Len()), nil, &page)
		cancel()
		if err != nil {
			return ManagedResult{}, err
		}
		if answer.Len() == 0 {
			seal, binding, noticeCount, finalItem = page.Result(), page.Assignment, page.NoticeCount, page.FinalItem
		}
		content, err := base64.StdEncoding.Strict().DecodeString(page.Page)
		if err != nil || page.ActionID != id || page.Offset != answer.Len() || page.Result() != seal || !reflect.DeepEqual(page.Assignment, binding) || page.FinalItem != finalItem || !reflect.DeepEqual(page.NoticeCount, noticeCount) || (binding != nil && page.Binding != nil) ||
			page.Length < page.Offset || page.Length > api.ReviewResultLimit ||
			len(content) != min(api.ReviewPageSize, page.Length-page.Offset) {
			return ManagedResult{}, Failed("result_invalid", "not_sent").Error
		}
		answer.Write(content)
		if answer.Len() == seal.Length {
			break
		}
	}
	result := ManagedResult{
		Assignment: binding, NoticeCount: noticeCount, FinalItem: finalItem, ActionID: id, ActualRoot: seal.ActualRoot, State: seal.State, Reason: seal.Reason,
		Length: seal.Length, SHA256: seal.SHA256, Answer: answer.String(),
	}
	if !result.valid(id) {
		return ManagedResult{}, Failed("result_invalid", "not_sent").Error
	}
	return result, nil
}

func (client *Client) assignmentAttention(ctx context.Context, host peer, id string, after int) (api.AssignmentProgress, error) {
	var p api.AssignmentProgress
	path := "/v1/agent-assignments/" + id + "/attention?after=" + strconv.Itoa(after)
	if err := client.reviewAt(ctx, host, http.MethodGet, path, nil, &p); err != nil {
		return p, err
	}
	if p.State != "progress" || p.Notices == nil || len(p.Notices) > api.AssignmentNoticePage || p.Next < after || len(p.Notices) != p.Next-after {
		return p, Failed("result_invalid", "not_sent").Error
	}
	seen := map[string]bool{}
	for i, n := range p.Notices {
		ref, err := DecodeReference(n.PaneRef)
		if err != nil || ref.Machine != host.Machine || ref.PaneID == "" || n.Seq != after+i+1 || n.ID == "" || len(n.ID) > 256 || seen[n.ID] {
			return p, Failed("result_invalid", "not_sent").Error
		}
		seen[n.ID] = true
	}
	return p, nil
}

func (client *Client) managedResult(ctx context.Context, request Request) Result {
	host, found := client.managedPeer(request)
	if !found {
		return Failed("machine_unknown", "not_sent")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	var result ManagedResult
	if request.Text != "" {
		if err := strictjson.Decode([]byte(request.Text), &result); err != nil || !result.valid(request.ID) {
			return Failed("result_invalid", "not_sent")
		}
	} else {
		if request.AfterAttention != nil {
			progress, err := client.assignmentAttention(ctx, host, request.ID, *request.AfterAttention)
			if err != nil {
				return reviewFailure(err)
			}
			if len(progress.Notices) != 0 {
				return success(progress)
			}
		}
		var err error
		result, err = client.ReadManagedResult(ctx, host.Target, request.ID)
		var failure *Failure
		if request.AfterAttention != nil && errors.As(err, &failure) && failure.Code == "JobPending" {
			// Empty progress means the assignment is still pending.
			return success(api.AssignmentProgress{State: "progress", Notices: []api.AssignmentNotice{}, Next: *request.AfterAttention})
		}
		if err != nil {
			return reviewFailure(err)
		}
		if after := request.AfterAttention; after != nil {
			if (result.State == api.ReviewResultAnswered) != (result.FinalItem != "") || len(result.FinalItem) > 256 || result.NoticeCount == nil || *result.NoticeCount < *after {
				return Failed("result_invalid", "not_sent")
			}
			if *result.NoticeCount > *after {
				progress, err := client.assignmentAttention(ctx, host, request.ID, *after)
				if err != nil {
					return reviewFailure(err)
				}
				if len(progress.Notices) == 0 || progress.Next > *result.NoticeCount {
					return Failed("result_invalid", "not_sent")
				}
				return success(progress)
			}
		}
	}
	if request.Operation == "result" {
		return success(result)
	}
	seal := api.ReviewAsideResult{
		ActualRoot: result.ActualRoot, State: result.State, Reason: result.Reason,
		Length: result.Length, SHA256: result.SHA256,
	}
	ack := api.ReviewInputResultAck{SessionProtocol: api.ManagedSessionProtocol, ReviewAsideResult: seal, Assignment: result.Assignment, NoticeCount: result.NoticeCount, FinalItem: result.FinalItem}
	if err := client.Review(ctx, host.Machine, http.MethodDelete, managedInputPath(request.ID)+"/result", ack, nil); err != nil {
		return reviewFailure(err)
	}
	return success(map[string]string{"actionId": request.ID, "state": "acknowledged"})
}
