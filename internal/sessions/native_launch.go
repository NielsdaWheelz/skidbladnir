package sessions

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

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
		if !c.MatchesAccount(b.Provider, b.Account) {
			return refuse("account_changed")
		}
		app, native, err := m.conversationIDs(ctx, c.Provider, c.Account, cwd, c.Thread, true)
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
		account, err := agentruntime.ObservedAccountScope(a.Provider, env)
		if err != nil || account != c.Account {
			return b.Receipt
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
