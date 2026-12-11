package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"strconv"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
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
	Mode                     string // title, registry, shell
	Observed                 bool   // positive surface or report evidence, including an observed displacement
	Report                   string // Codex OSC title or Claude registry selection
	Reason                   string
	// A verified public birth or a bounded argument set witnessed in the
	// installed manual wrapper. Empty values leave replay settings unknown.
	SettingsLaunch            string
	ManualCWD                 string
	ManualModel, ManualEffort *string
}

// A generated child's return can outlive its selection of the foreground.
type NativeLaunchReturn struct {
	Generation, WaitKey string
}

type RecoverySelectionBatch struct {
	Source     RecoverySource
	Selections []RecoverySelection
	raw        []tmux.RawTerminal
	files      map[string]os.FileInfo
}

// OwnsRaw reports survival of a previously bound terminal. The raw census
// alone is not a registration or authority to select a conversation.
func (b RecoverySelectionBatch) OwnsRaw(binding api.OwnedBinding) bool {
	for _, row := range b.raw {
		if row.Generation == binding.Generation && row.PaneID == binding.Pane {
			return true
		}
	}
	return false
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
	if err != nil {
		return RecoverySelectionBatch{}, err
	}
	batch := RecoverySelectionBatch{files: make(map[string]os.FileInfo)}
	if wantPane == "" {
		batch.raw, err = m.tmux.ListRawTerminals(ctx)
		if err != nil {
			return RecoverySelectionBatch{}, err
		}
	}
	if server.Epoch == "" {
		return batch, nil
	}
	source, err := observeRecoverySource(server)
	if err != nil {
		return RecoverySelectionBatch{}, err
	}
	batch.Source = source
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
		} else if s.Mode == "title" && (q.CWD != p.CWD || codexObservedTitle(q.Title) != codexObservedTitle(p.Title)) {
			s.Report, s.Thread, s.Reason, s.Observed = "", "", "selection_changed", true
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
		if (s.Thread == "" && s.Mode != "title") || !s.Observed {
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
		s.Mode = "registry"
		s.Observed = s.Report != ""
		if s.Thread == "" {
			s.Reason = "registry_unverified"
		}
	} else {
		s.Mode, s.Report, s.Observed = "title", codexObservedTitle(pane.Title), true
		if host, _ := os.Hostname(); s.Report == host {
			s.Report = ""
		}
		if s.Report == "" {
			s.Reason = "title_missing"
		}
	}
	m.recoveryNativeSettings(server, pane, profile, &s, env, born)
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
		(s.Profile == "" || s.Account == "") {
		return ""
	}
	var generation string
	if len(s.Bindings) != 0 {
		if b, ok := s.Bindings[0].(api.OwnedBinding); ok {
			generation = b.Generation
		}
	}
	data, _ := json.Marshal([]any{s.Server, s.Pane, generation, s.Root.PID, s.Root.StartIdentity,
		s.Foreground.PID, s.Foreground.StartIdentity, s.Foreground.Executable, s.Provider, s.Profile, s.Account})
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
	var titleCWD string
	if s.Mode == "title" {
		titleCWD = s.CWD
	}
	data, _ := json.Marshal([]any{s.Subject(), s.Report, s.Mode, s.Thread, titleCWD})
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

type RecoveryLaunchSettings = agentLaunchSettings

type ResolvedRecoverySelection struct {
	Reason         string // verified launch settings may survive an unresolved stock title
	Conversation   api.AgentConversation
	NativeThread   string
	SettingsLaunch string                  // original Skid authority when present
	Settings       *RecoveryLaunchSettings // nil when the original effective settings are unknown
}

// The caller invalidates the old intent before requesting catalog work. This
// method is read-only. The caller commits a result with its observation CAS.
func (m *Manager) ResolveRecoverySelection(parent context.Context, s RecoverySelection) (ResolvedRecoverySelection, error) {
	var out ResolvedRecoverySelection
	if !s.Observed || len(s.Bindings) == 0 ||
		!(s.Provider == agentruntime.ProviderCodex && s.Mode == "title" && (s.Reason == "" || s.Reason == "title_missing") ||
			s.Provider == agentruntime.ProviderClaude && s.Mode == "registry" && (s.Reason == "" && api.ValidUUID(s.Thread) || s.Reason == "registry_unverified" && s.Thread == "")) {
		return out, ErrRetainedUnavailable
	}
	profile, ok := m.Profile(s.Profile)
	if !ok || profile.Provider != s.Provider {
		return out, ErrRetainedUnavailable
	}
	// Catalog reads and executable checks start provider subprocesses. At gateway
	// startup a busy account can have many panes. Queue before the read deadline
	// so those panes cannot exhaust one another's time or process budget.
	select {
	case m.recoveryLookups <- struct{}{}:
		defer func() { <-m.recoveryLookups }()
	case <-parent.Done():
		return out, parent.Err()
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	// A native identity belongs to the observed account even if the original
	// process predates Skid's launch receipts. Never infer grants from a name.
	thread := s.Thread
	out.Reason = s.Reason
	if s.Mode == "title" {
		if s.Report == "" {
			out.Reason = "title_missing"
		} else {
			thread, out.Reason = m.recoveryCodexTitle(ctx, profile, s.Account, RecoveryTitle{Text: s.Report, CWD: s.CWD})
		}
	}
	if out.Reason == "" {
		app, native, err := m.conversationIDs(ctx, s.Provider.String(), s.Account, "", thread, true)
		if err != nil || native != thread {
			out.Reason = "conversation_unverified"
		} else {
			out.Conversation = api.AgentConversation{Provider: s.Provider.String(), Account: s.Account, Thread: app}
			out.NativeThread = native
		}
	}
	settings := agentLaunchSettings{Profile: string(s.Profile), CWD: s.ManualCWD, Model: s.ManualModel, Effort: s.ManualEffort}
	if s.SettingsLaunch != "" {
		birth, err := m.readBirth(s.SettingsLaunch)
		if err == nil && birth.Settings.exactReopenAllowed() && birth.Account == s.Account && birth.Settings.Profile == string(s.Profile) {
			settings = *birth.Settings
			out.SettingsLaunch = s.SettingsLaunch
		}
	}
	if validWorkspacePath(settings.CWD) {
		settings.RecoveryRouteDigest = launchRouteDigest(api.LaunchNative, profile, s.Account, "")
		if out.NativeThread != "" {
			settings.RouteDigest = launchRouteDigest(api.LaunchNative, profile, s.Account, out.NativeThread)
		}
		switch s.Provider {
		case agentruntime.ProviderCodex:
			// The installed foreground and its argv establish the original grant.
			// Writer exclusion is a property of the successor binary. The launch
			// path qualifies that binary before dispatch and verifies it afterward.
			fg := s.Foreground
			image, err := os.Stat(fg.Executable)
			if err == nil && process.SameMappedImage(fg.PID, image) &&
				(installedCodexImage(fg.Executable, image) == fg.Executable || m.codexWriterDigest(ctx, fg.Executable, fg.PID, "") != "") {
				settings.NativeCodexExplicitBypass = true
				out.Settings = &settings
			}
		case agentruntime.ProviderClaude:
			if out.NativeThread != "" {
				command, err := nativeProfileCommand(profile, settings.Model, settings.Effort)
				if err != nil {
					return out, err
				}
				command = claudeResumeCommand(profile.Command, command, out.NativeThread, true)
				digest := sha256.Sum256([]byte(command))
				settings.CommandDigest = hex.EncodeToString(digest[:])
			}
			settings.NativeClaudeExplicitBypass = true
			out.Settings = &settings
		}
	}
	if out.Settings == nil {
		out.SettingsLaunch = ""
		if out.Reason == "" {
			out.Reason = "original_launch_settings_unverified"
		}
	}
	// A slow catalog or grant probe cannot consume the time needed to fence
	// its result. Even an unavailable reason needs a current pane observation.
	recheck, done := context.WithTimeout(parent, 5*time.Second)
	defer done()
	last, err := m.observeRecoverySelections(recheck, s.Pane)
	if err != nil {
		return out, err
	}
	if len(last.Selections) != 1 || !reflect.DeepEqual(s, last.Selections[0]) {
		return out, ErrTerminalTargetChanged
	}
	return out, nil
}
