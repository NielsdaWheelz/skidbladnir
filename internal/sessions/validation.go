package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/agynative"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/nfc"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

var (
	sessionNamePattern          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	errAdditionalDirectoryTrust = errors.New(api.AdditionalDirectoryTrustRequired)
)

func validWorkspacePath(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && len(path) <= 4096 && !strings.ContainsFunc(path, displaytext.IsControl)
}

func validAdditionalDirectories(paths []string) bool {
	for _, path := range paths {
		if !utf8.ValidString(path) || !validWorkspacePath(path) {
			return false
		}
	}
	return true
}

func resolveAdditionalDirectories(paths []string) ([]string, error) {
	var roots []string
	var directories []os.FileInfo
	invalid := newSessionError(ErrorLaunchOptionsInvalid, "use distinct existing absolute directories on the selected machine")
	for _, path := range paths {
		if !utf8.ValidString(path) || !filepath.IsAbs(path) || len(path) > 4096 || strings.ContainsFunc(path, displaytext.IsControl) {
			return nil, invalid
		}
		root, err := filepath.EvalSymlinks(path)
		if err != nil || !validWorkspacePath(root) {
			return nil, invalid
		}
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() || slices.ContainsFunc(directories, func(other os.FileInfo) bool {
			return os.SameFile(info, other)
		}) {
			return nil, invalid
		}
		directories = append(directories, info)
		roots = append(roots, root)
	}
	return roots, nil
}

func validLaunchOption(value string, maximum int) bool {
	return value != "" && len(value) <= maximum && utf8.ValidString(value) && strings.TrimSpace(value) == value && !strings.ContainsFunc(value, unicode.IsControl)
}

func validateTmuxName(name string) error {
	if !sessionNamePattern.MatchString(name) {
		return newSessionError(ErrorSessionNameInvalid, "Use 1–64 letters, numbers, underscores, or hyphens, beginning with a letter or number.")
	}
	return nil
}

func validateObjective(objective string) error {
	if !utf8.ValidString(objective) || utf8.RuneCountInString(objective) > 240 || nfc.Normalize(objective) != objective ||
		strings.ContainsFunc(objective, displaytext.IsControl) {
		return newSessionError(ErrorObjectiveInvalid, "Use 1–240 characters without terminal controls.")
	}
	return nil
}

func newSessionError(code ErrorCode, message string) *Error {
	return &Error{Code: code, Message: message}
}

func (manager *Manager) validateCreate(input createInput) (string, agentruntime.Profile, error) {
	cwd, err := manager.workdir.ParseStart(input.CWD)
	if err != nil {
		return "", agentruntime.Profile{}, mapWorkingDirectoryError(err)
	}
	if err := workdir.CheckStart(cwd); err != nil {
		return "", agentruntime.Profile{}, mapWorkingDirectoryError(err)
	}
	var profile agentruntime.Profile
	key := input.Profile
	if input.Worker == nil {
		key = input.NativeProfile
	}
	if key != "" || input.Worker != nil {
		var found bool
		profile, found = manager.Profile(agentruntime.ProfileKey(key))
		if !found {
			return "", agentruntime.Profile{}, newSessionError(ErrorProfileUnknown, "Choose an available profile.")
		}
		if profile.Provider == agentruntime.ProviderAntigravity {
			if reason := profile.AntigravityEnrollment(); reason != "" {
				return "", profile, newSessionError(ErrorProfileUnknown, reason)
			}
		}
	}
	if input.Worker == nil {
		if profile.Provider != agentruntime.ProviderAntigravity && !profile.Supports(api.LaunchNative) {
			return "", profile, newSessionError(ErrorProfileUnknown, "choose a native terminal profile")
		}
		if input.ExpectedAccount != "" {
			scope, err := agentruntime.AccountScope(profile)
			if err != nil || scope != input.ExpectedAccount {
				return "", profile, newSessionError(ErrorProfileUnknown, "the selected account changed")
			}
		}

	}
	if input.OptionalTmuxName != "" {
		if err := validateTmuxName(input.OptionalTmuxName); err != nil {
			return "", agentruntime.Profile{}, err
		}
	}
	if err := validateObjective(input.Objective); err != nil {
		return "", agentruntime.Profile{}, err
	}

	return cwd, profile, nil
}

// nativeCommand qualifies a fresh interactive process against the deployment router.
func (manager *Manager) nativeCommand(ctx context.Context, profile agentruntime.Profile, input TerminalInput) (string, error) {
	if profile.Provider != agentruntime.ProviderAntigravity {
		return nativeProfileCommand(profile, input.Model, input.Effort)
	}
	var options []string
	for _, opt := range []struct {
		name  string
		value *string
		limit int
	}{{"--model", input.Model, 255}, {"--effort", input.Effort, 64}} {
		if opt.value != nil {
			if !validLaunchOption(*opt.value, opt.limit) || strings.HasPrefix(*opt.value, "-") {
				return "", newSessionError(ErrorLaunchOptionsInvalid, "invalid native launch option")
			}
			options = append(options, opt.name, *opt.value)
		}
	}
	var firstInputPin chan string
	if input.nativeFirstInput {
		check, cancel := context.WithCancel(ctx)
		defer cancel()
		firstInputPin = make(chan string, 1)
		go func() { firstInputPin <- agynative.FirstInputPin(check) }()
	}
	native, digest, err := manager.checkNative(ctx, profile, options)
	if err != nil {
		return "", err
	}
	if firstInputPin != nil {
		var pin string
		select {
		case pin = <-firstInputPin:
		case <-ctx.Done():
		}
		if pin != digest {
			return "", newSessionError(ErrorProfileUnknown, "native_first_input_unavailable")
		}
	}
	launch := append([]string{manager.launchRouter, "launch-native", string(profile.Key), "antigravity", profile.Home, native, digest}, options...)
	for i, arg := range launch {
		launch[i] = quoteLaunchArgument(arg)
	}
	return strings.Join(launch, " "), nil
}

// checkNative resolves the stock executable the router qualifies for this account.
func (manager *Manager) checkNative(ctx context.Context, profile agentruntime.Profile, options []string) (string, string, error) {
	setup := newSessionError(ErrorProfileUnknown, "executable_unavailable")
	if !filepath.IsAbs(manager.launchRouter) {
		return "", "", setup
	}
	check, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	args := append([]string{"check-native", string(profile.Key), "antigravity", profile.Home}, options...)
	out, err := exec.CommandContext(check, manager.launchRouter, args...).Output()
	if reason := antigravityCheckReason(err); reason != "" {
		return "", "", newSessionError(ErrorProfileUnknown, reason)
	}
	lines := strings.Split(string(out), "\n")
	if err != nil || len(lines) != 3 || lines[2] != "" || !validWorkspacePath(lines[0]) || !api.ValidSHA256(lines[1]) {
		return "", "", setup
	}
	return lines[0], lines[1], nil
}

// A managed launch can only invoke the deployment router. Its read-only check
// resolves and qualifies the native executable and the worker for this account.
// Its launch operation rechecks that same pair immediately before dispatch.
// The returned command excludes additional-directory consent. The caller
// attaches that decision only to the dispatch it authorizes.
func (manager *Manager) launchCommand(ctx context.Context, profile agentruntime.Profile, cwd string, request api.AgentLaunchRequest, homeTrustLaunch string) (string, error) {
	start, _, err := manager.qualifiedLaunchCommands(ctx, profile, cwd, request, request.RunAs.UsesSelectedLogin(), homeTrustLaunch)
	return start, err
}

func (manager *Manager) qualifiedLaunchCommands(ctx context.Context, profile agentruntime.Profile, cwd string, request api.AgentLaunchRequest, activeAntigravity bool, homeTrustLaunch string) (start, reopen string, err error) {
	var options []string
	for _, option := range []struct {
		name    string
		value   *string
		maximum int
	}{{"model", request.Model, 255}, {"effort", request.Effort, 64}} {
		if option.value == nil {
			continue
		}
		value := *option.value
		if !validLaunchOption(value, option.maximum) {
			return "", "", newSessionError(ErrorLaunchOptionsInvalid, "use a "+option.name+" of 1–"+strconv.Itoa(option.maximum)+" UTF-8 bytes, without controls or edge whitespace.")
		}
		options = append(options, "--"+option.name, value)
	}
	if len(request.AdditionalDirectories) != 0 && !profile.ExtraDirectories(api.LaunchManaged).Allowed() {
		return "", "", newSessionError(ErrorLaunchOptionsInvalid, "additional directories are unavailable for this profile")
	}
	switch profile.Provider {
	case agentruntime.ProviderAntigravity:
		if profile.AccountEmail == "" || request.Parent != nil || request.DelegationModes != nil ||
			request.DelegatedWorktree != nil || request.NewWorktree || request.ForkFrom != nil {
			return "", "", newSessionError(ErrorLaunchOptionsInvalid, "managed antigravity requires a qualified direct subscriber session")
		}
		if activeAntigravity {
			options = append(options, "--agy-active")
		} else {
			account, err := agentruntime.AccountScope(profile)
			if err != nil {
				return "", "", newSessionError(ErrorProfileUnknown, "the enrolled antigravity account is unavailable")
			}
			options = append(options, "--agy-account", account)
		}
	case agentruntime.ProviderCodex, agentruntime.ProviderClaude:
	default:
		return "", "", newSessionError(ErrorProfileUnknown, "this profile has no managed provider")
	}
	if !validAdditionalDirectories(request.AdditionalDirectories) {
		return "", "", newSessionError(ErrorLaunchOptionsInvalid, "use an absolute additional directory on the selected machine")
	}
	for _, path := range request.AdditionalDirectories {
		options = append(options, "--add-dir", path)
	}
	if request.TrustAdditionalDirs && (profile.Provider != agentruntime.ProviderClaude || len(request.AdditionalDirectories) == 0) {
		return "", "", newSessionError(ErrorLaunchOptionsInvalid, "session trust requires selected additional Claude directories")
	}
	reopenOptions := len(options)
	if homeTrustLaunch != "" {
		options = append(options, "--home-trust-launch", homeTrustLaunch)
	}
	if !request.ValidGitRequirement() || !request.NewWorktree && (request.WorktreeRepositories != nil || request.WorktreeBranch != "" || request.WorktreeBaseRef != "") {
		return "", "", newSessionError(ErrorLaunchOptionsInvalid, "repository selection requires a new worktree")
	}
	if request.NewWorktree {
		if len(request.WorktreeRepositories) > 128 || !validAdditionalDirectories(request.WorktreeRepositories) {
			return "", "", newSessionError(ErrorLaunchOptionsInvalid, "use absolute repository paths on the selected machine")
		}
		worktree := "--worktree"
		if request.DelegatedWorktree != nil {
			worktree = "--delegated-worktree"
		}
		options = append(options, worktree)
		if request.RequireGitProject {
			page, err := manager.AgentWorktrees(ctx, api.AgentWorktreesRequest{Profile: request.Profile, Account: request.ExpectedAccount, CWD: cwd, InspectBaseRef: &request.WorktreeBaseRef})
			if errors.Is(err, ErrRetainedUnavailable) {
				return "", "", ErrAgentLaunchPreflightUnavailable
			}
			if err != nil {
				return "", "", err
			}
			if page.Project == nil || page.Project.BaseOID == "" {
				return "", "", newSessionError(ErrorLaunchOptionsInvalid, "select a git project and an available base branch on this machine")
			}
			options = append(options, "--require-git-project")
		}
		for _, repo := range request.WorktreeRepositories {
			options = append(options, "--worktree-repo", repo)
		}
		if request.WorktreeRepositories != nil && len(request.WorktreeRepositories) == 0 {
			options = append(options, "--no-worktree-repos")
		}
		for _, option := range []struct{ name, value string }{{"--worktree-branch", request.WorktreeBranch}, {"--worktree-base-ref", request.WorktreeBaseRef}} {
			if option.value != "" {
				if !validLaunchOption(option.value, 255) || strings.HasPrefix(option.value, "-") {
					return "", "", newSessionError(ErrorLaunchOptionsInvalid, "invalid worktree branch or base")
				}
				options = append(options, option.name, option.value)
			}
		}
	}
	if request.ForkFrom != nil {
		options = append(options, "--fork-from", request.ForkFrom.Thread)
	}
	home := profile.AuthHome
	if home == "" {
		home = profile.Home
	}
	provider := strings.ToLower(profile.Provider.String())
	checkOptions := options
	if profile.Provider == agentruntime.ProviderClaude || profile.Provider == agentruntime.ProviderAntigravity && activeAntigravity {
		checkOptions = append([]string{"--workspace", cwd}, options...)
	}
	if request.TrustAdditionalDirs {
		checkOptions = append(checkOptions, "--trust-additional-dirs")
	}
	resolved, err := manager.qualifiedProfile(ctx, profile, request.Conversation != nil, checkOptions)
	if err != nil {
		return "", "", err
	}
	if profile.Provider == agentruntime.ProviderCodex && request.Conversation != nil {
		digest := manager.codexWriterDigest(ctx, resolved[0], 0, "")
		if digest == "" {
			return "", "", errors.New("the installed codex image has no verified thread writer protocol")
		}
		options = append([]string{"--writer-image", digest}, options...)
		reopenOptions += 2
	}
	arguments := []string{manager.launchRouter, "launch", profile.Command, provider, home, resolved[0], resolved[1]}
	reopenEnd := len(arguments) + reopenOptions
	arguments = append(arguments, options...)
	for index, argument := range arguments {
		arguments[index] = quoteLaunchArgument(argument)
	}
	return strings.Join(arguments, " "), strings.Join(arguments[:reopenEnd], " "), nil
}

func (manager *Manager) qualifiedProfile(ctx context.Context, profile agentruntime.Profile, resume bool, options []string) ([]string, error) {
	setup := newSessionError(ErrorProfileUnknown, "managed launch setup required: the profile router must qualify the native executable and worker")
	if profile.Provider == agentruntime.ProviderAntigravity {
		if reason := profile.AntigravityEnrollment(); reason != "" {
			return nil, newSessionError(ErrorProfileUnknown, reason)
		}
		setup = newSessionError(ErrorProfileUnknown, "worker_unavailable")
	}
	if !filepath.IsAbs(manager.launchRouter) || !sessionNamePattern.MatchString(profile.Command) {
		return nil, setup
	}
	home := profile.AuthHome
	if home == "" {
		home = profile.Home
	}
	provider := strings.ToLower(profile.Provider.String())
	// The router verifies both protocols and hashes the complete native executable.
	check, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	probe := []string{"check", profile.Command, provider, home}
	if resume {
		probe = append(probe, "--resume")
	}
	probe = append(probe, options...)
	output, err := exec.CommandContext(check, manager.launchRouter, probe...).Output()
	if profile.Provider == agentruntime.ProviderAntigravity {
		if reason := antigravityCheckReason(err); reason != "" {
			return nil, newSessionError(ErrorProfileUnknown, reason)
		}
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && slices.Contains(options, "--add-dir") {
		var message string
		switch exit.ExitCode() {
		case 80:
			message = "additional directories are unavailable for this profile and launch settings"
		case 81:
			return nil, errAdditionalDirectoryTrust
		case 82:
			message = "the selected additional directories could not be resolved at launch"
		}
		if message != "" {
			return nil, newSessionError(ErrorLaunchOptionsInvalid, message)
		}
	}
	if errors.As(err, &exit) && exit.ExitCode() == 79 && slices.Contains(options, "--worktree") {
		return nil, newSessionError(ErrorLaunchOptionsInvalid, "worktree creation is unavailable for the selected profile and launch settings")
	}
	if errors.As(err, &exit) && exit.ExitCode() == 77 && profile.Provider == agentruntime.ProviderClaude {
		return nil, newSessionError(ErrorLaunchOptionsInvalid, "workspace trust required: approve this folder in the selected Claude account before starting the session")
	}
	if err != nil || len(output) > 8192 || !strings.HasSuffix(string(output), "\n") {
		return nil, setup
	}
	resolved := strings.Split(strings.TrimSuffix(string(output), "\n"), "\n")
	if len(resolved) != 2 {
		return nil, setup
	}
	for _, path := range resolved {
		p, err := filepath.EvalSymlinks(path)
		if err != nil || p != path || !filepath.IsAbs(path) || strings.ContainsFunc(path, unicode.IsControl) {
			return nil, setup
		}
	}
	worker, err := filepath.EvalSymlinks(manager.workerExecutable)
	if err != nil || worker != resolved[1] {
		return nil, setup
	}
	return resolved, nil
}

// The packaged router returns these codes before it starts a provider.
func antigravityCheckReason(err error) string {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return ""
	}
	switch exit.ExitCode() {
	case 83:
		return "settings_missing"
	case 84:
		return "settings_invalid"
	case 85:
		return "workspace_untrusted"
	case 86:
		return "account_unverified"
	case 87:
		return "observer_conflict"
	case 88:
		return "executable_unavailable"
	case 89:
		return "observer_unavailable"
	default:
		return ""
	}
}

func quoteLaunchArgument(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

// nativeProfileCommand keeps configured shell text unchanged unless native options
// require its single forwarding command to receive literal arguments.
func nativeProfileCommand(profile agentruntime.Profile, model, effort *string) (string, error) {
	if model == nil && effort == nil {
		return profile.Command, nil
	}
	for _, option := range []struct {
		name    string
		value   *string
		maximum int
	}{{"model", model, 255}, {"effort", effort, 64}} {
		if option.value == nil {
			continue
		}
		value := *option.value
		if value == "" || len(value) > option.maximum || !utf8.ValidString(value) || strings.TrimSpace(value) != value || strings.ContainsFunc(value, unicode.IsControl) {
			return "", newSessionError(ErrorLaunchOptionsInvalid, "use a "+option.name+" of 1–"+strconv.Itoa(option.maximum)+" UTF-8 bytes, without controls or edge whitespace.")
		}
	}
	if profile.Provider != agentruntime.ProviderCodex && profile.Provider != agentruntime.ProviderClaude {
		return "", newSessionError(ErrorLaunchOptionsInvalid, "model and effort options require a codex or claude profile.")
	}
	if profile.Command == "" || strings.ContainsAny(profile.Command, "\\\"'`$;&|<>(){}[]*?!~=#") || strings.ContainsFunc(profile.Command, func(value rune) bool {
		return unicode.IsSpace(value) || unicode.IsControl(value)
	}) {
		return "", newSessionError(ErrorLaunchOptionsInvalid, "model and effort options require one plain profile command that forwards native provider arguments.")
	}
	arguments := nativeProfileArguments(profile, model, effort)
	for index, argument := range arguments {
		arguments[index] = quoteLaunchArgument(argument)
	}
	return profile.Command + " " + strings.Join(arguments, " "), nil
}

func nativeProfileArguments(profile agentruntime.Profile, model, effort *string) []string {
	var arguments []string
	if model != nil {
		arguments = append(arguments, "--model", *model)
	}
	if effort != nil {
		if profile.Provider == agentruntime.ProviderCodex {
			// A JSON string is a TOML basic string; encoding happens before shell quoting.
			encoded, _ := json.Marshal(*effort)
			arguments = append(arguments, "-c", "model_reasoning_effort="+string(encoded))
		} else {
			arguments = append(arguments, "--effort", *effort)
		}
	}
	return arguments
}
