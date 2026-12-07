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
// moves. An account with no managed history uses the provider UUID itself.
func (m *Manager) nativeConversationIDs(ctx context.Context, c api.AgentConversation, cwd string, requireOpen bool) (app, native string, err error) {
	if !api.ValidUUID(c.Thread) || !api.ValidSHA256(c.Account) {
		return "", "", ErrRetainedUnavailable
	}
	useCatalog := func() (string, string, error) {
		return m.conversationIDs(ctx, c.Provider, c.Account, cwd, c.Thread, requireOpen)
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
	if !found || sample.Login == "" {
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
	if !ok || !strings.EqualFold(profile.AccountEmail, sample.Login) {
		return "", "", errWriterUnavailable
	}
	account, err := agentruntime.AccountScope(profile)
	return account, sample.Status.ConversationID, err
}

// launchNative runs under the same host mutation gate as a managed birth.
// The launch UUID is also the generation of the owned raw terminal, so a lost
// tmux reply can be observed without issuing the launch a second time.
func (m *Manager) launchNative(ctx context.Context, r api.AgentLaunchRequest, b agentBirth, label group.Label, confirmed *tmux.ServerIdentity) (api.AgentLaunchReceipt, error) {
	id := b.Receipt.LaunchID
	refuse := func(reason string) (api.AgentLaunchReceipt, error) {
		b.Receipt.State, b.Receipt.Reason = "refused", reason
		return b.Receipt, m.writeBirth(b)
	}
	var original *agentLaunchSettings
	if r.ResumeFrom != "" {
		prior, err := m.readBirth(r.ResumeFrom)
		if err != nil || prior.Receipt.Interface != api.LaunchNative || !prior.matchesConversation(*r.Conversation) || prior.Settings == nil {
			return refuse("original_launch_settings_unverified")
		}
		original = prior.Settings
		r.Profile, r.CWD, r.Model, r.Effort = original.Profile, original.CWD, original.Model, original.Effort
	}
	ti := TerminalInput{CWD: r.CWD, NativeProfile: r.Profile, ExpectedAccount: r.ExpectedAccount, Model: r.Model, Effort: r.Effort, Parent: r.Parent, Admission: r.Admission, Group: label}
	if r.OptionalTmuxName != nil {
		ti.OptionalTmuxName = *r.OptionalTmuxName
	}
	if r.Objective != nil {
		ti.Objective = *r.Objective
	}
	input := createInput{TerminalInput: ti, nativeGeneration: id}
	cwd, profile, err := m.validateCreate(input)
	if err != nil {
		return refuse(err.Error())
	}
	cwd, err = filepath.EvalSymlinks(cwd)
	if err != nil {
		return refuse("workspace_unavailable")
	}
	b.Provider = profile.Provider.String()
	if profile.Provider != "" {
		b.Account, err = agentruntime.AccountScope(profile)
		if err != nil {
			return refuse("account_unavailable")
		}
	}
	command, err := m.nativeCommand(ctx, profile, ti)
	if err != nil {
		return refuse(err.Error())
	}
	var claim agentWriter
	if c := r.Conversation; c != nil {
		if profile.Provider == agentruntime.ProviderAntigravity {
			active, err := agentruntime.ActiveAntigravityScope(profile)
			if err != nil {
				return refuse("account_unavailable")
			}
			if conflict, err := m.activeAntigravityWriter(ctx, active, c.Thread); err != nil {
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
		b.Conversation = &owner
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
			if live.Socket != "" {
				return refuse("conversation is open in managed; reopen its original session")
			}
			if r.Model != nil || r.Effort != nil || r.Parent != nil || r.OptionalTmuxName != nil || r.Objective != nil || r.Group != nil {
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
			command += " resume "
		case agentruntime.ProviderClaude:
			command += " --resume "
		case agentruntime.ProviderAntigravity:
			command += " --conversation "
		default:
			return refuse("provider_resume_unsupported")
		}
		command += quoteLaunchArgument(native)
		claim = agentWriter{Conversation: owner, Boot: boot, LaunchID: id, NativeGeneration: id, Journal: held.retainedJournal()}
	}
	b.Settings = &agentLaunchSettings{Profile: r.Profile, CWD: cwd, Model: r.Model, Effort: r.Effort, CommandDigest: fmt.Sprintf("%x", sha256.Sum256([]byte(command)))}
	if original != nil && !original.matches(*b.Settings) {
		return refuse("original_launch_settings_changed")
	}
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
	created, err := m.createLocked(dispatch, input, nil, confirmed)
	if err != nil && !errors.Is(err, ErrCreateDispatchUnknown) && created.Target() == nil {
		if claim.LaunchID != "" {
			claim.NotStarted = true
			if e := m.writeWriter(claim); e != nil {
				return b.Receipt, e
			}
		}
		return refuse(err.Error())
	}
	return m.observeNativeBirth(dispatch, b), nil
}

// The active store carries an opaque home binding even when stock ACP provides
// no account name. A native resume cannot create another writer for that visit.
func (m *Manager) activeAntigravityWriter(ctx context.Context, account, thread string) (bool, error) {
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
			m.previousWriterExited(held, boot) {
			continue
		}
		if held.Conversation.Thread == thread {
			return true, nil
		}
		_, native, err := m.conversationIDs(ctx, held.Conversation.Provider, account, "", held.Conversation.Thread, false)
		if err != nil {
			return false, err
		}
		if native == thread {
			return true, nil
		}
	}
	return false, nil
}

func (m *Manager) observeNativeBirth(ctx context.Context, b agentBirth) api.AgentLaunchReceipt {
	if b.Receipt.State != "unknown" {
		return b.Receipt
	}
	id := b.Receipt.LaunchID
	target, err := m.rawGenerationTarget(ctx, id)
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
		server, err := parseLifetime(target.TmuxID, target.IdentityToken)
		if err != nil {
			return b.Receipt
		}
		owners, err := m.tmux.ReadRawPanes(ctx, server)
		if err != nil {
			return b.Receipt
		}
		rows := owners[target.TmuxID]
		i := slices.IndexFunc(rows, func(o tmux.RawOwner) bool { return o.PaneID == target.PaneID && o.Generation == id })
		if i < 0 {
			return b.Receipt
		}
		f, a, env, err := paneWriter(processinfo.PID(rows[i].ShellPID))
		if err != nil || f == nil || a.Provider.String() != c.Provider || a.WorkerSocket != "" {
			return b.Receipt
		}
		account, thread, err := m.observedNativeConversation(ctx, a.Provider, env, *f, target.IdentityToken, target.PaneID)
		if err != nil || account != c.Account {
			return b.Receipt
		}
		if thread == "" && (a.Provider == agentruntime.ProviderClaude || a.Provider == agentruntime.ProviderAntigravity) {
			return b.Receipt
		}
		if thread != "" {
			_, expected, err := m.nativeConversationIDs(ctx, c, b.Settings.CWD, true)
			if err != nil || expected != thread {
				return b.Receipt
			}
			held.NativeThread = thread
		}
		held.PID, held.Start, held.Target = f.PID, f.StartIdentity, target
		if m.writeWriter(held) != nil {
			return b.Receipt
		}
	}
	done := b
	done.Receipt.State, done.Receipt.Target = "created", target
	done.Receipt.Open = &api.SessionOpen{Kind: "terminal", PaneID: target.PaneID, Generation: id}
	if m.writeBirth(done) != nil {
		return b.Receipt
	}
	return done.Receipt
}
