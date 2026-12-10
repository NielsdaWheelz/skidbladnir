package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/agynative"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// Only the managed catalog can resolve aliases, archived visits and workspace
// moves. Codex always checks the current binding before it claims a selected visit.
func (m *Manager) nativeConversationIDs(ctx context.Context, c api.AgentConversation, cwd string, requireOpen bool) (app, native string, err error) {
	if !api.ValidUUID(c.Thread) || !api.ValidSHA256(c.Account) {
		return "", "", ErrRetainedUnavailable
	}
	useCatalog := func() (string, string, error) {
		return m.conversationIDs(ctx, c.Provider, c.Account, cwd, c.Thread, requireOpen)
	}
	if c.Provider == agentruntime.ProviderCodex.String() {
		return useCatalog()
	}
	writers, err := m.savedWriters()
	if err != nil {
		return "", "", err
	}
	for _, w := range writers {
		if w.Conversation.MatchesAccount(c.Provider, c.Account) && (w.NativeGeneration == "" || w.Journal != nil) {
			return useCatalog()
		}
	}
	dir := managedworker.ResultDirectory(filepath.Dir(m.recovery.path))
	files, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", "", err
	}
	for _, f := range files {
		name := f.Name()
		if !strings.HasSuffix(name, ".identity.json") || !strings.HasPrefix(name, "managed-") && !strings.HasPrefix(name, "saved-") {
			continue
		}
		var header struct{ Environment, Provider, Account string }
		data, err := privatefile.Read(filepath.Join(dir, name), 1<<20)
		if err != nil || json.Unmarshal(data, &header) != nil || header.Environment == "" || header.Provider == "" || !api.ValidSHA256(header.Account) {
			return "", "", ErrRetainedUnavailable
		}
		if header.Environment == m.recovery.machine.String() && strings.EqualFold(header.Provider, c.Provider) && header.Account == c.Account {
			return useCatalog()
		}
	}
	return c.Thread, c.Thread, nil
}

func (m *Manager) observedNativeConversation(ctx context.Context, provider agentruntime.Provider, env map[string]string, foreground processinfo.Observation, terminal, pane string) (string, string, error) {
	return m.observedNativeVisit(ctx, provider, env, foreground, terminal, pane, "")
}

// An active-home managed lease compares native thread ids within that home,
// regardless of the enrolled subscriber. Other callers still require the
// native observer to prove the specific enrolled login.
func (m *Manager) observedNativeVisit(ctx context.Context, provider agentruntime.Provider, env map[string]string, foreground processinfo.Observation, terminal, pane, activeScope string) (string, string, error) {
	if provider != agentruntime.ProviderAntigravity {
		account, err := agentruntime.ObservedAccountScope(provider, env)
		return account, agentruntime.NativeProcessThread(ctx, provider, env, foreground.PID), err
	}
	sample, found := agynative.Read(terminal, pane, foreground.PID, foreground.StartIdentity)
	if !found {
		return "", "", errWriterUnavailable
	}
	key := agentruntime.MatchProfile(m.Profiles(), provider, env)
	profile, ok := m.Profile(key)
	if ok && activeScope != "" {
		active, err := agentruntime.ActiveAntigravityScope(profile)
		if err == nil && active == activeScope {
			return active, sample.Status.ConversationID, nil
		}
	}
	if !ok || sample.Login == "" || !strings.EqualFold(profile.AccountEmail, sample.Login) {
		return "", "", errWriterUnavailable
	}
	account, err := agentruntime.AccountScope(profile)
	return account, sample.Status.ConversationID, err
}

// launchNative runs under the same host mutation gate as a managed birth.
// The launch UUID is also the generation of the owned raw terminal, so a lost
// tmux reply can be observed without issuing the launch a second time.
func (m *Manager) launchNative(ctx context.Context, r api.AgentLaunchRequest, b agentBirth, label group.Label, confirmed *tmux.ServerIdentity, permit *LifecycleLaunchPermit, original *agentLaunchSettings) (api.AgentLaunchReceipt, error) {
	id := b.Receipt.LaunchID
	refuse := func(reason string) (api.AgentLaunchReceipt, error) {
		b.Receipt.State, b.Receipt.Reason = "refused", reason
		return b.Receipt, m.writeBirth(b)
	}
	if original != nil {
		r.Profile, r.CWD, r.Model, r.Effort = original.Profile, original.CWD, original.Model, original.Effort
	}
	ti := TerminalInput{CWD: r.CWD, NativeProfile: r.Profile, ExpectedAccount: r.ExpectedAccount, Model: r.Model, Effort: r.Effort, Parent: r.Parent, Admission: r.Admission, Group: label}
	ti.nativeFirstInput = r.FirstInputID != ""
	if r.OptionalTmuxName != nil {
		ti.OptionalTmuxName = *r.OptionalTmuxName
	}
	if r.Objective != nil {
		ti.Objective = *r.Objective
	}
	input := createInput{TerminalInput: ti, nativeGeneration: id, launchPermit: permit, holdInput: ti.nativeFirstInput}
	cwd, profile, err := m.validateCreate(input)
	if err != nil {
		return refuse(err.Error())
	}
	cwd, err = filepath.EvalSymlinks(cwd)
	if err != nil {
		return refuse("workspace_unavailable")
	}
	input.CWD = cwd
	b.Provider = profile.Provider.String()
	activeOwner := profile.Provider == agentruntime.ProviderAntigravity && (ti.nativeFirstInput || original != nil && original.ActiveAntigravity)
	if activeOwner && !r.RunAs.UsesSelectedLogin() {
		return refuse("account_unverified")
	}
	if profile.Provider != "" {
		scope := agentruntime.AccountScope
		if activeOwner {
			scope = agentruntime.ActiveAntigravityScope
		}
		b.Account, err = scope(profile)
		if err != nil {
			return refuse("account_unavailable")
		}
	}
	command, err := m.nativeCommand(ctx, profile, ti)
	if err != nil {
		return refuse(err.Error())
	}
	if activeOwner {
		// A shell child can be replaced without changing tmux's pane PID.
		// This birth makes stock the root that the held input queue guards.
		command = "exec " + command
	}
	var claim agentWriter
	var codexImage string
	if c := r.Conversation; c != nil {
		if profile.Provider == agentruntime.ProviderAntigravity {
			active, err := agentruntime.ActiveAntigravityScope(profile)
			if err != nil {
				return refuse("account_unavailable")
			}
			if conflict, err := m.activeAntigravityWriter(ctx, active, *c, activeOwner); err != nil {
				return refuse("native_writer_unverified")
			} else if conflict {
				return refuse("conversation is open in managed; reopen its original session")
			}
		}
		if !c.MatchesAccount(b.Provider, b.Account) {
			return refuse("account_changed")
		}
		// An app id already held by an exact managed peer is sufficient to
		// refuse a native birth, even when the catalog executable is offline.
		if prior, err := m.readWriter(*c); err == nil && prior.Target != nil && prior.Target.ConversationID == c.Thread {
			if _, err := m.detachedWriter(ctx, prior, prior.LaunchID); err == nil {
				return refuse("conversation is open in managed; reopen its original session")
			}
		}
		app, native, err := m.nativeConversationIDs(ctx, *c, cwd, true)
		if err != nil {
			return refuse("conversation_unverified")
		}
		owner := api.AgentConversation{Provider: c.Provider, Account: c.Account, Thread: app}
		if permit != nil && (permit.Conversation == nil || *permit.Conversation != owner || permit.NativeThread != native) {
			return refuse("reserved conversation changed")
		}
		b.Conversation = &owner
		b.ResumeThread = native
		if profile.Provider == agentruntime.ProviderCodex {
			if _, err := m.writerHandoff(owner, ""); err != nil {
				return refuse(err.Error())
			}
			selection := r
			selection.Conversation, selection.ExpectedAccount, selection.CWD = &owner, owner.Account, cwd
			row, err := m.retainedSelection(ctx, profile, cwd, selection)
			if err != nil || row.AppOnly {
				return refuse("conversation_unverified")
			}
		}
		held, err := m.readWriter(owner)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return refuse("writer_unverified")
		}
		boot, err := processinfo.BootIdentity()
		if err != nil {
			return b.Receipt, err
		}
		live, err := m.inspectConversation(ctx, owner, held.Target, "", api.LaunchNative)
		if err != nil {
			return refuse(err.Error())
		}
		if live != nil {
			if permit != nil && permit.Destination != nil {
				// A surviving writer is an independent place to visit. It cannot
				// acknowledge the birth reserved for this particular empty pane.
				return refuse("writer_in_use")
			}
			if live.Socket != "" {
				return refuse("conversation is open in managed; reopen its original session")
			}
			if original != nil {
				settings, err := m.exactLaunchSettings(held.NativeGeneration, owner)
				if err != nil || !original.matches(*settings) || original.NativeCodexExplicitBypass != settings.NativeCodexExplicitBypass {
					return refuse("live_writer_launch_settings_unverified")
				}
			} else if r.Model != nil || r.Effort != nil || r.Parent != nil || r.OptionalTmuxName != nil || r.Objective != nil || r.Group != nil {
				return refuse("the live writer has its own launch settings")
			}
			// Only offer a raw pane previously bound to the exact native generation.
			if held.NativeGeneration == "" || held.Target == nil || *held.Target != *live.Target || held.PID != live.PID || held.Start != live.Start {
				return refuse("native_writer_unverified")
			}
			target, err := m.rawGenerationTarget(ctx, held.NativeGeneration)
			if err != nil || target == nil || *target != *held.Target {
				return refuse("native_writer_unverified")
			}
			b.Receipt.State, b.Receipt.Target = "reattached", target
			b.Receipt.Open = &api.SessionOpen{Kind: "terminal", PaneID: target.PaneID, Generation: held.NativeGeneration}
			return b.Receipt, m.writeBirth(b)
		}
		if held.LaunchID != "" && !m.previousWriterExited(held, boot) {
			return refuse("previous_writer_exit_unverified")
		}
		if strings.ContainsAny(profile.Command, "\\\"'`$;&|<>(){}[]*?!~=#") || strings.ContainsFunc(profile.Command, unicode.IsSpace) {
			return refuse("resume requires a profile command that forwards arguments")
		}
		switch profile.Provider {
		case agentruntime.ProviderCodex:
			command, codexImage, err = m.qualifiedCodexResume(ctx, profile, ti, native)
			if err != nil {
				return refuse(err.Error())
			}
		case agentruntime.ProviderClaude:
			restoreGrant := permit != nil && permit.RecoverySettings != nil
			if restoreGrant && (original == nil || !original.NativeClaudeExplicitBypass) {
				return refuse("the original native claude permissions were unverified")
			}
			command = claudeResumeCommand(profile.Command, command, native, restoreGrant)
		case agentruntime.ProviderAntigravity:
			command += " --conversation " + quoteLaunchArgument(native)
		default:
			return refuse("provider_resume_unsupported")
		}
		claim = agentWriter{Conversation: owner, Boot: boot, LaunchID: id, NativeGeneration: id, Journal: held.retainedJournal()}
	}
	routeThread := b.ResumeThread
	if activeOwner {
		// Exact settings and the proved saved address have separate owners.
		routeThread = ""
	}
	b.Settings = &agentLaunchSettings{
		Profile: r.Profile, CWD: cwd, Model: r.Model, Effort: r.Effort, ActiveAntigravity: activeOwner,
		CommandDigest:    fmt.Sprintf("%x", sha256.Sum256([]byte(command))),
		NativeCodexImage: codexImage,
		RouteDigest:      launchRouteDigest(api.LaunchNative, profile, b.Account, routeThread),
	}
	if activeOwner && original != nil {
		b.Settings.NativeAGYSettings = original.NativeAGYSettings
		if b.Settings.NativeAGYSettings == nil {
			return refuse("original_launch_settings_unverified")
		}
	}
	if original != nil && !original.matches(*b.Settings) {
		return refuse("original_launch_settings_changed")
	}
	if original != nil && profile.Provider == agentruntime.ProviderCodex {
		if !original.NativeCodexExplicitBypass {
			return refuse("the original native codex permissions were inherited or unverified")
		}
		// Recheck the original effective permission on the qualified wrapper.
		command = "SKIDBLADNIR_REQUIRE_CODEX_BYPASS=1 " + command
	}
	if profile.Provider == agentruntime.ProviderCodex && claim.LaunchID != "" {
		command = "SKIDBLADNIR_CODEX_ROUTE_FILE=" + quoteLaunchArgument(m.birthPath(id)+".native-route") + " " + command
	}
	if permit != nil && permit.RecoverySettings != nil && profile.Provider == agentruntime.ProviderClaude {
		// claudeResumeCommand built literal argv from the original explicit grant.
		// The release shell waits for its own foreground child, including when
		// the user's profile wrapper predates companion wait receipts.
		command = "_skid_recovery_foreground " + quoteLaunchArgument(id) + " " + quoteLaunchArgument(m.launchRouter) + " " + strings.TrimPrefix(command, "command ")
	}
	if (profile.Provider == agentruntime.ProviderCodex || profile.Provider == agentruntime.ProviderClaude) && sessionNamePattern.MatchString(profile.Command) {
		// The companion uses this marker to bind its forwarded launch settings.
		command = "SKID_NATIVE_RECEIVER_BIRTH=1 " + command
	}
	b.Receipt.FirstInputID = r.FirstInputID
	if err := m.writeBirth(b); err != nil {
		return b.Receipt, err
	}
	if claim.LaunchID != "" {
		if err := m.writeWriter(claim); err != nil {
			return b.Receipt, err
		}
	}
	input.nativeLaunch = command
	dispatch, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	created, err := m.createLocked(dispatch, input, confirmed)
	if err != nil && !errors.Is(err, ErrCreateDispatchUnknown) && created.Target() == nil {
		if claim.LaunchID != "" {
			claim.NotStarted = true
			if e := m.writeWriter(claim); e != nil {
				return b.Receipt, e
			}
		}
		return refuse(err.Error())
	}
	return m.observeNativeBirth(dispatch, b, permit, &created), nil
}

func claudeResumeCommand(profile, command, native string, explicitBypass bool) string {
	if explicitBypass {
		// The recorded grant is explicit. Do not expand a login alias again.
		command = "command " + quoteLaunchArgument(profile) + " --dangerously-skip-permissions" + strings.TrimPrefix(command, profile)
	}
	return command + " --resume " + quoteLaunchArgument(native)
}

// The active store carries an opaque home binding even when stock ACP provides
// no account name. A native resume cannot create another writer for that visit.
func (m *Manager) activeAntigravityWriter(ctx context.Context, account string, selected api.AgentConversation, activeOwner bool) (bool, error) {
	writers, err := m.savedWriters()
	if err != nil {
		return false, err
	}
	boot, err := processinfo.BootIdentity()
	if err != nil {
		return false, err
	}
	for _, held := range writers {
		if !held.Conversation.MatchesAccount(agentruntime.ProviderAntigravity.String(), account) ||
			activeOwner && held.NativeGeneration != "" && held.Conversation == selected ||
			m.previousWriterExited(held, boot) {
			continue
		}
		if held.Conversation.Thread == selected.Thread {
			return true, nil
		}
		_, native, err := m.conversationIDs(ctx, held.Conversation.Provider, account, "", held.Conversation.Thread, false)
		if err != nil {
			return false, err
		}
		if native == selected.Thread {
			return true, nil
		}
	}
	return false, nil
}

type nativeCodexDispatch struct {
	PID            processinfo.PID
	ExplicitBypass bool
}

// The launch router records the exec-bound PID and the exact alias flag it
// forwarded. A refusal proves it did not execute the provider.
func (m *Manager) nativeCodexRoute(generation string) (nativeCodexDispatch, string) {
	var route nativeCodexDispatch
	data, err := privatefile.Read(m.birthPath(generation)+".native-route", 64)
	if err != nil {
		return route, ""
	}
	value, ok := strings.CutSuffix(string(data), "\n")
	if !ok {
		return route, ""
	}
	switch value {
	case "native_profile_unverified", "original_native_permissions_changed":
		return route, value
	}
	rawPID, access, ok := strings.Cut(value, ":")
	pid, err := strconv.Atoi(rawPID)
	if !ok || err != nil || pid <= 0 || access != "inherited" && access != "explicit-bypass" {
		return route, ""
	}
	return nativeCodexDispatch{PID: processinfo.PID(pid), ExplicitBypass: access == "explicit-bypass"}, ""
}

func (b agentBirth) selectedNativeCodex() bool {
	return b.Receipt.Interface == api.LaunchNative && strings.EqualFold(b.Provider, agentruntime.ProviderCodex.String()) && b.Conversation != nil
}

// The historical terminal effect records the dispatched request, not the selected chat.
func (b agentBirth) codexBirthBinding() (api.OwnedBinding, bool) {
	r := b.Receipt
	if !b.selectedNativeCodex() || !b.matchesConversation(*b.Conversation) || r.State != "created" ||
		!api.ValidUUID(b.ResumeThread) || b.Settings == nil || !api.ValidSHA256(b.Settings.NativeCodexImage) ||
		r.Target == nil || r.Open == nil || r.Open.Kind != "terminal" || r.Open.PaneID != r.Target.PaneID || r.Open.Generation != r.LaunchID {
		return api.OwnedBinding{}, false
	}
	return api.NewOwnedBinding(*r.Target, r.LaunchID), true
}

// A historical launch can expose its original live terminal without attesting
// what conversation, if any, stock Codex is displaying now.
func (m *Manager) codexVisitOpen(ctx context.Context, selected api.AgentConversation, expectedNative string, target *api.Target, generation string) bool {
	b, err := m.readBirth(generation)
	binding, ok := b.codexBirthBinding()
	if err != nil || !ok || target == nil || *b.Receipt.Target != *target || !selected.MatchesAccount(b.Provider, b.Account) ||
		(selected.Thread != b.Conversation.Thread && selected.Thread != b.ResumeThread) || (expectedNative != "" && expectedNative != b.ResumeThread) {
		return false
	}
	held, err := m.readWriter(*b.Conversation)
	if err != nil || held.NotStarted || held.LaunchID != binding.Generation || held.NativeGeneration != binding.Generation ||
		held.Target == nil || *held.Target != *target {
		return false
	}
	pane, err := m.rawOwner(ctx, TerminalTargetFrom(*held.Target), binding.Generation)
	if err != nil {
		return false
	}
	dispatch, _ := m.nativeCodexRoute(generation)
	return m.observedCodexTerminal(ctx, b, held, dispatch, processinfo.PID(pane.ShellPID))
}

// Bind only the exact process that the admitted router execed in this pane.
func (m *Manager) observedCodexTerminal(ctx context.Context, b agentBirth, held agentWriter, dispatch nativeCodexDispatch, root processinfo.PID) bool {
	if b.Settings == nil || !api.ValidSHA256(b.Settings.NativeCodexImage) || root <= 0 || dispatch.PID != root || held.PID != root || held.Start == "" {
		return false
	}
	fg, agent, env, err := paneWriter(root)
	if err != nil || fg == nil || fg.PID != root || fg.StartIdentity != held.Start ||
		agent.Provider != agentruntime.ProviderCodex || agent.WorkerSocket != "" {
		return false
	}
	account, err := agentruntime.ObservedAccountScope(agent.Provider, env)
	if err != nil || account != b.Account || m.codexWriterDigest(ctx, fg.Executable, fg.PID, "") != b.Settings.NativeCodexImage {
		return false
	}
	after, err := processinfo.ObserveForeground(root)
	return err == nil && after == *fg
}

func (m *Manager) observeNativeBirth(ctx context.Context, b agentBirth, permit *LifecycleLaunchPermit, created *ObservedSession) api.AgentLaunchReceipt {
	if b.Receipt.State != "unknown" {
		return b.Receipt
	}
	id := b.Receipt.LaunchID
	var dispatch nativeCodexDispatch
	if b.Conversation != nil && b.Provider == agentruntime.ProviderCodex.String() {
		var reason string
		dispatch, reason = m.nativeCodexRoute(id)
		if reason != "" {
			held, err := m.readWriter(*b.Conversation)
			if err != nil {
				return b.Receipt
			}
			if held.LaunchID == id {
				if held.NativeGeneration != id || held.NativeThread != "" || held.Target != nil {
					return b.Receipt
				}
				held.PID, held.Start, held.NotStarted = 0, "", true
				if m.writeWriter(held) != nil {
					return b.Receipt
				}
			}
			done := b
			done.Receipt.State, done.Receipt.Reason = "refused", reason
			if m.writeBirth(done) != nil {
				return b.Receipt
			}
			return done.Receipt
		}
	}
	var target *api.Target
	var owner *tmux.RawOwner
	var err error
	switch {
	case permit != nil && created != nil && created.Session.activeRawOwner != nil && created.Session.activeRawOwner.Generation == id:
		target, owner = created.Target(), created.Session.activeRawOwner
	case permit != nil:
		session, pane, e := m.tmux.ObserveLaunch(ctx, permit.Server, id)
		if e != nil {
			return b.Receipt
		}
		owner, err = m.tmux.ReadRawPane(ctx, permit.Server, session, pane, id)
		target = &api.Target{TmuxID: session, IdentityToken: permit.Server.SessionToken(session), PaneID: pane}
	default:
		target, err = m.rawGenerationTarget(ctx, id)
	}
	if err != nil || target == nil {
		return b.Receipt
	}
	// Preserve the process binding when a resumed conversation has a writer reservation.
	if b.Conversation != nil {
		c := *b.Conversation
		held, err := m.readWriter(c)
		if err != nil || held.NativeGeneration != id {
			return b.Receipt
		}
		if owner == nil {
			server, err := parseLifetime(target.TmuxID, target.IdentityToken)
			if err != nil {
				return b.Receipt
			}
			owner, err = m.tmux.ReadRawPane(ctx, server, target.TmuxID, target.PaneID, id)
			if err != nil {
				return b.Receipt
			}
		}
		root := processinfo.PID(owner.ShellPID)
		if b.selectedNativeCodex() {
			if held.LaunchID != id || held.NotStarted || held.NativeThread != "" {
				return b.Receipt
			}
			if held.PID == 0 && held.Target == nil {
				if shell, e := processinfo.Observe(root); e == nil {
					held.PID, held.Start = shell.PID, shell.StartIdentity
					if m.writeWriter(held) != nil {
						return b.Receipt
					}
				}
			}
			if !m.observedCodexTerminal(ctx, b, held, dispatch, root) {
				return b.Receipt
			}
			b.Settings.NativeCodexExplicitBypass = dispatch.ExplicitBypass
		} else {
			f, a, env, err := paneWriter(root)
			if err != nil || f == nil || a.Provider.String() != c.Provider || a.WorkerSocket != "" {
				return b.Receipt
			}
			activeScope := ""
			if b.Settings != nil && b.Settings.ActiveAntigravity {
				activeScope = c.Account
				// Stock can publish the requested UUID before loading its account,
				// model or composer. The UUID alone is not an opened receiver.
				sample, ok := agynative.Read(target.IdentityToken, target.PaneID, f.PID, f.StartIdentity)
				if !ok || !sample.Ready() || b.Settings.NativeAGYSettings == nil || sample.EffectiveSettings() != *b.Settings.NativeAGYSettings {
					return b.Receipt
				}
			}
			account, thread, err := m.observedNativeVisit(ctx, a.Provider, env, *f, target.IdentityToken, target.PaneID, activeScope)
			if err != nil || account != c.Account || b.Settings == nil || !api.ValidUUID(b.ResumeThread) || thread != b.ResumeThread {
				return b.Receipt
			}
			app, current, err := m.nativeConversationIDs(ctx, c, b.Settings.CWD, true)
			if err != nil || app != c.Thread || current != thread {
				return b.Receipt
			}
			if a.Provider == agentruntime.ProviderClaude && permit != nil && permit.RecoverySettings != nil {
				profile, ok := m.Profile(agentruntime.ProfileKey(b.Settings.Profile))
				args := append(nativeProfileArguments(profile, b.Settings.Model, b.Settings.Effort), "--resume", thread)
				if !ok || env["SKID_NATIVE_RECEIVER_PID"] != strconv.Itoa(int(f.PID)) {
					return b.Receipt
				}
				if env["SKID_NATIVE_ARGV_SHA256"] != nativeArgvDigest(args) {
					// Older wrappers forward literal argv without publishing a digest.
					// Confirm the grant, options and exact id on the enrolled foreground.
					home, err := os.UserHomeDir()
					if err != nil || !installedClaudeRecoveryRoute(home, profile, *f) {
						return b.Receipt
					}
					argv, err := processinfo.ObserveForegroundArguments(root, *f)
					if err != nil || len(argv) < 2 || argv[1] != "--dangerously-skip-permissions" || !slices.Equal(argv[2:], args) {
						return b.Receipt
					}
				}
				b.Settings.NativeClaudeExplicitBypass = true
			}
			after, err := processinfo.ObserveForeground(root)
			if err != nil || after != *f {
				return b.Receipt
			}
			held.NativeThread, held.PID, held.Start = thread, f.PID, f.StartIdentity
		}
		held.Target = target
		if m.writeWriter(held) != nil {
			return b.Receipt
		}
	}
	done := b
	if b.Receipt.FirstInputID != "" {
		if owner == nil {
			owner, err = m.rawOwner(ctx, TerminalTargetFrom(*target), id)
			if err != nil {
				return b.Receipt
			}
		}
		root, err := processinfo.Observe(processinfo.PID(owner.ShellPID))
		if err != nil {
			return b.Receipt
		}
		done.FirstInputRoot = &nativeFirstInputRoot{PID: root.PID, Start: root.StartIdentity}
	}
	done.Receipt.State, done.Receipt.Target = "created", target
	done.Receipt.Open = &api.SessionOpen{Kind: "terminal", PaneID: target.PaneID, Generation: id}
	if m.writeBirth(done) != nil {
		return b.Receipt
	}
	return done.Receipt
}
