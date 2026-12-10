package sessions

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/agynative"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	tmuxclient "github.com/NielsdaWheelz/skidbladnir/internal/tmux"
	"github.com/NielsdaWheelz/skidbladnir/internal/workload"
)

// An assignment gives one fresh stock agy conversation one brief. Its custody:
//
//   - claim: the request digest and caller are durable before anything else.
//     A replay observes the claim; any other reuse conflicts.
//   - admission: the dev-server research helper is the only enforcer of the
//     file-only scope. Without it, or when it rejects the grant, the claim is
//     refused before any native contact.
//   - dispatch: "unknown" is durable before tmux sees the pane. A lost answer
//     never resubmits; an unresolved dispatch stays unknown.
//   - binding: the first proven SessionStart in the created pane binds the
//     stock process and conversation. The assignment binding exists only after
//     provider-runtime proves the stock root reproduces the brief byte for byte.
//   - notices: a dialog is the single unresolved tool request while the bound
//     process's own status reports a pending confirmation.
//   - seal: a bound completed or unknown answer is sealed once and retired by ack.
//
// Any changed foreground, home or conversation leaves the assignment unresolved.
type Assignment struct {
	InputStage      string                 `json:"inputStage"`
	AttemptedAt     time.Time              `json:"attemptedAt,omitzero"`
	OpenedAt        time.Time              `json:"openedAt,omitzero"`
	InputID         string                 `json:"inputId"`
	ExpectedLogin   string                 `json:"expectedLogin"`
	LoginObserved   bool                   `json:"loginObserved,omitempty"`
	Runtime         string                 `json:"runtime"`
	FinalOccurrence string                 `json:"finalOccurrence,omitempty"`
	Caller          string                 `json:"caller"`
	BriefSHA256     string                 `json:"briefSha256"`
	Home            string                 `json:"home"`
	Terminal        *api.Target            `json:"terminal,omitempty"`
	HeldPID         processinfo.PID        `json:"heldPid,omitempty"` // raw root observed at birth, before the first native callback
	HeldStart       string                 `json:"heldStart,omitempty"`
	PID             processinfo.PID        `json:"pid,omitempty"`
	Start           string                 `json:"start,omitempty"`
	Conversation    string                 `json:"conversation,omitempty"`
	Binding         *api.AssignmentBinding `json:"binding,omitempty"`
	Notices         []AssignmentNotice     `json:"notices,omitempty"`
	Result          *api.ReviewAsideResult `json:"result,omitempty"`
	Unresolved      string                 `json:"unresolved,omitempty"`
	Retirement      string                 `json:"retirement,omitempty"`
	FinalStopAt     time.Time              `json:"finalStopAt,omitzero"`
	Acknowledged    bool                   `json:"acknowledged,omitempty"`
}

// AssignmentNotice is one proven dialog. Its sequence is its position plus one.
type AssignmentNotice struct {
	ID      string `json:"id"`
	Pending bool   `json:"pending"`
}

var ErrAssignmentAcknowledged = errors.New("assignment result acknowledged")

func (manager *Manager) assignmentDir(id string) string {
	return filepath.Join(filepath.Dir(manager.recovery.path), "agent-assignments", id)
}

func researchHelper() (string, error) {
	if selected := os.Getenv("SKID_AGY_RESEARCH_HELPER"); selected != "" {
		if !filepath.IsAbs(selected) {
			return "", errors.New("research helper must be absolute")
		}
		return filepath.EvalSymlinks(selected)
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "dev-server", "agy-research"), err
}

func nativeResearchAvailable() bool {
	if runtime.GOOS != "darwin" || syscall.Access("/usr/bin/sandbox-exec", 1) != nil {
		return false
	}
	helper, err := researchHelper()
	return err == nil && syscall.Access(helper, 1) == nil
}

func assignmentDigest(request api.AgentLaunchRequest, caller string) (string, error) {
	encoded, err := json.Marshal(struct {
		Request api.AgentLaunchRequest
		Caller  string
	}{request, caller})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(encoded)), nil
}

// Replays keep the original caller authority even when its parent is offline.
func (manager *Manager) AssignmentReplay(ctx context.Context, id string, request api.AgentLaunchRequest, caller string) (api.AgentLaunchReceipt, bool, error) {
	birth, err := manager.readBirth(id)
	if errors.Is(err, os.ErrNotExist) {
		return api.AgentLaunchReceipt{}, false, nil
	}
	if err != nil {
		return api.AgentLaunchReceipt{}, true, err
	}
	digest, err := assignmentDigest(request, caller)
	if err != nil {
		return api.AgentLaunchReceipt{}, true, err
	}
	if birth.Assignment == nil || birth.Digest != digest {
		return api.AgentLaunchReceipt{}, true, ErrAgentLaunchConflict
	}
	receipt, err := manager.observeAssignmentBirth(ctx, birth, nil)
	return receipt, true, err
}

// LaunchAssignment claims, admits and dispatches one assignment.
func (manager *Manager) LaunchAssignment(ctx context.Context, id string, request api.AgentLaunchRequest, caller string) (api.AgentLaunchReceipt, error) {
	return manager.launchAssignment(ctx, id, request, caller, nil)
}
func (manager *Manager) launchAssignment(ctx context.Context, id string, request api.AgentLaunchRequest, caller string, permit *LifecycleLaunchPermit) (api.AgentLaunchReceipt, error) {
	if !request.ValidAssignment(id) || caller == "" {
		return api.AgentLaunchReceipt{}, errors.New("invalid native assignment")
	}
	if err := manager.acquire(ctx); err != nil {
		return api.AgentLaunchReceipt{}, err
	}
	var confirmed tmuxclient.ServerIdentity
	defer manager.finishLaunchMutation(ctx, &confirmed, permit)
	digest, err := assignmentDigest(request, caller)
	if err != nil {
		return api.AgentLaunchReceipt{}, err
	}
	birth, err := manager.readBirth(id)
	if err == nil {
		if birth.Digest != digest {
			return api.AgentLaunchReceipt{}, ErrAgentLaunchConflict
		}
		return birth.Receipt, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return api.AgentLaunchReceipt{}, err
	}
	a := request.Assignment
	profile, found := manager.Profile(agentruntime.ProfileKey(request.Profile))
	account, accountErr := agentruntime.AccountScope(profile)
	claim := &assignmentClaim{
		InputID: a.InputID, Caller: caller, Profile: request.Profile, ExpectedAccount: request.ExpectedAccount,
		BriefSHA256: api.BriefSHA256(a.Brief), CWD: request.CWD, Model: request.Model, Effort: request.Effort,
		Parent: a.Parent, Grant: a.Grant, Billing: a.Billing, OwnConversationTaskControl: a.OwnConversationTaskControl,
	}
	birth = agentBirth{
		Digest: digest, Provider: profile.Provider.String(), Account: account, Assignment: claim,
		Receipt: api.AgentLaunchReceipt{Interface: api.LaunchNative, LaunchID: id, NativeInput: &api.NativeInputDisposition{InputID: a.InputID}},
	}
	refuse := func(reason, message string) (api.AgentLaunchReceipt, error) {
		birth.Receipt.State, birth.Receipt.NativeInput.State = "refused", "refused"
		birth.Receipt.Reason, birth.Receipt.Message = reason, message+" nothing was started."
		return birth.Receipt, manager.writeBirth(birth)
	}
	helper, helperErr := researchHelper()
	switch {
	case !found || profile.Provider != agentruntime.ProviderAntigravity || !profile.Supports(api.LaunchNative):
		return refuse("profile_unavailable", "this host has no enrolled agy profile with that key.")
	case profile.AntigravityEnrollment() != "":
		return refuse("profile_unavailable", "this host no longer has the selected agy enrollment.")
	case accountErr != nil || account != request.ExpectedAccount || profile.AccountEmail == "":
		return refuse("account_changed", "the selected agy account changed.")
	case request.Model != nil || request.Effort != nil:
		return refuse("selection_unqualified", "explicit model and effort are not qualified for this native research grant.")
	case api.NativeBriefRefusal(a.Brief) != "":
		return refuse(api.NativeBriefRefusal(a.Brief), "the native terminal cannot preserve this brief verbatim.")
	case a.Grant.Interaction != "default":
		return refuse("plan_unsupported", "stock agy has no qualified plan mode for assignments.")
	}
	if info, err := os.Stat(helper); helperErr != nil || err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return refuse("native_scope_unenforced", "this host has no research helper to enforce the file-only scope.")
	}
	home, err := filepath.EvalSymlinks(profile.Home)
	if err != nil {
		return refuse("account_changed", "the selected agy home is unavailable.")
	}
	reader, readerPin := agynative.CheckAssignmentReader(ctx, home)
	if readerPin == "" {
		return refuse("native_runtime_unavailable", "the native assignment reader is unavailable for this home and executable.")
	}
	// The helper admits only a canonical private workspace named by the input.
	dir := manager.assignmentDir(id)
	if err := os.MkdirAll(filepath.Join(dir, a.InputID), 0o700); err != nil {
		return api.AgentLaunchReceipt{}, err
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return api.AgentLaunchReceipt{}, err
	}
	work, brief := filepath.Join(dir, a.InputID), filepath.Join(dir, "brief")
	// Intent precedes every contact. From here a lost answer observes "unknown".
	birth.Receipt.State = "unknown"
	birth.Receipt.NativeInput.State = "unresolved"
	if err := manager.writeBirth(birth); err != nil {
		return api.AgentLaunchReceipt{}, err
	}
	state := Assignment{
		InputID: a.InputID, Caller: caller, BriefSHA256: claim.BriefSHA256,
		InputStage: "waiting", OpenedAt: time.Now().UTC(), Home: home, Runtime: reader, ExpectedLogin: api.BriefSHA256(strings.ToLower(profile.AccountEmail)),
	}
	if err := writeAssignment(dir, state); err != nil {
		return birth.Receipt, err
	}
	refuseStaged := func(reason, message string) (api.AgentLaunchReceipt, error) {
		receipt, err := refuse(reason, message)
		if err != nil {
			return receipt, err
		}
		return receipt, removeAssignmentStaging(dir, a.InputID)
	}
	grant, err := json.Marshal(struct {
		InputID                    string               `json:"inputId"`
		OwnConversationTaskControl bool                 `json:"ownConversationTaskControl"`
		Files                      []api.AssignmentFile `json:"files"`
	}{a.InputID, a.OwnConversationTaskControl, a.Files})
	if err != nil {
		return birth.Receipt, err
	}
	prepare, cancel := context.WithTimeout(ctx, 30*time.Second)
	command := exec.CommandContext(prepare, helper, "prepare", work)
	command.Stdin = bytes.NewReader(grant)
	err = command.Run()
	cancel()
	if err != nil {
		return refuseStaged("grant_refused", "the research helper refused this grant or corpus.")
	}
	check, cancelCheck := context.WithTimeout(ctx, 15*time.Second)
	output, err := exec.CommandContext(check, helper, "check", work).Output()
	cancelCheck()
	pin := strings.Split(string(output), "\n")
	// The staged grant must still select the image the reader qualified.
	if err != nil || len(pin) != 3 || pin[2] != "" || !validWorkspacePath(pin[0]) || pin[1] != readerPin {
		return refuseStaged("native_unavailable", "the stock agy executable could not be qualified.")
	}
	if err := privatefile.WriteFile(brief, []byte(a.Brief)); err != nil {
		return birth.Receipt, err
	}
	// The file-only primary always asks, even when the caller allowed more.
	birth.Assignment.EffectiveGrant = &api.DelegationModes{Permission: "Supervised", Interaction: "default"}
	if err := manager.writeBirth(birth); err != nil {
		return birth.Receipt, err
	}
	launch := strings.Join([]string{"exec", quoteLaunchArgument(helper), "open", quoteLaunchArgument(work), quoteLaunchArgument(pin[0]), quoteLaunchArgument(pin[1])}, " ")
	terminal := createInput{
		TerminalInput: TerminalInput{CWD: work, NativeProfile: request.Profile, ExpectedAccount: request.ExpectedAccount},
		nativeLaunch:  launch, nativeGeneration: id, holdInput: true, launchPermit: permit,
	}
	if permit != nil {
		terminal.Parent, terminal.Admission, err = permit.parent()
		if err != nil {
			return birth.Receipt, err
		}
	}
	created, err := manager.createLocked(ctx, terminal, &confirmed)
	target := created.Target()
	if target == nil {
		if errors.Is(err, ErrCreateDispatchUnknown) || ctx.Err() != nil {
			return birth.Receipt, nil
		}
		return refuse("launch_refused", "the assignment terminal could not be created.")
	}
	state.Terminal = target
	if owner := created.Session.activeRawOwner; owner != nil && owner.Generation == id {
		if proc, err := processinfo.Observe(processinfo.PID(owner.ShellPID)); err == nil {
			state.HeldPID, state.HeldStart = proc.PID, string(proc.StartIdentity)
		}
	}
	if err := writeAssignment(dir, state); err != nil {
		return birth.Receipt, err
	}
	birth.Receipt.State, birth.Receipt.Target = "created", target
	birth.Receipt.NativeInput.State = "claimed"
	return birth.Receipt, manager.writeBirth(birth)
}

func writeAssignment(dir string, a Assignment) error {
	data, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(filepath.Join(dir, "state.json"), data)
}

func readAssignment(dir string) (Assignment, error) {
	var a Assignment
	data, err := privatefile.Read(filepath.Join(dir, "state.json"), 1<<20)
	if err == nil {
		err = strictjson.Decode(data, &a)
	}
	return a, err
}

// A restart only looks for the original raw generation. A recycled pane number
// cannot become a child. Taking the mutation lock distinguishes a live launch
// from an interrupted one before returning a terminal unknown.
func (manager *Manager) observeAssignmentBirth(ctx context.Context, birth agentBirth, permit *LifecycleLaunchPermit) (api.AgentLaunchReceipt, error) {
	if permit != nil && (permit.Generation != birth.Receipt.LaunchID || permit.AssignmentCaller == "" || permit.AssignmentCaller != birth.Assignment.Caller || api.AssignmentLaunchID(birth.Assignment.InputID) != permit.Generation) {
		return api.AgentLaunchReceipt{}, ErrAgentLaunchConflict
	}
	if birth.Receipt.State == "unknown" {
		if err := manager.acquire(ctx); err != nil {
			return birth.Receipt, err
		}
		defer manager.release()
		var err error
		birth, err = manager.readBirth(birth.Receipt.LaunchID)
		if err != nil {
			return birth.Receipt, err
		}
		if birth.Receipt.State == "unknown" {
			var recovered *api.Target
			if permit == nil {
				recovered, err = manager.rawGenerationTarget(ctx, birth.Receipt.LaunchID)
			} else {
				var owned api.OwnedBinding
				owned, err = manager.ObserveLifecycleTerminal(ctx, *permit)
				if err == nil {
					target, _ := (api.LiveTarget{Binding: owned}).BindingTarget()
					recovered = &target
				}
			}
			if err != nil {
				return birth.Receipt, err
			}
			if recovered != nil {
				state, err := readAssignment(manager.assignmentDir(birth.Receipt.LaunchID))
				if err != nil {
					return birth.Receipt, err
				}
				if state.Terminal != nil && *state.Terminal != *recovered {
					return birth.Receipt, nil
				}
				state.Terminal = recovered
				if err = writeAssignment(manager.assignmentDir(birth.Receipt.LaunchID), state); err != nil {
					return birth.Receipt, err
				}
				birth.Receipt.State, birth.Receipt.Target = "created", recovered
				if err = manager.writeBirth(birth); err != nil {
					return birth.Receipt, err
				}
			}
		}
	}
	disposition := &api.NativeInputDisposition{InputID: birth.Assignment.InputID, State: "unresolved"}
	if birth.Receipt.State == "refused" {
		disposition.State = "refused"
	}
	if birth.Receipt.State == "created" {
		state, err := readAssignment(manager.assignmentDir(birth.Receipt.LaunchID))
		if err != nil {
			return birth.Receipt, err
		}
		if state.Terminal == nil || birth.Receipt.Target == nil || *state.Terminal != *birth.Receipt.Target {
			return birth.Receipt, errors.New("assignment/launch targets differ")
		}
		birth.Receipt.Assignment = state.Binding
		disposition.ProcessID, disposition.ProcessStart, disposition.ConversationID = int(state.PID), state.Start, state.Conversation
		switch {
		case state.InputStage == "refused":
			disposition.State = "refused"
		case state.Binding != nil:
			disposition.State = "accepted"
		case state.Unresolved == "":
			disposition.State = "claimed"
		}
	}
	birth.Receipt.NativeInput = disposition
	return birth.Receipt, nil
}

func (manager *Manager) rawGenerationTarget(ctx context.Context, generation string) (*api.Target, error) {
	server, present, err := manager.tmux.InspectServer(ctx)
	if err != nil || !present {
		return nil, err
	}
	raw, err := manager.tmux.ReadRawPanes(ctx, server.Identity)
	if err != nil {
		return nil, err
	}
	var target *api.Target
	for id, owners := range raw {
		for _, owner := range owners {
			if owner.Generation != generation {
				continue
			}
			if target != nil {
				return nil, nil
			}
			target = &api.Target{TmuxID: id, IdentityToken: server.Identity.SessionToken(id), PaneID: owner.PaneID}
		}
	}
	return target, nil
}

// Only a proven pre-input refusal can release a held terminal without a seal.
func (a Assignment) preInputRefusal() bool {
	if a.InputStage != "refused" || a.Binding != nil {
		return false
	}
	switch a.Unresolved {
	case "account_changed", "account_unverified", "account_or_terminal_changed", "native_input_not_sent", "native_guard_unavailable", "terminal_command_unsupported", "terminal_text_unsupported":
		return true
	}
	return false
}

func (a Assignment) retirementDue() bool {
	return a.Retirement == "pending" || a.Retirement == "" && a.preInputRefusal()
}

// AssignmentClaim reads the immutable claim and launch receipt for input.
func (manager *Manager) AssignmentClaim(input string) (api.AgentLaunchReceipt, string, error) {
	birth, err := manager.readBirth(api.AssignmentLaunchID(input))
	if err != nil {
		return api.AgentLaunchReceipt{}, "", err
	}
	if birth.Assignment == nil || birth.Assignment.InputID != input {
		return api.AgentLaunchReceipt{}, "", os.ErrNotExist
	}
	return birth.Receipt, birth.Assignment.Caller, nil
}

// ReconcileAssignment advances a created assignment from its recorded native
// evidence and returns its custody record.
func (manager *Manager) ReconcileAssignment(ctx context.Context, input string) (Assignment, error) {
	receipt, _, err := manager.AssignmentClaim(input)
	if err != nil {
		return Assignment{}, err
	}
	dir := manager.assignmentDir(receipt.LaunchID)
	if receipt.State != "created" {
		return Assignment{}, nil
	}
	lock, err := privatefile.Lock(ctx, filepath.Join(dir, "state.lock"))
	if err != nil {
		return Assignment{}, err
	}
	defer lock.Close()
	a, err := readAssignment(dir)
	if err == nil && a.retirementDue() {
		return a, manager.retireAssignment(ctx, dir, &a)
	}
	if err != nil || a.Result != nil || a.Unresolved != "" || a.Terminal == nil {
		return a, err
	}
	before, _ := json.Marshal(a)
	err = manager.advanceAssignment(ctx, dir, &a)
	if err != nil && a.Binding != nil && a.Result == nil {
		a.Unresolved = ""
	} // Retain notices and binding; retry an incomplete seal.
	if after, _ := json.Marshal(a); !bytes.Equal(before, after) {
		if writeErr := writeAssignment(dir, a); writeErr != nil {
			return Assignment{}, errors.Join(err, writeErr)
		}
	}
	return a, err
}

func (manager *Manager) advanceAssignment(ctx context.Context, dir string, a *Assignment) error {
	switch {
	case a.InputStage == "refused":
		return nil
	case a.InputStage == "waiting":
	case a.InputStage == "attempted" && !a.AttemptedAt.IsZero() && a.PID > 0 && a.Start != "" && api.ValidUUID(a.Conversation):
	default:
		a.Unresolved = "input_stage_unconfirmed"
		return manager.sealUnresolved(dir, a)
	}
	events, err := agynative.AssignmentEvents(ctx, a.InputID)
	if err != nil {
		return err
	}
	pane := a.Terminal.IdentityToken + "/" + a.Terminal.PaneID
	nativeInputObserved, invocationObserved, invocationDenied := false, false, false
	var stop *assignmentClose
	resolved := map[string]bool{}
	for _, e := range events {
		if e.Pane != pane {
			continue
		}
		if stop != nil {
			// This execution has closed. A later invocation can only delimit its
			// native steps; its own denial, status and final cannot answer the task.
			if stop.next == nil && e.PID == a.PID && string(e.Start) == a.Start && e.Conversation == a.Conversation && e.Home == a.Home &&
				e.Event == "PreInvocation" && (e.InvocationDecision == "execution_closed" || e.InvocationDecision == "permit_absent") &&
				e.Invocation != nil && *e.Invocation == 0 && e.InitialSteps != nil && *e.InitialSteps > 1 && api.ValidSHA256(e.LastUserInputSHA256) {
				stop.next = &nextNativeInput{*e.InitialSteps - 1, e.LastUserInputSHA256}
			}
			continue
		}
		if a.PID == 0 {
			if e.Event != "SessionStart" && e.Event != "Status" {
				continue
			}
			if e.Home != a.Home {
				a.Unresolved = "home_changed"
				return nil
			}
			a.PID, a.Start, a.Conversation = e.PID, string(e.Start), e.Conversation
		}
		switch {
		case e.PID != a.PID || string(e.Start) != a.Start:
			a.Unresolved = "foreground_changed"
		case e.Conversation != a.Conversation || e.Home != a.Home:
			a.Unresolved = "conversation_changed"
		}
		if a.Unresolved != "" {
			return manager.sealUnresolved(dir, a)
		}
		if e.Event != "Status" || e.Tool != "" {
			nativeInputObserved = true
		}
		switch e.Event {
		case "SessionStart":
			if a.InputStage == "waiting" {
				a.InputStage, a.Unresolved = "refused", "input_already_present"
				return nil
			}
		case "Status":
			if e.Account != a.ExpectedLogin {
				if a.InputStage == "waiting" {
					a.InputStage, a.Retirement = "refused", "pending"
				}
				a.Unresolved = "account_changed"
				return manager.sealUnresolved(dir, a)
			}
			a.LoginObserved = true
			if e.Tool != "" && !containsNotice(a.Notices, e.Tool) {
				a.Notices = append(a.Notices, AssignmentNotice{ID: e.Tool, Pending: true})
			}
		case "PreInvocation":
			invocationObserved = true
			invocationDenied = e.InvocationDecision != "" && e.InvocationDecision != "first" && e.InvocationDecision != "continue"
		case "PostToolUse":
			resolved[e.Tool] = true
		case "Stop":
			stop = &assignmentClose{AssignmentEvent: e}
		}
	}
	if a.InputStage == "waiting" && !a.LoginObserved && time.Since(a.OpenedAt) > 2*time.Minute {
		start, err := workload.AutomaticStart(ctx, workload.Shell, api.AssignmentLaunchID(a.InputID))
		if err != nil || start.Queued {
			return err
		}
		if start.Entered.IsZero() || time.Since(start.Entered) > 2*time.Minute {
			a.InputStage, a.Unresolved = "refused", "account_unverified"
			return nil
		}
	}
	if a.PID == 0 {
		target, err := manager.rawGenerationTarget(ctx, api.AssignmentLaunchID(a.InputID))
		if err != nil {
			return err
		}
		if target == nil || *target != *a.Terminal {
			a.Unresolved = "foreground_unconfirmed"
		}
		return nil
	}
	if a.InputStage == "waiting" {
		if !a.LoginObserved {
			return nil
		}
		return manager.submitAssignmentInput(ctx, dir, a)
	}
	for i := range a.Notices {
		a.Notices[i].Pending = a.Notices[i].Pending && !resolved[a.Notices[i].ID]
	}
	if !a.LoginObserved {
		if assignmentProcessGone(a) {
			a.Unresolved = "account_unverified"
		}
		return nil
	}
	reply, err := assignmentRuntime(ctx, *a, stop, 0)
	attemptedAt := a.AttemptedAt
	// A reservation is durable before the paste. A restart must never resubmit it.
	// Expire only unbound silence, never a native turn or a pending permission.
	if a.InputStage == "attempted" && a.Binding == nil && reply.Root == nil && !nativeInputObserved && time.Since(attemptedAt) >= 2*time.Minute {
		if err := agynative.CloseInvocation(a.InputID); err != nil {
			return err
		}
		a.Unresolved = "dispatch_unconfirmed"
		return nil
	}
	// A partially flushed native root can precede its first invocation callback.
	if a.InputStage == "attempted" && a.Binding == nil && !invocationObserved && stop == nil && reply.State == "unknown" && time.Since(attemptedAt) < 2*time.Minute {
		return nil
	}
	if err != nil && !invocationDenied {
		if stop == nil && assignmentProcessGone(a) {
			a.Unresolved = "exited_without_close"
			return manager.sealUnresolved(dir, a)
		}
		return err
	}
	if reply.Conversation != "" && reply.Conversation != a.Conversation {
		return errors.New("reader conversation does not match assignment")
	}
	if reply.Root != nil {
		if reply.Conversation != a.Conversation || reply.Root.OccurrenceID == "" || !api.ValidUUID(reply.Root.ExecutionID) || reply.Root.SHA256 != a.BriefSHA256 {
			return errors.New("reader root does not match assignment")
		}
		bound := api.AssignmentBinding{InputID: a.InputID, BriefSHA256: a.BriefSHA256, ConversationID: a.Conversation, AcceptedItem: reply.Root.OccurrenceID, ActualRoot: reply.Root.ExecutionID}
		if a.Binding != nil && *a.Binding != bound {
			a.Unresolved = "root_changed"
			return manager.sealUnresolved(dir, a)
		}
		a.Binding = &bound
	}
	if invocationDenied {
		a.Unresolved = "invocation_refused"
		return manager.sealUnresolved(dir, a)
	}
	switch reply.State {
	case "completed":
		return manager.sealAnswer(ctx, dir, a, stop, reply)
	case "unknown":
		// The user step may reach the native store just before its hook is journaled.
		if stop != nil && stop.next == nil && stop.FullyIdle != nil && *stop.FullyIdle && stop.TerminationReason == "NO_TOOL_CALL" && reply.Reason == "other_execution" && time.Since(stop.At) < 2*time.Minute {
			return nil
		}
		a.Unresolved = reply.Reason
		return manager.sealUnresolved(dir, a)
	}
	if stop == nil {
		if assignmentProcessGone(a) {
			a.Unresolved = "exited_without_close"
			return manager.sealUnresolved(dir, a)
		}
	}
	return nil
}

// The native child is a direct exec in a fresh raw pane. Neither the corpus nor
// the brief names an ordinary caller workspace. Only this transition may put
// the brief on its terminal; a recovery after "attempted" observes the root.
func (manager *Manager) submitAssignmentInput(ctx context.Context, dir string, a *Assignment) error {
	start := processinfo.StartIdentity(a.Start)
	owner, err := manager.rawOwner(ctx, TerminalTargetFrom(*a.Terminal), api.AssignmentLaunchID(a.InputID))
	if err != nil {
		return err
	}
	verify := func() error {
		f, err := processinfo.Observe(a.PID)
		if err != nil || f.StartIdentity != start || owner.ShellPID != int(a.PID) {
			return tmuxclient.ErrTargetChanged
		}
		if actor, ok := agentruntime.Classify(f); !ok || actor.Provider != agentruntime.ProviderAntigravity {
			return tmuxclient.ErrTargetChanged
		}
		sample, ok := agynative.Read(a.Terminal.IdentityToken, a.Terminal.PaneID, a.PID, start)
		if !ok || sample.Status.ObservedAt.Before(a.OpenedAt) || sample.Status.ConversationID != a.Conversation || sample.Status.State != "idle" ||
			sample.Login == "" || api.BriefSHA256(strings.ToLower(sample.Login)) != a.ExpectedLogin {
			return tmuxclient.ErrTargetChanged
		}
		return nil
	}
	if err := verify(); err != nil {
		a.InputStage, a.Unresolved = "refused", "account_or_terminal_changed"
		return nil
	}
	brief, err := privatefile.Read(filepath.Join(dir, "brief"), api.PromptWireLimit)
	if err != nil {
		return err
	}
	if api.BriefSHA256(string(brief)) != a.BriefSHA256 {
		return errors.New("assignment brief changed")
	}
	if reason := api.NativeBriefRefusal(string(brief)); reason != "" {
		a.InputStage, a.Unresolved = "refused", reason
		return nil
	}
	a.InputStage, a.AttemptedAt = "attempted", time.Now().UTC()
	if err := writeAssignment(dir, *a); err != nil {
		return err
	}
	permit := agynative.InvocationPermit{InputID: a.InputID, Pane: a.Terminal.IdentityToken + "/" + a.Terminal.PaneID, Home: a.Home, Account: a.ExpectedLogin,
		PID: a.PID, Start: start, Conversation: a.Conversation, BriefSHA256: a.BriefSHA256}
	if err := agynative.AllowInvocation(permit); err != nil {
		a.InputStage, a.Unresolved = "refused", "native_guard_unavailable"
		return nil
	}
	err = manager.tmux.PasteFirstInput(ctx, *owner, int(a.PID), "", string(brief), "", verify)
	if err != nil && !errors.Is(err, tmuxclient.ErrWriteUnknown) {
		a.InputStage, a.Unresolved = "refused", "native_input_not_sent"
	}
	return err
}

func assignmentProcessGone(a *Assignment) bool {
	o, err := processinfo.Observe(a.PID)
	return errors.Is(err, processinfo.ErrProcessAbsent) || err == nil && string(o.StartIdentity) != a.Start
}

func containsNotice(notices []AssignmentNotice, id string) bool {
	for _, n := range notices {
		if n.ID == id {
			return true
		}
	}
	return false
}

// An unbound assignment has no seal: without a proven root nothing may answer it.
func (manager *Manager) sealUnresolved(dir string, a *Assignment) error {
	if err := agynative.CloseInvocation(a.InputID); err != nil {
		return err
	}
	if a.Binding == nil {
		return nil
	}
	if err := privatefile.WriteFile(filepath.Join(dir, "result"), nil); err != nil {
		return err
	}
	empty := sha256.Sum256(nil)
	a.Result = &api.ReviewAsideResult{ActualRoot: a.Binding.ActualRoot, State: api.ReviewResultUnknown, Reason: a.Unresolved, SHA256: hex.EncodeToString(empty[:])}
	return nil
}

func (manager *Manager) sealAnswer(ctx context.Context, dir string, a *Assignment, stop *assignmentClose, first runtimeResult) error {
	final := first.Final
	if stop == nil || stop.FullyIdle == nil || !*stop.FullyIdle || final == nil || a.Binding == nil || final.OccurrenceID == "" || !api.ValidSHA256(final.SHA256) {
		return errors.New("reader did not bind final")
	}
	if final.Bytes <= 0 || final.Bytes > api.ReviewResultLimit {
		a.Unresolved = "final_unsupported"
		return manager.sealUnresolved(dir, a)
	}
	var answer []byte
	for page := first; ; {
		if page.State != "completed" || page.Final == nil || page.Root == nil || page.Conversation != a.Conversation || page.Root.ExecutionID != a.Binding.ActualRoot || page.Root.SHA256 != a.BriefSHA256 || page.Root.OccurrenceID != a.Binding.AcceptedItem ||
			page.Final.OccurrenceID != final.OccurrenceID || page.Final.SHA256 != final.SHA256 || page.Final.Bytes != final.Bytes || page.Final.Offset != len(answer) {
			return errors.New("assignment final pages disagree")
		}
		chunk, err := base64.StdEncoding.Strict().DecodeString(page.Final.ChunkBase64)
		if err != nil {
			return err
		}
		if len(chunk) == 0 || len(chunk) > final.Bytes-len(answer) {
			return errors.New("reader final page made invalid progress")
		}
		answer = append(answer, chunk...)
		if page.Final.NextOffset == nil {
			break
		}
		if *page.Final.NextOffset != len(answer) || len(answer) > final.Bytes {
			return errors.New("assignment final pages disagree")
		}
		if page, err = assignmentRuntime(ctx, *a, stop, len(answer)); err != nil {
			return err
		}
	}
	sum := sha256.Sum256(answer)
	if len(answer) != final.Bytes || hex.EncodeToString(sum[:]) != final.SHA256 {
		return errors.New("assignment final does not match its digest")
	}
	if len(answer) > api.ReviewResultLimit || !utf8.Valid(answer) || bytes.IndexByte(answer, 0) >= 0 {
		a.Unresolved = "final_unsupported"
		return manager.sealUnresolved(dir, a)
	}
	if err := privatefile.WriteFile(filepath.Join(dir, "result"), answer); err != nil {
		return err
	}
	if err := agynative.CloseInvocation(a.InputID); err != nil {
		return err
	}
	a.FinalStopAt, a.FinalOccurrence = stop.At, final.OccurrenceID
	a.Result = &api.ReviewAsideResult{ActualRoot: a.Binding.ActualRoot, State: api.ReviewResultAnswered, Length: len(answer), SHA256: final.SHA256}
	return nil
}

type runtimeResult struct {
	Conversation string `json:"conversationId"`
	State        string `json:"state"`
	Reason       string `json:"reason"`
	Root         *struct {
		OccurrenceID string `json:"occurrenceId"`
		ExecutionID  string `json:"executionId"`
		SHA256       string `json:"sha256"`
	} `json:"root"`
	Final *struct {
		OccurrenceID string `json:"occurrenceId"`
		Bytes        int    `json:"bytes"`
		SHA256       string `json:"sha256"`
		Offset       int    `json:"offset"`
		ChunkBase64  string `json:"chunkBase64"`
		NextOffset   *int   `json:"nextOffset"`
	} `json:"final"`
}

// assignmentRuntime asks provider-runtime, the only native transcript decoder.
// "unavailable" is transient; any other refusal leaves the assignment unknown.
// The first native Stop owns the close. A denied successor supplies a distinct
// user occurrence only when the reader can verify its exact native boundary.
type nextNativeInput struct {
	StepIndex int    `json:"stepIndex"`
	SHA256    string `json:"sha256"`
}
type assignmentClose struct {
	agynative.AssignmentEvent
	next *nextNativeInput
}

func assignmentRuntime(ctx context.Context, a Assignment, stop *assignmentClose, offset int) (runtimeResult, error) {
	type closeEvidence struct {
		NextInput           *nextNativeInput `json:"nextInput,omitempty"`
		FullyIdle           bool             `json:"fullyIdle"`
		TerminationReason   string           `json:"terminationReason"`
		LastUserInputSHA256 string           `json:"lastUserInputSha256"`
	}
	request := struct {
		Home           string         `json:"home"`
		ConversationID string         `json:"conversationId"`
		BriefSHA256    string         `json:"briefSha256"`
		Close          *closeEvidence `json:"close,omitempty"`
		FinalOffset    int            `json:"finalOffset"`
	}{Home: a.Home, ConversationID: a.Conversation, BriefSHA256: a.BriefSHA256, FinalOffset: offset}
	if stop != nil {
		if stop.FullyIdle == nil || stop.LastUserInputSHA256 == "" {
			return runtimeResult{State: "unknown", Reason: "close_incomplete"}, nil
		}
		request.Close = &closeEvidence{stop.next, *stop.FullyIdle, stop.TerminationReason, stop.LastUserInputSHA256}
	}
	input, err := json.Marshal(request)
	if err != nil {
		return runtimeResult{}, err
	}
	call, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	command := exec.CommandContext(call, a.Runtime)
	command.Stdin = bytes.NewReader(input)
	output, runErr := command.Output()
	var reply struct {
		OK     bool          `json:"ok"`
		Result runtimeResult `json:"result"`
		Error  *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(output, &reply); err != nil {
		return runtimeResult{}, errors.Join(errors.New("provider-runtime unavailable"), runErr)
	}
	switch {
	case reply.OK && runErr == nil:
		switch reply.Result.State {
		case "pending", "completed":
			return reply.Result, nil
		case "unknown":
			if reply.Result.Reason != "" && len(reply.Result.Reason) <= 128 && strings.Trim(reply.Result.Reason, "abcdefghijklmnopqrstuvwxyz0123456789_") == "" {
				return reply.Result, nil
			}
		}
		return runtimeResult{State: "unknown", Reason: "runtime_response_invalid"}, nil
	case reply.Error != nil && reply.Error.Code == "unavailable":
		return runtimeResult{}, errors.New("provider-runtime store unavailable")
	case reply.Error != nil:
		return runtimeResult{State: "unknown", Reason: "runtime_" + reply.Error.Code}, nil
	}
	return runtimeResult{}, errors.Join(errors.New("provider-runtime answer invalid"), runErr)
}

// AssignmentAnswer returns the sealed bytes until acknowledgement retires them.
func (manager *Manager) AssignmentAnswer(input string, a Assignment) ([]byte, error) {
	if a.Acknowledged {
		return nil, ErrAssignmentAcknowledged
	}
	data, err := privatefile.Read(filepath.Join(manager.assignmentDir(api.AssignmentLaunchID(input)), "result"), api.ReviewResultLimit)
	if err == nil && (len(data) != a.Result.Length || fmt.Sprintf("%x", sha256.Sum256(data)) != a.Result.SHA256) {
		err = errors.New("assignment seal does not match its result")
	}
	return data, err
}

// AckAssignment retires a sealed result after custody transfers. The caller
// echoes the exact seal and binding; a repeat observes the retirement.
func (manager *Manager) AckAssignment(ctx context.Context, input string, ack api.ReviewInputResultAck) error {
	dir := manager.assignmentDir(api.AssignmentLaunchID(input))
	lock, err := privatefile.Lock(ctx, filepath.Join(dir, "state.lock"))
	if err != nil {
		return err
	}
	defer lock.Close()
	a, err := readAssignment(dir)
	if err != nil {
		return err
	}
	if a.Result == nil || a.Binding == nil || ack.Assignment == nil || ack.NoticeCount == nil || *ack.NoticeCount != len(a.Notices) || a.FinalOccurrence != ack.FinalItem || *a.Result != ack.ReviewAsideResult || *a.Binding != *ack.Assignment {
		return errors.New("acknowledgement does not match the sealed assignment result")
	}
	if !a.Acknowledged {
		a.Acknowledged = true
		a.Retirement = "pending"
		if err := writeAssignment(dir, a); err != nil {
			return err
		}
	}
	return manager.retireAssignment(ctx, dir, &a)
}

// The native store remains the archive. After durable custody, release the
// original assignment's own terminal and supplied corpus when ownership is
// proven. Preserve the evidence for unresolved contact or a changed workspace.
func (manager *Manager) retireAssignment(ctx context.Context, dir string, a *Assignment) error {
	if a.Retirement != "" && a.Retirement != "pending" {
		return nil
	}
	record := func(reason string) error {
		a.Retirement = reason
		return writeAssignment(dir, *a)
	}
	beforeInput := a.preInputRefusal()
	if !beforeInput {
		if !a.Acknowledged || a.Result == nil {
			return errors.New("assignment custody has not transferred")
		}
		if err := os.Remove(filepath.Join(dir, "result")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if a.Result.State != api.ReviewResultAnswered {
			return record("retained_unresolved")
		}
	}
	if err := agynative.CloseInvocation(a.InputID); err != nil {
		return err
	}
	pid, start := a.PID, a.Start
	if beforeInput && a.HeldPID != 0 {
		if pid != 0 && (pid != a.HeldPID || start != a.HeldStart) {
			return record("retained_replaced_process")
		}
		pid, start = a.HeldPID, a.HeldStart
	}
	if a.Terminal == nil || pid <= 0 || start == "" {
		return record("retained_unbound")
	}
	generation := api.AssignmentLaunchID(a.InputID)
	for _, force := range []bool{false, true} {
		observed, err := processinfo.Observe(pid)
		if err != nil && !errors.Is(err, processinfo.ErrProcessAbsent) {
			return err
		}
		if err != nil || string(observed.StartIdentity) != start {
			if beforeInput && !force {
				if errors.Is(err, processinfo.ErrProcessAbsent) {
					return record("retained_unverified_exit")
				}
				return record("retained_replaced_process")
			}
			present, err := manager.tmux.RawGenerationPresent(ctx, generation)
			if err != nil {
				return err
			}
			if present {
				return record("retained_replaced_process")
			}
			break
		}
		owner, err := manager.rawOwner(ctx, TerminalTargetFrom(*a.Terminal), generation)
		if errors.Is(err, ErrTerminalTargetChanged) {
			return record("retained_replaced_terminal")
		}
		if err != nil {
			return err
		}
		if owner.ShellPID != int(pid) {
			return record("retained_replaced_process")
		}
		idle := true
		if !beforeInput {
			sample, ok := agynative.Read(a.Terminal.IdentityToken, a.Terminal.PaneID, pid, processinfo.StartIdentity(start))
			if !ok || sample.Status.ConversationID != a.Conversation || api.BriefSHA256(strings.ToLower(sample.Login)) != a.ExpectedLogin {
				return record("retained_unverified_owner")
			}
			idle = sample.Status.State == "idle"
		}
		events, err := agynative.AssignmentEvents(ctx, a.InputID)
		if err != nil {
			return err
		}
		// Another turn or account after this exact close belongs to the user.
		for _, e := range events {
			if beforeInput {
				if e.Event == "Status" && e.PID == pid && string(e.Start) == start && e.Pane == a.Terminal.IdentityToken+"/"+a.Terminal.PaneID && e.Home == a.Home && e.Conversation == a.Conversation && e.Tool == "" {
					continue
				}
				return record("retained_changed_turn")
			}
			if a.FinalStopAt.IsZero() || e.At.After(a.FinalStopAt) && (e.Event != "Status" || e.Tool != "" || e.Conversation != a.Conversation || e.Account != a.ExpectedLogin) {
				return record("retained_changed_turn")
			}
		}
		// A redraw following the native Stop may arrive after ack.
		if !idle {
			return nil
		}
		if err := manager.tmux.RetireAssignment(ctx, *owner, int(pid), beforeInput, force); err != nil {
			if errors.Is(err, tmuxclient.ErrTargetChanged) {
				return record("retained_changed_terminal")
			}
			return err
		}
		if manager.waitAssignmentExit(ctx, generation, pid, start) {
			break
		}
		if force || ctx.Err() != nil {
			return record("retained_exit_unconfirmed")
		}
		// Recheck the process, native turn and held pane before the final signal.
	}
	if err := removeAssignmentStaging(dir, a.InputID); err != nil {
		return err
	}
	return record("retired")
}

func removeAssignmentStaging(dir, input string) error {
	// The research helper stages only the research subtree. A sibling created
	// by another owner is outside the grant.
	work := filepath.Join(dir, input)
	if err := os.RemoveAll(filepath.Join(work, "research")); err != nil {
		return err
	}
	if err := os.Remove(work); err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOTEMPTY) {
		return err
	}
	if err := os.Remove(filepath.Join(dir, "brief")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// An absent pane alone does not prove the original stock process stopped.
func (manager *Manager) waitAssignmentExit(ctx context.Context, generation string, pid processinfo.PID, start string) bool {
	wait, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	tick := time.NewTicker(40 * time.Millisecond)
	defer tick.Stop()
	for {
		proc, err := processinfo.Observe(pid)
		if errors.Is(err, processinfo.ErrProcessAbsent) || err == nil && string(proc.StartIdentity) != start {
			present, err := manager.tmux.RawGenerationPresent(wait, generation)
			if err == nil && !present {
				return true
			}
		}
		select {
		case <-wait.Done():
			return false
		case <-tick.C:
		}
	}
}

// AssignmentCaller names the member that claimed an assignment birth.
func (manager *Manager) AssignmentCaller(id string) (string, error) {
	birth, err := manager.readBirth(id)
	if err != nil {
		return "", err
	}
	if birth.Assignment == nil {
		return "", os.ErrNotExist
	}
	return birth.Assignment.Caller, nil
}

// ActiveAssignments lists assignments that await a seal or their confirmed terminal cleanup.
func (manager *Manager) ActiveAssignments() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(filepath.Dir(manager.recovery.path), "agent-assignments"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var inputs []string
	for _, entry := range entries {
		a, e := readAssignment(manager.assignmentDir(entry.Name()))
		if e == nil && a.Terminal != nil && (a.Result == nil && a.Unresolved == "" || a.retirementDue()) {
			inputs = append(inputs, a.InputID)
		}
	}
	return inputs, err
}
