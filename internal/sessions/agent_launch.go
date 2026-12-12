package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/agynative"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
	"github.com/NielsdaWheelz/skidbladnir/internal/workload"
)

var (
	ErrAgentLaunchConflict             = errors.New("this launch id already describes a different request")
	ErrAgentLaunchProtocol             = errors.New("this host needs a compatible managed worker")
	ErrAgentLaunchPreflightUnavailable = errors.New("the host could not finish inspecting this launch; retry its original id")
)

type agentBirth struct {
	AwaitProviderUntil   time.Time              `json:"awaitProviderUntil,omitzero"`
	ReattachedGeneration string                 `json:"reattachedGeneration,omitempty"`
	RestoreNative        bool                   `json:"restoreNative,omitempty"`
	ResumeThread         string                 `json:"resumeThread,omitempty"` // native address submitted by this specific raw launch
	Digest               string                 `json:"digest"`
	Provider             string                 `json:"provider,omitempty"`
	Account              string                 `json:"account,omitempty"`
	Conversation         *api.AgentConversation `json:"conversation,omitempty"`
	Settings             *agentLaunchSettings   `json:"settings,omitempty"`
	Assignment           *assignmentClaim       `json:"assignment,omitempty"`
	FirstInputRoot       *nativeFirstInputRoot  `json:"firstInputRoot,omitempty"`
	Receipt              api.AgentLaunchReceipt `json:"receipt"`
}

type nativeFirstInputRoot struct {
	PID   processinfo.PID
	Start processinfo.StartIdentity
}

// The digest binds the whole request; the claim keeps what later reads check.
type assignmentClaim struct {
	Profile                    string               `json:"profile"`
	ExpectedAccount            string               `json:"expectedAccount"`
	BriefSHA256                string               `json:"briefSha256"`
	OwnConversationTaskControl bool                 `json:"ownConversationTaskControl"`
	EffectiveGrant             *api.DelegationModes `json:"effectiveGrant,omitempty"`
	CWD                        string               `json:"cwd,omitempty"`
	Model                      *string              `json:"model,omitempty"`
	Effort                     *string              `json:"effort,omitempty"`
	Parent                     *api.AssignmentTask  `json:"parent,omitempty"`
	Grant                      api.DelegationModes  `json:"grant"`
	Billing                    string               `json:"billing"`
	InputID                    string               `json:"inputId"`
	Caller                     string               `json:"caller"`
}

// Settings belong to the birth, independent of the mutable writer lease.
type agentLaunchSettings struct {
	NativeClaudeExplicitBypass bool   `json:"nativeClaudeExplicitBypass,omitempty"` // verified original provider argv
	NativeCodexExplicitBypass  bool   `json:"nativeCodexExplicitBypass,omitempty"`  // observed on this selected native birth
	NativeCodexImage           string `json:"nativeCodexImage,omitempty"`           // executable admitted for this birth
	// A birth can pin its window even when replaying its workspace trust is forbidden.
	OneLaunchWorkspaceTrust bool    `json:"oneLaunchWorkspaceTrust,omitempty"`
	AutoCompactWindow       int     `json:"autoCompactWindow,omitempty"` // zero leaves Claude in charge of its window
	PendingCheckout         bool    `json:"pendingCheckout,omitempty"`
	Profile                 string  `json:"profile"`
	CWD                     string  `json:"cwd"`
	Model                   *string `json:"model,omitempty"`
	Effort                  *string `json:"effort,omitempty"`
	CommandDigest           string  `json:"commandDigest"`
	RouteDigest             string  `json:"routeDigest,omitempty"`
	RecoveryRouteDigest     string  `json:"recoveryRouteDigest,omitempty"` // account route independent of a selected thread

	AdditionalDirectories []string                     `json:"additionalDirectories,omitempty"`
	ActiveAntigravity     bool                         `json:"activeAntigravity,omitempty"`
	NativeAGYSettings     *agynative.EffectiveSettings `json:"nativeAgySettings,omitempty"`
	Family                sessionFamily                `json:"family,omitzero"`
	Label                 string                       `json:"label,omitempty"`
	Objective             string                       `json:"objective,omitempty"`
	Group                 string                       `json:"group,omitempty"`
}

func (settings *agentLaunchSettings) exactReopenAllowed() bool {
	return settings != nil && !settings.PendingCheckout && !settings.OneLaunchWorkspaceTrust
}

// Bind exact recovery to the configured command and credential selector. Each
// dispatch separately qualifies the current provider, helper and worker images.
func launchRouteDigest(mode api.LaunchMode, profile agentruntime.Profile, account, nativeThread string) string {
	selection := []string{string(mode), string(profile.Provider), profile.Command, profile.AuthHome, profile.Home, account, nativeThread}
	encoded, _ := json.Marshal(selection)
	return fmt.Sprintf("%x", sha256.Sum256(encoded))
}

func (settings agentLaunchSettings) matches(other agentLaunchSettings) bool {
	if !settings.exactReopenAllowed() || !other.exactReopenAllowed() ||
		settings.Profile != other.Profile || settings.CWD != other.CWD ||
		!reflect.DeepEqual(settings.Model, other.Model) || !reflect.DeepEqual(settings.Effort, other.Effort) ||
		!slices.Equal(settings.AdditionalDirectories, other.AdditionalDirectories) ||
		settings.ActiveAntigravity != other.ActiveAntigravity || !reflect.DeepEqual(settings.NativeAGYSettings, other.NativeAGYSettings) ||
		settings.AutoCompactWindow != other.AutoCompactWindow {
		return false
	}
	if settings.RouteDigest != "" && other.RouteDigest != "" {
		return settings.RouteDigest == other.RouteDigest
	}
	// Old records retained only the generated command hash. It cannot prove
	// the original route if its physical installation has since changed.
	return settings.CommandDigest == other.CommandDigest
}

func (birth agentBirth) matchesConversation(conversation api.AgentConversation) bool {
	return birth.Conversation != nil && *birth.Conversation == conversation && conversation.MatchesAccount(birth.Provider, birth.Account)
}

func (manager *Manager) exactLaunchSettings(id string, conversation api.AgentConversation) (*agentLaunchSettings, error) {
	birth, err := manager.readBirth(id)
	if err != nil {
		return nil, errors.New("original_launch_settings_unverified")
	}
	return birth.exactSettings(conversation, "")
}

func (birth agentBirth) exactSettings(conversation api.AgentConversation, native string) (*agentLaunchSettings, error) {
	if birth.Receipt.State != "created" || !birth.matchesConversation(conversation) || !birth.Settings.exactReopenAllowed() ||
		native != "" && birth.Receipt.Interface == api.LaunchNative && birth.ResumeThread != native {
		return nil, errors.New("original_launch_settings_unverified")
	}
	return birth.Settings, nil
}

// An explicit recovery carries its original Skid choice, including inherit. A
// saved native thread without a verified Skid birth keeps native defaults.
func (manager *Manager) launchCompactionWindow(profile, account string, conversation *api.AgentConversation, original *agentLaunchSettings) (int, error) {
	if err := manager.claudeCompactionAccount(profile, account); err != nil {
		return 0, err
	}
	if original != nil {
		return original.AutoCompactWindow, nil
	}
	if conversation != nil {
		// The host pins the choice before reserving the writer. A refused or
		// unconfirmed dispatch still carries that choice for an ordinary retry.
		var prior agentBirth
		held, err := manager.readWriter(*conversation)
		if err == nil {
			prior, err = manager.readBirth(held.birthID())
		}
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		if err != nil || prior.Settings == nil || prior.Receipt.State == "reattached" || !prior.matchesConversation(*conversation) {
			return 0, err
		}
		return prior.Settings.AutoCompactWindow, nil
	}
	choice, err := manager.newThreadStore().CompactionWindow(profile, account)
	if err != nil || choice.AutoCompactWindow == nil {
		return 0, err
	}
	if !api.ValidClaudeCompactionWindow(*choice.AutoCompactWindow) {
		return 0, errors.New("the saved claude summary window is outside 100,000–1,000,000 tokens. change it in profile settings or clear it")
	}
	return *choice.AutoCompactWindow, nil
}

func compactionCommand(window int, command string) string {
	value := ""
	if window != 0 {
		value = strconv.Itoa(window)
	}
	return "SKID_MANAGED_AUTO_COMPACT_WINDOW=" + quoteLaunchArgument(value) + " " + command
}

func (manager *Manager) birthPath(id string) string {
	return filepath.Join(filepath.Dir(manager.recovery.path), "agent-launches", id+".json")
}

// LaunchFailure belongs to one birth. A new generation can reuse its state
// socket without inheriting an earlier provider refusal.
func (manager *Manager) LaunchFailure(id, socket string) (string, error) {
	reason, _, err := manager.launchFailure(id, socket)
	return reason, err
}

func (manager *Manager) launchFailure(id, socket string) (string, string, error) {
	if !api.ValidUUID(id) {
		return "", "", errors.New("invalid launch id")
	}
	dir := filepath.Dir(manager.recovery.path)
	if _, err := managedworker.SocketKey(dir, socket); err != nil {
		return "", "", err
	}
	data, err := privatefile.Read(filepath.Join(managedworker.ResultDirectory(dir), "launch-"+filepath.Base(socket)+".failed"), 1<<15)
	if errors.Is(err, os.ErrNotExist) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	var failure struct {
		ID      string `json:"id"`
		State   string `json:"state"`
		Reason  string `json:"reason"`
		Message string `json:"message,omitempty"`
	}
	if strictjson.Decode(data, &failure) != nil || !api.ValidUUID(failure.ID) {
		return "", "", errors.New("invalid worker launch failure record")
	}
	if failure.ID != id {
		return "", "", nil
	}
	if failure.State != "refused" || len(failure.Reason) == 0 || len(failure.Reason) > 96 || strings.Trim(failure.Reason, "abcdefghijklmnopqrstuvwxyz0123456789_-") != "" {
		return "", "", errors.New("invalid worker launch refusal")
	}
	// A refusal is written only after the worker releases its lease. A
	// surviving native process can still hold it after the worker exits.
	generation, err := manager.releasedWorkerGeneration(socket)
	if err != nil || generation != id {
		return "", "", errors.New("the native launch refusal has no verified exit")
	}
	return failure.Reason, failure.Message, nil
}

func (manager *Manager) readBirth(id string) (agentBirth, error) {
	var birth agentBirth
	if !api.ValidUUID(id) {
		return birth, errors.New("invalid launch id")
	}
	data, err := privatefile.Read(manager.birthPath(id), 1<<16)
	if err != nil {
		return birth, err
	}
	return decodeBirth(id, data)
}

func decodeBirth(id string, data []byte) (agentBirth, error) {
	var birth agentBirth
	if strictjson.Decode(data, &birth) != nil || birth.Receipt.LaunchID != id || !api.ValidSHA256(birth.Digest) {
		return birth, errors.New("invalid agent launch record")
	}
	// Records preceding the explicit interface protocol came from exactly two producers.
	if birth.Receipt.Interface == "" {
		if birth.Assignment != nil {
			birth.Receipt.Interface = api.LaunchNative
		} else {
			birth.Receipt.Interface = api.LaunchManaged
		}
	}
	if birth.ResumeThread != "" && (birth.Receipt.Interface != api.LaunchNative || birth.Conversation == nil || !api.ValidUUID(birth.ResumeThread)) {
		return birth, errors.New("invalid native resume binding")
	}
	if !birth.Receipt.Interface.Valid() {
		return birth, errors.New("invalid saved launch interface")
	}
	if birth.Receipt.Open == nil && birth.Receipt.Target != nil && (birth.Receipt.State == "created" || birth.Receipt.State == "reattached") && birth.Receipt.Interface == api.LaunchManaged {
		birth.Receipt.Open = &api.SessionOpen{Kind: "managed", Target: birth.Receipt.Target}
	}
	if settings := birth.Settings; settings != nil &&
		(settings.Profile == "" || !validWorkspacePath(settings.CWD) || !api.ValidSHA256(settings.CommandDigest) ||
			settings.RouteDigest != "" && !api.ValidSHA256(settings.RouteDigest) ||
			settings.NativeCodexImage != "" && (!birth.selectedNativeCodex() || !api.ValidSHA256(settings.NativeCodexImage)) ||
			settings.AutoCompactWindow != 0 && (birth.Provider != agentruntime.ProviderClaude.String() || !api.ValidClaudeCompactionWindow(settings.AutoCompactWindow))) {
		return birth, errors.New("invalid saved agent launch settings")
	}
	target := birth.Receipt.Target
	for _, target := range []*api.Target{target, birth.Receipt.Terminal} {
		if target == nil {
			continue
		}
		if target.ConversationID != "" {
			if !api.ValidUUID(target.ConversationID) || birth.Conversation == nil || birth.Conversation.Thread != target.ConversationID ||
				*target != (api.Target{ConversationID: target.ConversationID}) {
				return birth, errors.New("invalid managed launch target")
			}
			continue
		}
		if _, err := parseLifetime(target.TmuxID, target.IdentityToken); err != nil || !tmux.ValidID(target.PaneID, '%') {
			return birth, errors.New("invalid agent launch target")
		}
	}
	if birth.Receipt.Terminal != nil && birth.Receipt.State != "refused" {
		return birth, errors.New("invalid refused agent terminal")
	}
	if a := birth.Assignment; a != nil && (api.AssignmentLaunchID(a.InputID) != id || a.Caller == "" || birth.Receipt.State == "reattached" || birth.Settings != nil || birth.Conversation != nil) {
		return birth, errors.New("invalid native assignment claim")
	}
	if input := birth.Receipt.FirstInputID; input != "" && (!api.ValidUUID(input) || birth.Provider != agentruntime.ProviderAntigravity.String() ||
		birth.Receipt.Interface != api.LaunchNative || birth.Receipt.State == "reattached" || birth.Assignment != nil || birth.Settings == nil || !birth.Settings.ActiveAntigravity ||
		birth.Conversation != nil && (birth.Receipt.State != "created" || birth.Conversation.Thread != birth.ResumeThread || !birth.matchesConversation(*birth.Conversation))) {
		return birth, errors.New("invalid native first input claim")
	}
	if root := birth.FirstInputRoot; (root != nil) != (birth.Receipt.FirstInputID != "" && birth.Receipt.State == "created") ||
		root != nil && (root.PID <= 0 || root.Start == "") {
		return birth, errors.New("invalid native first input receiver")
	}
	switch birth.Receipt.State {
	case "created", "reattached":
		if target == nil || birth.Receipt.Reason != "" {
			return birth, errors.New("invalid completed agent birth")
		}
	case "refused":
		if target != nil || birth.Receipt.Reason == "" {
			return birth, errors.New("invalid refused agent birth")
		}
	case "unknown":
	default:
		return birth, errors.New("invalid agent launch state")
	}
	return birth, nil
}

func (manager *Manager) writeBirth(birth agentBirth) error {
	if birth.Receipt.Interface == api.LaunchManaged && birth.Receipt.Target != nil && (birth.Receipt.State == "created" || birth.Receipt.State == "reattached") {
		birth.Receipt.Open = &api.SessionOpen{Kind: "managed", Target: birth.Receipt.Target}
	}
	data, err := json.Marshal(birth)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(manager.birthPath(birth.Receipt.LaunchID), data)
}

func (manager *Manager) AgentLaunch(ctx context.Context, id string) (api.AgentLaunchReceipt, error) {
	return manager.observeLaunch(ctx, id, nil)
}

func (manager *Manager) observeLaunch(ctx context.Context, id string, permit *LifecycleLaunchPermit) (api.AgentLaunchReceipt, error) {
	birth, err := manager.readBirth(id)
	if err != nil {
		return birth.Receipt, err
	}
	if birth.Assignment != nil {
		return manager.observeAssignmentBirth(ctx, birth, permit)
	}
	if birth.Receipt.State != "unknown" {
		// The lifecycle owner settles the original effect. External reads get today's action.
		if permit != nil && birth.selectedNativeCodex() {
			return birth.Receipt, nil
		}
		return manager.currentLaunchOpen(ctx, birth), nil
	}
	if err := manager.acquire(ctx); err != nil {
		return api.AgentLaunchReceipt{}, err
	}
	defer manager.release()
	birth, err = manager.readBirth(id)
	if err != nil {
		return api.AgentLaunchReceipt{}, err
	}
	if permit == nil && birth.Receipt.State != "unknown" {
		return manager.currentLaunchOpen(ctx, birth), nil
	}
	receipt := manager.observeAgentBirth(ctx, birth, permit)
	if receipt.Open == nil && receipt.Interface == api.LaunchManaged && receipt.Target != nil && (receipt.State == "created" || receipt.State == "reattached") {
		receipt.Open = &api.SessionOpen{Kind: "managed", Target: receipt.Target}
	}
	return receipt, nil
}

func (manager *Manager) observeAgentBirth(ctx context.Context, birth agentBirth, permit *LifecycleLaunchPermit) api.AgentLaunchReceipt {
	if birth.Receipt.Interface == api.LaunchNative {
		return manager.observeNativeBirth(ctx, birth, permit, nil)
	}
	return manager.observeBirth(ctx, birth)
}

// Progress is written by the restoring worker and names both identities of its selected visit.
func (manager *Manager) readArchiveProgress(birth agentBirth) (state, native string) {
	if birth.Conversation == nil || birth.Settings == nil || birth.Provider != "Codex" {
		return "", ""
	}
	id := birth.Receipt.LaunchID
	data, err := privatefile.Read(filepath.Join(managedworker.ResultDirectory(filepath.Dir(manager.recovery.path)), "launch-"+id+".native-archive"), 1<<15)
	var progress struct {
		Launch  string `json:"launch"`
		Public  string `json:"public"`
		Native  string `json:"native"`
		Account string `json:"account"`
		CWD     string `json:"cwd"`
		Profile string `json:"profile"`
		State   string `json:"state"`
	}
	if err != nil || strictjson.Decode(data, &progress) != nil || progress.Launch != id ||
		progress.Public != birth.Conversation.Thread || !api.ValidUUID(progress.Native) || progress.Account != birth.Account ||
		progress.CWD != birth.Settings.CWD || progress.Profile != birth.Settings.Profile {
		return "", ""
	}
	switch progress.State {
	case "requested", "restored", "restored_already_open":
		return progress.State, progress.Native
	}
	return "", ""
}

func (manager *Manager) nativeRestoreObserved(ctx context.Context, birth agentBirth, native string) bool {
	c := *birth.Conversation
	profile, found := manager.Profile(agentruntime.ProfileKey(birth.Settings.Profile))
	if !found {
		return false
	}
	app, current, err := manager.conversationIDs(ctx, c.Provider, c.Account, birth.Settings.CWD, c.Thread, false)
	if err != nil || current != native || app != c.Thread {
		return false
	}
	page, err := manager.readAgentConversations(ctx, profile, birth.Settings.CWD, "", c.Thread)
	if err != nil || page.Truncated || len(page.PartialReasons) != 0 || len(page.Conversations) != 1 {
		return false
	}
	row := page.Conversations[0]
	if row.Conversation != c || row.AppOnly || row.NativeArchived {
		return false
	}
	app, current, err = manager.conversationIDs(ctx, c.Provider, c.Account, birth.Settings.CWD, c.Thread, false)
	return err == nil && current == native && app == c.Thread
}

// A pending birth can acquire proof after tmux accepted it but the gateway
// lost its final receipt. Only the original generation may settle that birth.
func (manager *Manager) observeBirth(ctx context.Context, birth agentBirth) api.AgentLaunchReceipt {
	if birth.Receipt.State != "unknown" {
		return manager.currentLaunchOpen(ctx, birth)
	}
	id := birth.Receipt.LaunchID
	var held agentWriter
	var err error
	socket := manager.AgentLaunchSocket(id)
	var archiveState, archiveNative string
	if birth.RestoreNative {
		archiveState, archiveNative = manager.readArchiveProgress(birth)
		birth.Receipt.NativeArchiveRestored = archiveState == "restored" || archiveState == "restored_already_open"
	}

	timeout := 3 * time.Second
	if archiveState == "requested" {
		// The native catalog read has its own six-second budget, between two alias checks.
		timeout = 9 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	reason, message := "", ""
	// The worker recorded the provider’s exact busy response. Its processes
	// may still be exiting; the writer lease separately guards a later start.
	if archiveState == "restored_already_open" {
		reason = archiveState
	}
	superseded := false
	if reason == "" && birth.Conversation != nil {
		held, err = manager.readWriter(*birth.Conversation)
		if err != nil {
			return birth.Receipt
		}
		superseded = held.LaunchID != id
		if superseded && archiveState == "" {
			return birth.Receipt
		}
		socket = held.Socket
	}
	if reason == "" && !superseded {
		var failureErr error
		reason, message, failureErr = manager.launchFailure(id, socket)
		if failureErr != nil {
			return birth.Receipt
		}
	}
	if reason == "" && archiveState == "requested" {
		// The worker durably advances the original launch before resume. After
		// its lease ends a still-requested marker proves resume was never sent.
		exited := superseded
		if !exited {
			generation, err := manager.releasedWorkerGeneration(socket)
			exited = err == nil && generation == id
		}
		if exited {
			stage, native := manager.readArchiveProgress(birth)
			switch {
			case stage == "restored_already_open":
				reason, birth.Receipt.NativeArchiveRestored = stage, true
			case stage == "requested" && native == archiveNative && manager.nativeRestoreObserved(ctx, birth, native):
				reason, birth.Receipt.NativeArchiveRestored = "restored_resume_not_sent", true
			}
		}
	}
	if superseded && reason == "" {
		return birth.Receipt
	}
	if reason != "" || held.NotStarted && birth.Receipt.Target == nil {
		if reason == "" {
			reason = "launch_not_sent"
		}
		done := birth
		done.Receipt.Message = message
		done.Receipt.State, done.Receipt.Reason, done.Receipt.Terminal, done.Receipt.Target = "refused", reason, birth.Receipt.Target, nil
		if manager.writeBirth(done) != nil {
			return birth.Receipt
		}
		return done.Receipt
	}
	if birth.Receipt.Target == nil || birth.Receipt.Target.ConversationID != "" {
		return manager.observeManagedBirth(ctx, birth, held, socket)
	}
	freshSocket := ""
	if birth.Conversation == nil {
		// Fresh threads have no provider id to reserve in advance. The
		// deterministic socket, synced generation marker and scoped live
		// thread identify the effect after a gateway crash.
		data, e := privatefile.Read(manager.workerLockPath(socket), 37)
		if e != nil || string(data) != id+"\n" || !api.ValidSHA256(birth.Account) {
			return birth.Receipt
		}
		thread, e := liveWorkerThread(ctx, socket)
		if e != nil {
			if progress := manager.worktreeLaunchProgress(id, socket); progress != "" {
				birth.Receipt.Reason = progress
			}
			return birth.Receipt
		}
		freshSocket = socket
		c := api.AgentConversation{Provider: birth.Provider, Account: birth.Account, Thread: thread}
		boot, e := processinfo.BootIdentity()
		if e != nil {
			return birth.Receipt
		}
		existing, e := manager.readWriter(c)
		if e != nil && !errors.Is(e, os.ErrNotExist) || e == nil && existing.Socket != socket && !manager.previousWriterExited(existing, boot) {
			return birth.Receipt
		}
		held = agentWriter{LaunchID: id, Conversation: c, Socket: socket, Boot: boot}
	}
	live, err := manager.liveConversation(ctx, held.Conversation, birth.Receipt.Target, freshSocket)
	if err != nil || live == nil || live.Socket != held.Socket || birth.Receipt.Target != nil && birth.Receipt.Target.PaneID != live.Target.PaneID {
		return birth.Receipt
	}
	if target := birth.Receipt.Target; target != nil {
		original, _ := parseLifetime(target.TmuxID, target.IdentityToken)
		current, e := parseLifetime(live.Target.TmuxID, live.Target.IdentityToken)
		if e != nil || original != current {
			return birth.Receipt
		}
	}
	marker, err := privatefile.Read(manager.workerLockPath(held.Socket), 37)
	if err != nil || string(marker) != id+"\n" {
		return birth.Receipt
	}
	held.Target, held.PID, held.Start = live.Target, live.PID, live.Start
	if manager.writeWriter(held) != nil {
		return birth.Receipt
	}
	observed := birth
	if settings := observed.Settings; settings != nil && settings.PendingCheckout {
		checkout, err := readCheckoutProgress(manager.checkoutProgressPath(id), id)
		if err != nil || checkout.State != "bound" || checkout.Socket != filepath.Base(socket) || checkout.Thread != held.Conversation.Thread || checkout.Source != settings.CWD || checkout.Account != birth.Account || checkout.Provider != strings.ToLower(birth.Provider) {
			return birth.Receipt
		}
		settings.CWD, settings.PendingCheckout = checkout.CWD, false
	}
	observed.Conversation = &held.Conversation
	observed.Receipt.State, observed.Receipt.Target, observed.Receipt.Reason = "created", live.Target, ""
	if manager.writeBirth(observed) != nil {
		return birth.Receipt
	}
	return observed.Receipt
}

type checkoutRepository struct {
	Source       string `json:"source"`
	Root         string `json:"root"`
	Base         string `json:"base"`
	Common       string `json:"common"`
	Registration string `json:"registration,omitempty"`
}

type layoutCommandStatus struct {
	SHA256 string `json:"sha256"`
	State  string `json:"state"`
}

type worktreeSetupResult struct {
	Status     string `json:"status"`
	ScriptName string `json:"scriptName,omitempty"`
	TerminalID string `json:"terminalId,omitempty"`
	Detail     string `json:"detail,omitempty"`
}

type checkoutProgress struct {
	SkipProjectSetup bool `json:"skipProjectSetup,omitempty"`
	LayoutCommand    *struct {
		Create         *layoutCommandStatus `json:"create,omitempty"`
		Remove         *layoutCommandStatus `json:"remove,omitempty"`
		ContentsSHA256 string               `json:"contentsSha256,omitempty"`
	} `json:"layoutCommand,omitempty"`
	LaidOutByProject bool                 `json:"laidOutByProject,omitempty"`
	SetupScript      *worktreeSetupResult `json:"setupScript,omitempty"`

	ChosenBaseRef     string `json:"chosenBaseRef,omitempty"`
	DelegatedBaseOID  string `json:"delegatedBaseOid,omitempty"`
	StartedFromOrigin bool   `json:"startedFromOrigin,omitempty"`

	Project         string   `json:"project,omitempty"`
	ProjectPath     string   `json:"projectPath,omitempty"`
	Branch          string   `json:"branch,omitempty"`
	RequestedBranch string   `json:"requestedBranch,omitempty"`
	BaseRef         string   `json:"baseRef,omitempty"`
	StartFromOrigin bool     `json:"startFromOrigin,omitempty"`
	TrackedRoots    []string `json:"trackedRoots,omitempty"`
	Tracked         []string `json:"tracked,omitempty"`
	Selection       []string `json:"selection,omitempty"`
	TrustedLayout   *struct {
		ID     string `json:"id"`
		Digest string `json:"digest"`
	} `json:"trustedLayout,omitempty"`
	Repositories []checkoutRepository `json:"repositories"`
	LaunchID     string               `json:"launchId"`
	State        string               `json:"state"`
	Source       string               `json:"source"`
	Root         string               `json:"root,omitempty"`
	CWD          string               `json:"cwd,omitempty"`
	Thread       string               `json:"thread,omitempty"`
	Socket       string               `json:"socket"`
	NativeThread string               `json:"nativeThread,omitempty"`
	Provider     string               `json:"provider"`
	Account      string               `json:"account"`
	Common       string               `json:"common"`
	ForkFrom     string               `json:"forkFrom"`
	Base         string               `json:"base"`
	Registration string               `json:"registration,omitempty"`
}

func (p checkoutProgress) hasLayout() bool {
	if p.Repositories == nil || p.Project == "" || p.ProjectPath == "" || p.Branch == "" {
		return false
	}
	if p.TrustedLayout != nil {
		plan := api.WorktreeTrustPlan{Root: p.Root, Digest: p.TrustedLayout.Digest}
		if p.Provider != "claude" || !plan.Valid(p.TrustedLayout.ID, p.CWD) {
			return false
		}
	}
	for _, repo := range p.Repositories {
		if repo.Source == "" || repo.Root == "" || repo.Common == "" || repo.Base == "" ||
			(p.State == "allocated" || p.State == "bound") && !api.ValidWorktreeRegistration(repo.Registration) {
			return false
		}
	}
	return true
}

func readCheckoutProgress(path, id string) (checkoutProgress, error) {
	var p checkoutProgress
	data, err := privatefile.Read(path, 4<<20)
	if err != nil {
		return p, err
	}
	if strictjson.Decode(data, &p) == nil && p.LaunchID == id && validWorkspacePath(p.Source) &&
		validWorkspacePath(p.Root) && validWorkspacePath(p.CWD) && (p.CWD == p.Root || strings.HasPrefix(p.CWD, p.Root+"/")) {
		if !p.hasLayout() {
			// The holder scan can exclude a different root. This record proves no ownership.
			return checkoutProgress{Root: p.Root, Socket: p.Socket}, errors.New("checkout layout unavailable")
		}
		switch p.State {
		case "allocating":
			if p.Thread == "" && p.Registration == "" {
				return p, nil
			}
		case "removed":
			return p, nil
		case "allocated", "bound":
			if api.ValidWorktreeRegistration(p.Registration) && (p.Thread == "" || api.ValidUUID(p.Thread)) &&
				(p.State != "bound" || p.Thread != "") {
				return p, nil
			}
		}
	}
	return checkoutProgress{}, errors.New("invalid checkout launch record")
}

func (manager *Manager) checkoutProgressPath(id string) string {
	dir := managedworker.ResultDirectory(filepath.Dir(manager.recovery.path))
	return filepath.Join(dir, "checkouts", id+".json")
}

// An unresolved fresh launch can already have allocated a native checkout.
// Its location informs recovery. Only the writer lease can authorize a writer.
func (manager *Manager) worktreeLaunchProgress(id, socket string) string {
	p, err := readCheckoutProgress(manager.checkoutProgressPath(id), id)
	if err != nil || p.Socket != filepath.Base(socket) {
		return ""
	}
	if p.State == "removed" {
		return "the checkout was removed before the session launch settled"
	}
	if p.State == "allocating" {
		return fmt.Sprintf("checkout creation is unconfirmed. inspect the worktrees for %q before starting another session", p.Source)
	}
	if p.Thread != "" {
		return fmt.Sprintf("skid recorded conversation %s in %q. the session launch is still unconfirmed", p.Thread, p.Root)
	}
	return fmt.Sprintf("skid created a checkout at %q. the session launch is still unconfirmed", p.Root)
}

func (manager *Manager) launchAgent(ctx context.Context, id string, request api.AgentLaunchRequest, label group.Label, provider, account string, from *api.ReviewSideChatFrom, forkNative, forkTurn string, ordinary bool, permit LifecycleLaunchPermit) (api.AgentLaunchReceipt, error) {
	if !api.ValidUUID(id) {
		return api.AgentLaunchReceipt{}, errors.New("invalid launch id")
	}
	if request.RunAs.UsesSelectedLogin() && (!ordinary || provider != "" || account != "" || from != nil) {
		return api.AgentLaunchReceipt{}, errors.New("interactive launch requires an explicit user start")
	}
	if err := manager.acquire(ctx); err != nil {
		return api.AgentLaunchReceipt{}, err
	}
	var confirmed tmux.ServerIdentity
	defer manager.finishLaunchMutation(ctx, &confirmed, &permit)
	if _, err := manager.handoffByID(id); !errors.Is(err, os.ErrNotExist) {
		return api.AgentLaunchReceipt{}, ErrAgentLaunchConflict
	}
	encoded, err := json.Marshal(struct {
		Request           api.AgentLaunchRequest
		Provider, Account string
		ForkNative        string                  `json:",omitempty"`
		ForkTurn          string                  `json:",omitempty"`
		SideChatFrom      *api.ReviewSideChatFrom `json:",omitempty"`
		RecoverySettings  *RecoveryLaunchSettings `json:",omitempty"`
	}{request, provider, account, forkNative, forkTurn, from, permit.RecoverySettings})
	if err != nil {
		return api.AgentLaunchReceipt{}, err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(encoded))
	birth, err := manager.readBirth(id)
	if err == nil {
		if birth.Digest != digest {
			return api.AgentLaunchReceipt{}, ErrAgentLaunchConflict
		}
		return manager.observeAgentBirth(ctx, birth, &permit), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return api.AgentLaunchReceipt{}, err
	}
	if !request.ValidInterface() {
		return api.AgentLaunchReceipt{}, ErrAgentLaunchProtocol
	}
	mode := request.Interface
	var prior agentBirth
	if request.ResumeFrom != "" {
		if !request.ValidExactResume(id) {
			return api.AgentLaunchReceipt{}, errors.New("invalid exact resume")
		}
		prior, err = manager.readBirth(request.ResumeFrom)
		if err != nil || prior.Assignment != nil || prior.Settings == nil {
			return api.AgentLaunchReceipt{}, errors.New("original launch unavailable")
		}
		mode = prior.Receipt.Interface
	}
	if (mode == api.LaunchManaged) != (permit.Server == (tmux.ServerIdentity{})) {
		return api.AgentLaunchReceipt{}, ErrAgentLaunchProtocol
	}
	if mode == api.LaunchManaged && (request.SessionProtocol != api.ManagedSessionProtocol || manager.InstalledSessionProtocol(ctx) != api.ManagedSessionProtocol || manager.InstalledPassageProtocol(ctx) != api.PassageProtocol) {
		if ctx.Err() != nil {
			return api.AgentLaunchReceipt{}, ErrAgentLaunchPreflightUnavailable
		}
		return api.AgentLaunchReceipt{}, ErrAgentLaunchProtocol
	}
	birth = agentBirth{Digest: digest, Conversation: request.Conversation, Receipt: api.AgentLaunchReceipt{LaunchID: id, Interface: mode, State: "unknown"}}
	var original *agentLaunchSettings
	recoverOwnerHome := false
	if permit.RecoverySettings != nil {
		if request.ResumeFrom != "" || request.Conversation == nil || !permit.RecoverySettings.exactReopenAllowed() ||
			permit.Conversation == nil || *permit.Conversation != *request.Conversation {
			return birth.Receipt, ErrAgentLaunchProtocol
		}
		original = permit.RecoverySettings
		recoverOwnerHome = original.ActiveAntigravity
		if recoverOwnerHome && (mode != api.LaunchManaged || !permit.Background || !api.ValidUUID(permit.NativeThread) ||
			!strings.EqualFold(request.Conversation.Provider, agentruntime.ProviderAntigravity.String())) {
			return birth.Receipt, ErrAgentLaunchProtocol
		}
	}
	if request.ResumeFrom != "" {
		var native string
		request.Conversation, native, err = manager.resolveLaunchConversation(ctx, mode, *request.Conversation, prior.Settings.CWD, true)
		if err == nil {
			original, err = prior.exactSettings(*request.Conversation, native)
		}
		if err == nil && (permit.Conversation == nil || *permit.Conversation != *request.Conversation || native != permit.NativeThread) {
			err = errors.New("reserved conversation changed")
		}
		if err != nil {
			if ctx.Err() != nil {
				return api.AgentLaunchReceipt{}, ErrAgentLaunchPreflightUnavailable
			}
			birth.Receipt.State, birth.Receipt.Reason = "refused", err.Error()
			return birth.Receipt, manager.writeBirth(birth)
		}
		birth.Conversation = request.Conversation
	}
	if mode == api.LaunchNative {
		return manager.launchNative(ctx, request, birth, label, &confirmed, &permit, original)
	}

	if original != nil {
		var authority *api.LaunchAuthority
		if request.RunAs.UsesSelectedLogin() && original.ActiveAntigravity {
			authority = request.RunAs
		}
		request = api.AgentLaunchRequest{
			LaunchProtocol: api.AgentLaunchProtocol, Interface: api.LaunchManaged, SessionProtocol: request.SessionProtocol, Conversation: request.Conversation,
			Profile: original.Profile, CWD: original.CWD, Model: original.Model, Effort: original.Effort,
			AdditionalDirectories: original.AdditionalDirectories,
			RunAs:                 authority,
		}
	}
	var newPermission string
	modelSet, effortSet := request.Model != nil, request.Effort != nil
	var remember *api.NewThreadSelection
	if ordinary && request.Conversation == nil && request.ForkFrom == nil && request.DelegationModes == nil {
		if permit.NewThread == nil {
			return api.AgentLaunchReceipt{}, ErrAgentLaunchProtocol
		}
		selection := permit.NewThread
		request.Profile, request.ExpectedAccount = selection.Profile, selection.Account
		request.Model, request.Effort = selection.Model, selection.Effort
		newPermission, remember = selection.Permission, selection.Remember
		if request.Parent != nil {
			// A related launch without the parent's verified mode grant keeps native policy.
			newPermission = "Supervised"
		}
		if capNewThreadPermission(newPermission, manager.settings.Load().newThreadMaxPermission) != newPermission {
			birth.Receipt.State, birth.Receipt.Reason = "refused", "new_thread_policy_changed"
			birth.Receipt.Message = "the host tightened access · review new-thread settings"
			return birth.Receipt, manager.writeBirth(birth)
		}
	}
	selectionID := id
	if permit.TrustOperation != "" {
		if !api.ValidUUID(permit.TrustOperation) {
			return api.AgentLaunchReceipt{}, ErrWorkspaceTrustInvalid
		}
		selectionID = permit.TrustOperation
	}
	if request.Scratch {
		if request.CWD != "" || request.Conversation != nil || request.ForkFrom != nil || request.NewWorktree || request.ResumeFrom != "" {
			return api.AgentLaunchReceipt{}, errors.New("scratch requires a fresh conversation")
		}
		var expected string
		grant, err := manager.readTrust(selectionID)
		if err == nil {
			profile, _ := manager.Profile(agentruntime.ProfileKey(request.Profile))
			account, err := agentruntime.AccountScope(profile)
			if err != nil || grant.Scope != "project" || grant.Worktree != (api.WorktreeTrustPlan{}) || grant.LaunchID != selectionID ||
				grant.Profile != request.Profile || grant.Account != account ||
				grant.State != "applied" && grant.State != "observed" {
				birth.Receipt.State, birth.Receipt.Reason = "refused", "workspace_selection_changed"
				return birth.Receipt, manager.writeBirth(birth)
			}
			expected = grant.CWD
		} else if !errors.Is(err, os.ErrNotExist) {
			return birth.Receipt, err
		}
		// The idempotent folder allocation precedes the managed writer reservation.
		if permit.TrustOperation != "" {
			if err = manager.bindLaunchSelection(permit); err != nil {
				return api.AgentLaunchReceipt{}, err
			}
		}
		request.CWD, err = manager.newScratch(selectionID, expected)
		if err != nil {
			birth.Receipt.State, birth.Receipt.Reason = "refused", err.Error()
			return birth.Receipt, manager.writeBirth(birth)
		}
	}
	if request.DelegationModes != nil {
		if !request.DelegationModes.Valid() || request.Parent == nil || request.ResumeFrom != "" || request.Conversation != nil || request.ForkFrom != nil {
			return api.AgentLaunchReceipt{}, errors.New("invalid delegated launch modes")
		}
		dir := managedworker.ResultDirectory(filepath.Dir(manager.recovery.path))
		if err := os.MkdirAll(dir, 0700); err != nil {
			return api.AgentLaunchReceipt{}, err
		}
		data, err := json.Marshal(struct {
			Modes    *api.DelegationModes   `json:"modes"`
			Parent   *api.SessionRef        `json:"parent"`
			Worktree *api.DelegatedWorktree `json:"worktree,omitempty"`
		}{request.DelegationModes, request.Parent, request.DelegatedWorktree})
		if err != nil {
			return api.AgentLaunchReceipt{}, err
		}
		if err := privatefile.WriteFile(filepath.Join(dir, "delegation-"+id+".json"), data); err != nil {
			return api.AgentLaunchReceipt{}, err
		}
	}
	input := createInput{
		TerminalInput: TerminalInput{CWD: request.CWD, Parent: request.Parent, Admission: request.Admission, Group: label},
		Worker:        &workerLaunch{Key: launchWorkerKey(id), LaunchID: id, SideChatFrom: from, ForkNative: forkNative, ForkTurn: forkTurn, NewThreadPermission: newPermission},
		Profile:       request.Profile, Model: request.Model, Effort: request.Effort,
	}
	if request.OptionalTmuxName != nil {
		input.OptionalTmuxName = *request.OptionalTmuxName
	}
	if request.Objective != nil {
		input.Objective = *request.Objective
	}
	cwd, profile, err := manager.validateCreate(input)
	input.Worker.AutomaticTitle = ordinary && (profile.Provider == agentruntime.ProviderCodex || profile.Provider == agentruntime.ProviderClaude) && input.OptionalTmuxName == "" &&
		request.Conversation == nil && request.ForkFrom == nil && request.DelegationModes == nil
	activeAntigravity := profile.Provider == agentruntime.ProviderAntigravity && (request.RunAs.UsesSelectedLogin() || recoverOwnerHome)
	if err == nil {
		birth.Provider = profile.Provider.String()
		birth.Account, err = agentruntime.AccountScope(profile)
		if err != nil && profile.Provider == agentruntime.ProviderClaude {
			err = ErrClaudeCompactionHomeUnavailable
		}
	}
	if err == nil && (provider != "" || account != "") && (birth.Provider != provider || birth.Account != account) {
		err = errors.New("the selected provider or account changed")
	}
	c := request.Conversation
	configuredAccount := birth.Account
	if err == nil && activeAntigravity {
		birth.Account, err = agentruntime.ActiveAntigravityScope(profile)
	}
	if err == nil && request.ExpectedAccount != "" && request.ExpectedAccount != birth.Account &&
		(!activeAntigravity || c != nil || request.ExpectedAccount != configuredAccount) {
		err = errors.New("the selected profile account changed")
	}
	if err == nil && request.NewWorktree && c != nil {
		err = errors.New("a new worktree requires a fresh conversation")
	}
	if err == nil && request.RestoreArchive && (c == nil || !api.ValidUUID(c.Thread)) {
		err = errors.New("restore requires the exact archived conversation")
	}
	if err == nil && c != nil && !c.MatchesAccount(birth.Provider, birth.Account) {
		err = errors.New("the conversation belongs to a different profile account")
	}
	if err == nil && c != nil && original == nil {
		c, err = manager.publicConversation(ctx, *c, cwd, !request.RestoreArchive)
		if err == nil {
			request.Conversation, birth.Conversation = c, c
		}
	}
	if err == nil {
		expected := permit.Conversation
		if expected == nil || !expected.MatchesAccount(birth.Provider, birth.Account) || (c != nil && *expected != *c) || (c == nil && expected.Thread != id) {
			err = errors.New("reserved conversation changed")
		}
	}
	if fork := request.ForkFrom; err == nil && fork != nil {
		if !request.NewWorktree || c != nil || request.RestoreArchive || request.SelectedRetained ||
			!fork.MatchesAccount(birth.Provider, birth.Account) || !api.ValidUUID(fork.Thread) {
			err = errors.New("a worktree fork requires one saved conversation from the selected account")
		} else {
			// Look up the saved source without claiming it as a resumed writer.
			selection := request
			selection.Conversation, selection.ExpectedAccount = fork, fork.Account
			selection.Conversation, err = manager.publicConversation(ctx, *fork, cwd, true)
			if err == nil {
				request.ForkFrom = selection.Conversation
				err = manager.checkRetainedSelection(ctx, profile, cwd, selection)
				input.Worker.RetainedAccount = fork.Account
			}
		}
	}
	if err == nil && (request.SelectedRetained || request.RestoreArchive) {
		selection := request
		if request.RestoreArchive && selection.ExpectedAccount == "" {
			selection.ExpectedAccount = c.Account
		}
		row, selectErr := manager.retainedSelection(ctx, profile, cwd, selection)
		err = selectErr
		if err == nil {
			input.Worker.RetainedAccount = selection.ExpectedAccount
			if request.RestoreArchive {
				input.Worker.RestoreArchive = "1"
				if row.Lifecycle != nil && row.Lifecycle.State == "archived" {
					input.Worker.RestoreArchive = "app"
					if row.NativeArchived {
						input.Worker.RestoreArchive = "both"
					}
				}
				birth.RestoreNative = input.Worker.RestoreArchive == "1" || input.Worker.RestoreArchive == "both"
			}
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return api.AgentLaunchReceipt{}, ErrAgentLaunchPreflightUnavailable
		}
		birth.Receipt.State, birth.Receipt.Reason = "refused", err.Error()
	}
	// Reattaching an existing verified writer has no native startup. For a
	// new writer, qualify the selected pair before any durable reservation.
	prepare := func() error {
		// Bind trust, provider startup and recovery to the selected directories.
		// The request digest above still identifies the original selection.
		roots, err := resolveAdditionalDirectories(request.AdditionalDirectories)
		if err != nil {
			return err
		}
		launch := request
		launch.AdditionalDirectories = roots
		var homeTrustLaunch string
		var worktreeTrust api.WorktreeTrustPlan
		var window int
		if profile.Provider == agentruntime.ProviderClaude {
			window, err = manager.launchCompactionWindow(request.Profile, birth.Account, launch.Conversation, original)
			if err != nil {
				return err
			}
			grant, readErr := manager.readTrust(selectionID)
			if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
				return readErr
			}
			if readErr == nil && grant.Worktree != (api.WorktreeTrustPlan{}) {
				if !launch.NewWorktree || launch.DelegatedWorktree != nil || permit.TrustOperation == "" ||
					grant.Profile != request.Profile || grant.Account != birth.Account ||
					grant.State != "applied" && grant.State != "observed" {
					return errors.New("workspace_selection_changed")
				}
				if err := manager.bindLaunchSelection(permit); err != nil {
					return err
				}
				worktreeTrust = grant.Worktree
			}
			if readErr == nil && grant.State == "applied" && grant.Scope == "session" &&
				grant.Profile == request.Profile && grant.Account == birth.Account {
				actual, err := filepath.EvalSymlinks(cwd)
				if err != nil {
					return err
				}
				if actual == grant.CWD {
					if permit.TrustOperation != "" {
						if err := manager.bindLaunchSelection(permit); err != nil {
							return err
						}
					}
					// Both the router and worker verify this actual executor.
					homeTrustLaunch = id
				}
			}
		}
		command, reopen, err := manager.qualifiedLaunchCommands(ctx, profile, cwd, launch, activeAntigravity, homeTrustLaunch)
		if ctx.Err() != nil {
			return ErrAgentLaunchPreflightUnavailable
		}
		if err != nil {
			if err.Error() == "workspace_untrusted" {
				if path, pathErr := filepath.EvalSymlinks(cwd); pathErr == nil {
					birth.Receipt.Message = fmt.Sprintf("approve %q on the execution host before starting managed agy", path)
				}
			}
			return err
		}
		input.Worker.ProfileCommand = compactionCommand(window, command)
		input.Worker.ProfileCommand = "SKID_BIRTH_PUBLIC=" + quoteLaunchArgument(permit.Conversation.Thread) + " SKID_BIRTH_ACCOUNT=" + quoteLaunchArgument(permit.Conversation.Account) + " SKID_BIRTH_NATIVE=" + quoteLaunchArgument(permit.NativeThread) + " " + input.Worker.ProfileCommand + " --birth-permit " + quoteLaunchArgument(permit.Generation)
		if worktreeTrust != (api.WorktreeTrustPlan{}) {
			input.Worker.ProfileCommand += " --reviewed-worktree-layout " + quoteLaunchArgument(selectionID) + " " + quoteLaunchArgument(worktreeTrust.Digest)
		}
		if request.TrustAdditionalDirs {
			input.Worker.ProfileCommand += " " + quoteLaunchArgument("--trust-additional-dirs")
		}
		// Preserve the selected directories. One-launch approval is absent
		// from the saved command, so a new writer checks current native trust.
		savedCWD, pathErr := filepath.EvalSymlinks(cwd)
		if pathErr != nil {
			return pathErr
		}
		birth.Settings = &agentLaunchSettings{
			Profile: request.Profile, CWD: savedCWD, Model: request.Model, Effort: request.Effort,
			OneLaunchWorkspaceTrust: homeTrustLaunch != "",
			AutoCompactWindow:       window,
			PendingCheckout:         request.NewWorktree && homeTrustLaunch == "",
			CommandDigest:           fmt.Sprintf("%x", sha256.Sum256([]byte(reopen))),
			RouteDigest:             launchRouteDigest(api.LaunchManaged, profile, birth.Account, ""),
			AdditionalDirectories:   roots,
			ActiveAntigravity:       activeAntigravity,
			Family:                  sessionFamily{Parent: input.Parent, Admission: input.Admission},
			Label:                   input.OptionalTmuxName,
			Objective:               input.Objective,
			Group:                   input.Group.String(),
		}
		if original != nil && (!birth.Settings.exactReopenAllowed() || !original.matches(*birth.Settings)) {
			return errors.New("original_launch_settings_changed")
		}
		if ctx.Err() != nil {
			return ErrAgentLaunchPreflightUnavailable
		}
		if remember != nil {
			if err := manager.newThreadStore().Remember(*remember, modelSet, effortSet); err != nil {
				return err
			}
		}
		if e := manager.writeBirth(birth); e != nil {
			return e
		}
		return nil
	}
	var reservation *agentWriter
	if birth.Receipt.State == "unknown" && c != nil {
		held, err := manager.claimConversation(ctx, id, *c, nil, prepare, "")
		switch {
		case errors.Is(err, ErrAgentLaunchPreflightUnavailable):
			return api.AgentLaunchReceipt{}, err
		case errors.Is(err, errWorkerNotReady), errors.Is(err, errWriterUnavailable):
			// No new writer was reserved. The same launch may reattach after
			// the current writer connects, or reopen after its proven exit.
			return api.AgentLaunchReceipt{}, fmt.Errorf("%w (%v)", ErrAgentLaunchPreflightUnavailable, err)
		case err != nil:
			birth.Receipt.State, birth.Receipt.Reason = "refused", err.Error()
		case held.Target != nil:
			if original != nil {
				live, err := manager.exactLaunchSettings(held.birthID(), *c)
				if err != nil || !original.matches(*live) {
					birth.Receipt.State, birth.Receipt.Reason = "refused", "live_writer_launch_settings_unverified"
					break
				}
			}
			if request.RestoreArchive {
				birth.Receipt.State, birth.Receipt.Reason = "refused", "the selected conversation already has a live writer"
			} else if original == nil && (len(request.AdditionalDirectories) != 0 || request.TrustAdditionalDirs) {
				birth.Receipt.State, birth.Receipt.Reason = "refused", "additional directories require a new writer for this conversation"
			} else if original == nil && (request.Parent != nil || request.Model != nil || request.Effort != nil || request.OptionalTmuxName != nil || request.Objective != nil || request.Group != nil) {
				birth.Receipt.State, birth.Receipt.Reason = "refused", "the existing session already has its own launch settings and parent"
			} else {
				birth.Receipt.State, birth.Receipt.Target = "reattached", held.Target
				birth.ReattachedGeneration = held.LaunchID
			}
		default:
			// The old generation has ended. Keep its exact worker-owned history,
			// editor and receipts under the same account/thread state key.
			input.Worker.Key, err = managedworker.SocketKey(filepath.Dir(manager.recovery.path), held.Socket)
			reservation = &held
			if err != nil {
				birth.Receipt.State, birth.Receipt.Reason = "refused", "the saved worker state key is invalid"
			}
			input.Worker.ResumeThread = c.Thread
		}
	} else if birth.Receipt.State == "unknown" {
		if err := prepare(); err != nil {
			// The fresh birth has no writer or tmux reservation until prepare succeeds.
			if errors.Is(err, ErrAgentLaunchPreflightUnavailable) {
				return api.AgentLaunchReceipt{}, ErrAgentLaunchPreflightUnavailable
			}
			birth.Receipt.State, birth.Receipt.Reason = "refused", err.Error()
		}
	}
	if birth.Receipt.State == "unknown" {
		// The durable birth now owns this dispatch, even if its caller disconnects.
		err = manager.startManagedProcess(ctx, cwd, profile.Key, input.Worker, permit.AutomaticWorkload())
		switch {
		case err == nil:
			birth.Receipt.Reason = "waiting for the provider to confirm the conversation"
			birth.AwaitProviderUntil, _ = ctx.Deadline()
		case errors.Is(err, workload.ErrSubmissionUnknown):
			birth.Receipt.Reason = workload.ErrSubmissionUnknown.Error()
			birth.AwaitProviderUntil, _ = ctx.Deadline()
		case birth.Receipt.Target != nil || errors.Is(err, ErrCreateDispatchUnknown):
			birth.Receipt.Reason = "the agent may have started; observe this launch id"
		default:
			birth.Receipt.State, birth.Receipt.Reason = "refused", "the agent could not start"
			var failure *Error
			if errors.As(err, &failure) {
				birth.Receipt.Reason = failure.Message
			}
		}
	}
	if reservation != nil && birth.Receipt.State == "refused" && birth.Receipt.Target == nil {
		// Still under the same host gate. No provider or tmux contact occurred,
		// and this reservation has its own lifetime independent of the receipt.
		if reservation.LaunchID == id && reservation.PID == 0 && reservation.Target == nil {
			reservation.NotStarted = true
			if err := manager.writeWriter(*reservation); err != nil {
				return api.AgentLaunchReceipt{LaunchID: id, State: "unknown"}, nil
			}
		}
	}
	if err := manager.writeBirth(birth); err != nil {
		// The pre-effect reservation survived. Never answer not_sent after contact.
		return api.AgentLaunchReceipt{LaunchID: id, State: "unknown"}, nil
	}
	receipt := manager.observeAgentBirth(ctx, birth, &permit)
	if receipt.Open == nil && receipt.Interface == api.LaunchManaged && receipt.Target != nil && (receipt.State == "created" || receipt.State == "reattached") {
		receipt.Open = &api.SessionOpen{Kind: "managed", Target: receipt.Target}
	}
	return receipt, nil
}
