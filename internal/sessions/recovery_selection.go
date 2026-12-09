package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalservice"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// RecoverySelection is one physical foreground, including every link to its
// pane. Thread is provider-native. A selection alone never authorizes replay.
type RecoverySelection struct {
	WaitKey, ReturnedWaitKey string
	LaunchWaitKey            string // running wait bound to the generated birth
	LaunchReturn             *NativeLaunchReturn
	Pane                     string
	Server                   tmux.ServerIdentity
	CWD                      string
	Root                     process.Observation
	Bindings                 []api.SessionBinding
	Foreground               process.Observation
	Profile                  agentruntime.ProfileKey
	Provider                 agentruntime.Provider
	Account                  string
	Thread                   string
	Mode                     string // writable, read_only, unavailable, registry, shell
	Producer                 string // Codex launch nonce, scoped to this foreground birth
	Revision                 uint64 // Codex producer revision
	Observed                 bool   // positive surface or report evidence, including an observed displacement
	Report                   string // Codex bytes digest or Claude selected id; missing is a positive absence
	Reason                   string
	// A verified public birth or a bounded argument set witnessed in the
	// installed manual wrapper. Empty values leave replay settings unknown.
	SettingsLaunch string
	ManualCWD      string
}

// A generated child's return can outlive its selection of the foreground.
type NativeLaunchReturn struct {
	Generation, WaitKey string
}

type RecoverySelectionBatch struct {
	Source     RecoverySource
	Selections []RecoverySelection
	files      map[string]os.FileInfo
}

// Changed checks local metadata only. The scheduler can run it between full
// censuses, even with no attached client or activity/title change. A missing
// file is watched for creation. The next census rereads the provider record.
func (b RecoverySelectionBatch) Changed() bool {
	for path, before := range b.files {
		if changedSelectionFile(path, before) {
			return true
		}
	}
	return false
}

func changedSelectionFile(path string, before os.FileInfo) bool {
	after, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return false
	}
	if before == nil || after == nil {
		return before != nil || after != nil
	}
	return !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime())
}

// ObserveRecoverySelections uses the already admitted all-pane census, which
// resolves owned anchors to the actual inner shell. Linked windows share the
// provider read. Missing panes or processes never attest a deliberate exit.
func (m *Manager) ObserveRecoverySelections(ctx context.Context) (RecoverySelectionBatch, error) {
	return m.observeRecoverySelections(ctx, "")
}

// ObserveRecoverySelectionsFrom binds the offline census to the installer’s
// observed source, including a managed empty server or observed absence.
func (m *Manager) ObserveRecoverySelectionsFrom(ctx context.Context, source terminalservice.Source) (RecoverySelectionBatch, error) {
	return m.collectRecoverySelections(ctx, "", &source)
}

func (m *Manager) observeRecoverySelections(ctx context.Context, wantPane string) (RecoverySelectionBatch, error) {
	return m.collectRecoverySelections(ctx, wantPane, nil)
}

func (m *Manager) collectRecoverySelections(ctx context.Context, wantPane string, expected *terminalservice.Source) (RecoverySelectionBatch, error) {
	server, panes, err := m.writerPanesFrom(ctx, expected)
	if err != nil || len(panes) == 0 {
		return RecoverySelectionBatch{}, err
	}
	source, err := observeRecoverySource(server)
	if err != nil {
		return RecoverySelectionBatch{}, err
	}
	batch := RecoverySelectionBatch{Source: source, files: make(map[string]os.FileInfo)}
	byPane := make(map[string]int)
	settings := m.settings.Load()
	for _, p := range panes {
		if wantPane != "" && p.PaneID != wantPane {
			continue
		}
		if err := ctx.Err(); err != nil {
			return RecoverySelectionBatch{}, err
		}
		i, seen := byPane[p.PaneID]
		root, err := process.Observe(process.PID(p.PID))
		if !seen {
			i = len(batch.Selections)
			byPane[p.PaneID] = i
			s := RecoverySelection{Pane: p.PaneID, Reason: "pane_root_unavailable"}
			if err == nil && root.TerminalDevice != 0 {
				s = m.observePaneSelection(ctx, settings, server, p, root, batch.files)
			}
			s.Pane, s.Server, s.CWD, s.Root = p.PaneID, server, p.CWD, root
			batch.Selections = append(batch.Selections, s)
		}
		s := &batch.Selections[i]
		target := api.Target{TmuxID: p.SessionID, IdentityToken: server.SessionToken(p.SessionID), PaneID: p.PaneID}
		owned := api.NewOwnedBinding(target, p.Generation)
		switch {
		case p.Generation != "":
			s.Bindings = append(s.Bindings, owned)
		case err == nil && root.TerminalDevice != 0 && root.ExecutableBase() != "tmux":
			s.Bindings = append(s.Bindings, api.ImportedBinding{Server: owned.Server, Session: owned.Session,
				Pane: owned.Pane, Birth: strconv.Itoa(p.PID) + "." + string(root.StartIdentity)})
		}
	}
	// Discard links that moved while we read the provider, without blocking a
	// stable sibling. Selection is never evidence that another writer exited.
	after, err := m.tmux.ReadPaneProcesses(ctx, server)
	if err != nil {
		return RecoverySelectionBatch{}, err
	}
	current := make(map[[2]string]tmux.PaneProcess, len(after))
	for _, p := range after {
		current[[2]string{p.SessionID, p.PaneID}] = p
	}
	for _, p := range panes {
		if wantPane != "" && p.PaneID != wantPane {
			continue
		}
		q := current[[2]string{p.SessionID, p.PaneID}]
		s := &batch.Selections[byPane[p.PaneID]]
		currentRoot, rootErr := process.Observe(process.PID(p.PID))
		if q.PaneID == "" || rootErr != nil {
			s.Reason, s.Observed = "pane_unavailable", false
		} else if q.PID != p.PID || q.Generation != p.Generation || currentRoot != s.Root {
			s.Reason, s.Observed = "pane_changed", true
		}
		if s.Reason == "pane_changed" || s.Reason == "pane_unavailable" {
			s.Mode, s.Thread, s.SettingsLaunch, s.ManualCWD = "", "", "", ""
			s.WaitKey, s.ReturnedWaitKey, s.LaunchWaitKey, s.LaunchReturn = "", "", "", nil
		}
	}
	return batch, ctx.Err()
}

func (m *Manager) observePaneSelection(ctx context.Context, settings *runtimeSettings, server tmux.ServerIdentity, pane tmux.PaneProcess, root process.Observation, files map[string]os.FileInfo) (s RecoverySelection) {
	if api.ValidUUID(pane.Generation) {
		if key, _ := nativeShellWaitKey(server, pane, root, nil, nil, files, pane.Generation); key != "" {
			s.LaunchReturn = &NativeLaunchReturn{Generation: pane.Generation, WaitKey: key}
		}
	}
	fg, agent, env, err := paneWriter(root.PID)
	if err != nil {
		s.Reason = "foreground_unavailable"
		return
	}
	if fg == nil {
		if process.InteractiveRootShell(root.PID, root, settings.shellPath) {
			s.Mode, s.Foreground, s.Observed = "shell", root, true
			s.ReturnedWaitKey, _ = nativeShellWaitKey(server, pane, root, nil, nil, files, "")
		} else {
			if current, err := process.ObserveForeground(root.PID); err == nil && current.TerminalDevice == root.TerminalDevice && current.SessionID == root.SessionID {
				s.Foreground, s.Reason, s.Observed = current, "foreground_unclassified", true
			} else {
				s.Reason = "foreground_unavailable"
			}
		}
		return
	}
	s.Foreground, s.Provider = *fg, agent.Provider
	var path string
	defer func() {
		fresh, err := process.ObserveForeground(root.PID)
		currentRoot, rootErr := process.Observe(root.PID)
		if err != nil || rootErr != nil {
			s.Thread, s.Mode, s.SettingsLaunch, s.ManualCWD, s.Reason, s.Observed = "", "", "", "", "foreground_unavailable", false
		} else if fresh != *fg || currentRoot != root {
			s.Thread, s.Mode, s.SettingsLaunch, s.ManualCWD, s.Reason, s.Observed = "", "", "", "", "foreground_changed", true
		} else if path != "" && changedSelectionFile(path, files[path]) {
			s.Thread, s.Mode, s.SettingsLaunch, s.ManualCWD, s.Reason, s.Observed = "", "", "", "", "selection_changed", true
		}
		if s.Thread == "" || !s.Observed {
			s.WaitKey, s.LaunchWaitKey = "", ""
		}
	}()
	if fg.TerminalDevice != root.TerminalDevice || fg.SessionID != root.SessionID {
		s.Reason, s.Observed = "foreground_changed", true
		return
	}
	if agent.WorkerSocket != "" || agent.Provider != agentruntime.ProviderCodex && agent.Provider != agentruntime.ProviderClaude {
		s.Reason, s.Observed = "other_provider_surface", true
		return
	}
	s.Profile = agentruntime.MatchProfile(settings.profiles, s.Provider, env)
	profile, ok := settings.byKey[s.Profile]
	if !ok {
		s.Reason, s.Observed = "profile_unverified", true
		return
	}
	s.Account, err = agentruntime.AccountScope(profile)
	if err != nil {
		s.Reason = "account_unverified"
		return
	}
	born := api.ValidUUID(pane.Generation)
	if s.Provider == agentruntime.ProviderClaude {
		path = agentruntime.ClaudeRegistryPath(env, fg.PID)
		files[path], _ = os.Lstat(path)
		s.Thread, s.Report = agentruntime.ClaudeProcessSelection(ctx, env, fg.PID)
		s.Observed = s.Report != ""
		if s.Thread == "" {
			s.Reason = "registry_unverified"
			return
		}
		s.Mode = "registry"
	} else {
		s.Producer = env["CODEX_TUI_RECEIVER_LAUNCH"]
		path = env["CODEX_TUI_RECEIVER_FILE"]
		pid := strconv.Itoa(int(fg.PID))
		manual := filepath.Join(profile.Home, "skid-receivers", pid+".json")
		born = born && s.Producer == pane.Generation && path == m.birthPath(pane.Generation)+".receiver"
		// The manual wrapper may spell the enrolled account with a symlink.
		dir, err := filepath.EvalSymlinks(filepath.Dir(path))
		if !validWorkspacePath(path) || !api.ValidUUID(s.Producer) || !born && (err != nil || env["SKID_NATIVE_RECEIVER_PID"] != pid || filepath.Join(dir, filepath.Base(path)) != manual) {
			s.Reason, s.Observed = "receiver_not_enrolled", true
			return
		}
		files[path], _ = os.Lstat(path)
		if info := files[path]; info != nil && info.Size() > 4096 {
			s.Reason, s.Report, s.Observed = "receiver_invalid", "oversize", true
			return
		}
		body, readErr := privatefile.Read(path, 4096)
		view, err := parseCodexReceiver(body, s.Producer, fg.PID)
		if os.IsNotExist(readErr) {
			s.Reason, s.Report, s.Observed = "receiver_missing", "missing", true
			return
		}
		if readErr != nil {
			s.Reason = "receiver_unverified"
			return
		}
		digest := sha256.Sum256(body)
		s.Report, s.Observed = hex.EncodeToString(digest[:]), true
		if err != nil {
			s.Reason = "receiver_invalid"
			return
		}
		s.Mode, s.Thread, s.Revision = view.Kind, view.Thread, view.Revision
		image, err := os.Stat(fg.Executable)
		switch {
		case err != nil || !api.ValidSHA256(m.codexReceiverImage) || !process.SameMappedImage(fg.PID, image):
			s.Reason = "receiver_image_unsupported"
		case view.Kind == "read_only":
			s.Reason = "receiver_read_only"
		case view.Kind == "unavailable":
			s.Reason = "receiver_unavailable"
		default:
			switch m.cachedCodexImage(image) {
			case "":
				s.Reason = "receiver_image_unverified"
			case m.codexReceiverImage:
			default:
				s.Reason = "receiver_image_unsupported"
			}
		}
	}
	s.SettingsLaunch, s.ManualCWD = m.recoveryNativeSettings(server, pane, profile, s, env, born)
	generatedWait := api.ValidUUID(pane.Generation) && env["SKID_NATIVE_WAIT_NONCE"] == pane.Generation
	if generatedWait || s.SettingsLaunch != "" || s.ManualCWD != "" {
		var nonce string
		s.WaitKey, nonce = nativeShellWaitKey(server, pane, root, fg, env, files, "")
		if nonce == pane.Generation {
			s.LaunchWaitKey = s.WaitKey
		}
	}

	return
}

// The selected-open router already proved its forwarded grant at dispatch. An
// ordinary birth can instead show the exact argv that its final wrapper passed
// after removing the explicit bypass flag. No prompt or override is retained.
func (m *Manager) recoveryNativeSettings(server tmux.ServerIdentity, p tmux.PaneProcess, profile agentruntime.Profile, s RecoverySelection, env map[string]string, born bool) (launch, manualCWD string) {
	fg := s.Foreground
	var birth agentBirth
	if born {
		birth, _ = m.readBirth(p.Generation)
		r := birth.Receipt
		if r.Interface != api.LaunchNative || r.State != "created" || r.Target == nil || r.Target.PaneID != p.PaneID ||
			r.Target.IdentityToken != server.SessionToken(r.Target.TmuxID) || r.Open == nil || r.Open.Generation != p.Generation ||
			birth.Account != s.Account || birth.Settings == nil || birth.Settings.Profile != string(s.Profile) {
			born = false
		} else if _, ok := birth.codexBirthBinding(); ok && birth.Settings.NativeCodexExplicitBypass && s.Revision >= birth.CodexOpenRevision {
			held, err := m.readWriter(*birth.Conversation)
			dispatch, _ := m.nativeCodexRoute(p.Generation)
			if err == nil && held.NativeGeneration == p.Generation && held.PID == fg.PID && held.Start == fg.StartIdentity &&
				dispatch.PID == fg.PID && dispatch.ExplicitBypass {
				return p.Generation, ""
			}
		}
	}
	cwd := env["SKID_NATIVE_CWD"]
	if env["SKID_NATIVE_RECEIVER_PID"] != strconv.Itoa(int(fg.PID)) || env["SKID_NATIVE_PROFILE"] != profile.Command || !validWorkspacePath(cwd) {
		return "", ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", ""
	}
	switch s.Provider {
	case agentruntime.ProviderCodex:
		if _, ok := installedCodexRoute(home, profile.Command, profile.Home); !ok {
			return "", ""
		}
	case agentruntime.ProviderClaude:
		// The installed dev-server wrapper has one fixed body for these two
		// profiles. It selects this home and execs the observed native image.
		if profile.Command != "claude-work" && profile.Command != "claude-work2" || profile.AuthHome != filepath.Join(home, "."+profile.Command) {
			return "", ""
		}
		wrapper, err := os.ReadFile(filepath.Join(home, "bin", profile.Command))
		pin := sha256.Sum256(wrapper)
		image, statErr := os.Stat(filepath.Join(home, ".local/bin/claude"))
		if err != nil || hex.EncodeToString(pin[:]) != "bece9b9d0eadc099bb61751699647dc8684020f9e0c2517e251f6d05cdb1a127" ||
			statErr != nil || !process.SameMappedImage(fg.PID, image) {
			return "", ""
		}
	}
	if born && birth.Conversation == nil && birth.Settings.CWD == cwd {
		if env["SKID_NATIVE_ARGV_SHA256"] == nativeArgvDigest(nativeProfileArguments(profile, birth.Settings.Model, birth.Settings.Effort)) {
			return p.Generation, ""
		}
	}
	if env["SKID_NATIVE_ACCESS"] == "explicit-bypass" {
		return "", cwd
	}
	return "", ""
}

func nativeArgvDigest(args []string) string {
	h := sha256.New()
	for _, arg := range args {
		h.Write([]byte(arg))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Subject identifies the foreground independently of its report. An empty
// result means the caller has insufficient evidence to compare subjects.
func (s RecoverySelection) Subject() string {
	if s.Root.PID <= 0 || s.Foreground.PID <= 0 || !s.Observed &&
		(s.Provider == agentruntime.ProviderClaude || s.Provider == agentruntime.ProviderCodex) &&
		(s.Profile == "" || s.Account == "" || s.Provider == agentruntime.ProviderCodex && s.Producer == "") {
		return ""
	}
	var generation string
	if len(s.Bindings) != 0 {
		if b, ok := s.Bindings[0].(api.OwnedBinding); ok {
			generation = b.Generation
		}
	}
	data, _ := json.Marshal([]any{s.Server, s.Pane, generation, s.Root.PID, s.Root.StartIdentity,
		s.Foreground.PID, s.Foreground.StartIdentity, s.Foreground.Executable, s.Provider, s.Profile, s.Account,
		s.Producer})
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

// Origin changes on a proved surface or report change. A non-dispositive
// failure has no origin. Preserve the last qualified row unless another
// positively identified subject has replaced it.
func (s RecoverySelection) Origin() string {
	if !s.Observed {
		return ""
	}
	data, _ := json.Marshal([]any{s.Subject(), s.Report, s.Revision, s.Mode, s.Thread})
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

type RecoveryLaunchSettings = agentLaunchSettings

type ResolvedRecoverySelection struct {
	Conversation   api.AgentConversation
	NativeThread   string
	SettingsLaunch string                 // original Skid authority when present
	Settings       RecoveryLaunchSettings // equivalent verified effective settings for this selection
}

// The caller invalidates the old intent before requesting catalog work. This
// method is read-only. The caller commits a result with its observation CAS.
func (m *Manager) ResolveRecoverySelection(parent context.Context, s RecoverySelection) (ResolvedRecoverySelection, error) {
	var out ResolvedRecoverySelection
	if s.Reason != "" && s.Reason != "receiver_image_unverified" || len(s.Bindings) == 0 || !api.ValidUUID(s.Thread) ||
		(s.Provider != agentruntime.ProviderCodex || s.Mode != "writable") && (s.Provider != agentruntime.ProviderClaude || s.Mode != "registry") {
		return out, ErrRetainedUnavailable
	}
	profile, ok := m.Profile(s.Profile)
	if !ok || profile.Provider != s.Provider {
		return out, ErrRetainedUnavailable
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	if s.Reason == "receiver_image_unverified" {
		if m.codexWriterDigest(ctx, s.Foreground.Executable, s.Foreground.PID, "") != m.codexReceiverImage {
			return out, errCodexReceiverUnverified
		}
		s.Reason = ""
	}
	settings := agentLaunchSettings{Profile: string(s.Profile), CWD: s.ManualCWD}
	if s.SettingsLaunch != "" {
		birth, err := m.readBirth(s.SettingsLaunch)
		if err != nil || !birth.Settings.exactReopenAllowed() || birth.Account != s.Account || birth.Settings.Profile != string(s.Profile) {
			return out, errors.New("original_launch_settings_unverified")
		}
		settings = *birth.Settings
	}
	if !validWorkspacePath(settings.CWD) {
		return out, errors.New("original_launch_settings_unverified")
	}
	selected := api.AgentConversation{Provider: s.Provider.String(), Account: s.Account, Thread: s.Thread}
	app, native, err := m.conversationIDs(ctx, selected.Provider, selected.Account, settings.CWD, s.Thread, true)
	if err != nil || native != s.Thread {
		return out, ErrRetainedUnavailable
	}
	selected.Thread = app
	var command string
	if s.Provider == agentruntime.ProviderCodex {
		command, settings.NativeCodexImage, err = m.qualifiedCodexResume(ctx, profile, TerminalInput{Model: settings.Model, Effort: settings.Effort}, native)
		settings.NativeCodexExplicitBypass = true
	} else {
		command, err = nativeProfileCommand(profile, settings.Model, settings.Effort)
		command = claudeResumeCommand(profile.Command, command, native, true)
		settings.NativeClaudeExplicitBypass = true
	}
	if err != nil {
		return out, err
	}
	digest := sha256.Sum256([]byte(command))
	settings.CommandDigest = hex.EncodeToString(digest[:])
	settings.RouteDigest = launchRouteDigest(api.LaunchNative, profile, s.Account, native)
	settings.RecoveryRouteDigest = launchRouteDigest(api.LaunchNative, profile, s.Account, "")
	last, err := m.observeRecoverySelections(ctx, s.Pane)
	if err != nil || len(last.Selections) != 1 || !reflect.DeepEqual(s, last.Selections[0]) {
		return out, ErrTerminalTargetChanged
	}
	return ResolvedRecoverySelection{Conversation: selected, NativeThread: native, SettingsLaunch: s.SettingsLaunch, Settings: settings}, nil
}
