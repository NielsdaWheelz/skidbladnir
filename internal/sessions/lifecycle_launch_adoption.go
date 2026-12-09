package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

type LegacyLaunchPhase string

const LegacyLaunchStopped LegacyLaunchPhase = "stopped"

type LegacyLaunchProof struct {
	Generation, Boot, Socket string
	PID                      process.PID
	Start                    process.StartIdentity
	Phase                    LegacyLaunchPhase
	Binding                  api.SessionBinding
	Conversation             api.AgentConversation
	NativeThread, Evidence   string
	nativeHistory            *legacyNativeTerminalHistory
}

type legacyNativeTerminalHistory struct {
	target     api.Target
	provider   agentruntime.Provider
	account    string
	lostServer bool
}

type LegacyLaunchQualification struct {
	Writers            map[string]LegacyLaunchProof
	Births             map[string]LegacyLaunchProof
	Blockers           []string
	stoppedPredecessor bool
}

// Run with legacy launch, close, and checkpoint writers fenced. Revalidate
// under the publication gate. This observes the original runtime; no stop,
// authorization, recovery, provider input or new worker is sent.
func (m *Manager) QualifyLegacyWriters(ctx context.Context, manifest LegacyLaunchManifest) (LegacyLaunchQualification, error) {
	return m.qualifyLegacyWriters(ctx, manifest, false)
}

// QualifyStoppedPredecessorWriters also admits verified dead, detached /3
// workers as read-only history. The caller must keep the original gateway
// fenced, archive its unsettled work, and prevent reuse of its old journal.
func (m *Manager) QualifyStoppedPredecessorWriters(ctx context.Context, manifest LegacyLaunchManifest) (LegacyLaunchQualification, error) {
	return m.qualifyLegacyWriters(ctx, manifest, true)
}

func (m *Manager) qualifyLegacyWriters(ctx context.Context, manifest LegacyLaunchManifest, stoppedPredecessor bool) (LegacyLaunchQualification, error) {
	q := LegacyLaunchQualification{Writers: map[string]LegacyLaunchProof{}, Births: map[string]LegacyLaunchProof{}, stoppedPredecessor: stoppedPredecessor}
	boot, err := process.BootIdentity()
	if err != nil {
		return q, err
	}
	unchanged := func() error {
		fresh, e := ReadLegacyLaunchManifest(m.recovery.path)
		if e != nil {
			return e
		}
		if !reflect.DeepEqual(fresh, manifest) {
			return errors.New("legacy launch manifest changed during conversion")
		}
		return nil
	}
	if e := unchanged(); e != nil {
		return q, e
	}
	recovered := map[string]string{}
	current := map[api.AgentConversation]string{}
	sockets := map[string]bool{}
	for _, record := range manifest.Writers {
		if err := ctx.Err(); err != nil {
			return q, err
		}
		if _, duplicate := q.Writers[record.Generation]; duplicate {
			return q, fmt.Errorf("writer %s appears twice", record.Generation)
		}
		held, err := m.readWriter(record.Conversation)
		if err != nil {
			return q, err
		}
		if held.BirthID != "" {
			if _, ok := recovered[held.BirthID]; ok {
				return q, fmt.Errorf("duplicate recovery child for birth %s", held.BirthID)
			}
			recovered[held.BirthID] = held.LaunchID
		}
		current[held.Conversation] = held.LaunchID
		if held.Socket != "" {
			sockets[held.Socket] = true
		}
		var proof LegacyLaunchProof
		if binding, ok := m.retainedLegacyCodexPane(ctx, boot, held); ok {
			proof = LegacyLaunchProof{Phase: "unresolved", Binding: binding, Evidence: "original native process retained; selected conversation unverified"}
		} else {
			proof = m.observeLegacyWriter(ctx, boot, held, stoppedPredecessor)
		}
		q.Writers[record.Generation] = proof
		if proof.Phase == "unresolved" && proof.Binding == nil {
			q.Blockers = append(q.Blockers, record.Generation+": "+proof.Evidence)
		}
	}
	orphans, err := m.unownedLegacyJournals(ctx, sockets)
	if err != nil {
		return q, err
	}
	q.Blockers = append(q.Blockers, orphans...)
	for _, b := range manifest.Births {
		if err := ctx.Err(); err != nil {
			return q, err
		}
		r := b.Receipt
		if r.State == "refused" {
			phase := LegacyLaunchPhase("refused")
			if r.Terminal != nil || r.NativeArchiveRestored {
				phase = "partial"
				if r.Terminal != nil {
					q.Blockers = append(q.Blockers, b.ID+": partial ordinary terminal needs exact adoption")
				}
			}
			q.Births[b.ID] = LegacyLaunchProof{Phase: phase, Evidence: r.Reason}
			continue
		}
		if p, ok := q.Writers[b.ID]; ok {
			if b.Conversation != nil && current[*b.Conversation] != b.ID {
				q.Blockers = append(q.Blockers, b.ID+": receipt and writer name different conversations")
				q.Births[b.ID] = LegacyLaunchProof{Phase: "unresolved", Evidence: "receipt and writer differ"}
			} else {
				q.Births[b.ID] = p
			}
			continue
		}
		if child := recovered[b.ID]; child != "" && b.Conversation != nil && current[*b.Conversation] == child {
			q.Births[b.ID] = LegacyLaunchProof{Phase: "historical", Generation: child, Evidence: "original instance has a separately qualified recovery child"}
			continue
		}
		// Earlier releases recorded the public thread of a reattachment, but
		// not which writer epoch it observed. It created no additional writer.
		if r.State == "reattached" {
			q.Births[b.ID] = LegacyLaunchProof{Phase: "historical", Evidence: "historical reattachment has no recorded writer lifetime"}
			continue
		}
		if r.State == "created" && b.Conversation != nil {
			successor := current[*b.Conversation]
			switch q.Writers[successor].Phase {
			case "active":
				q.Births[b.ID] = LegacyLaunchProof{Phase: "historical", Generation: successor, Evidence: "qualified successor holds the recorded conversation"}
				continue
			case "ended", LegacyLaunchStopped:
				if stoppedPredecessor && r.Interface == api.LaunchManaged && b.Conversation.MatchesAccount(b.Provider, b.Account) &&
					r.Target != nil && *r.Target == (api.Target{ConversationID: b.Conversation.Thread}) &&
					r.Open != nil && r.Open.Kind == "managed" && r.Open.Target != nil && *r.Open.Target == *r.Target &&
					!b.NativeAssignment && r.Assignment == nil && r.FirstInputID == "" && r.NativeInput == nil && !r.NativeArchiveRestored {
					q.Births[b.ID] = LegacyLaunchProof{Phase: "historical", Generation: successor,
						Evidence: "qualified successor ended or stopped; original launch receipt is observation-only"}
					continue
				}
			}
		}
		if r.Interface == api.LaunchNative && r.Target != nil && r.Open != nil && r.Open.Kind == "terminal" && r.Open.Generation == b.ID && r.Open.PaneID == r.Target.PaneID && b.Conversation == nil {
			server, e := parseLifetime(r.Target.TmuxID, r.Target.IdentityToken)
			provider := agentruntime.Provider(b.Provider)
			ordinary := r.State == "created" && !b.NativeAssignment && r.Assignment == nil && r.FirstInputID == "" &&
				r.NativeInput == nil && !r.NativeArchiveRestored && b.NativeThread == "" && api.ValidSHA256(b.Account) &&
				(provider == agentruntime.ProviderCodex || provider == agentruntime.ProviderClaude ||
					stoppedPredecessor && provider == agentruntime.ProviderAntigravity)
			if e == nil && stoppedPredecessor && ordinary && legacyServerAbsent(server.PID) {
				q.Births[b.ID] = lostNativeTerminalHistory(*r.Target, provider, b.Account)
				continue
			}
			if e == nil && m.requireManagedLifetime(ctx, server) == nil {
				if _, e = m.tmux.ReadRawPane(ctx, server, r.Target.TmuxID, r.Target.PaneID, b.ID); e == nil {
					q.Births[b.ID] = LegacyLaunchProof{Phase: "active", Binding: api.NewOwnedBinding(*r.Target, b.ID), Evidence: "original server, pane and raw generation"}
					continue
				}
				// An ordinary completed launch proves its birth. The original
				// server can prove that its globally unique pane ID is gone,
				// even after the pane was linked to a different session.
				if ordinary {
					if present, err := m.tmux.PaneExists(ctx, server, r.Target.PaneID); err == nil && !present {
						q.Births[b.ID] = LegacyLaunchProof{Phase: "historical",
							Evidence:      "previous launch created a terminal whose original pane is gone; provider exit unproved",
							nativeHistory: &legacyNativeTerminalHistory{target: *r.Target, provider: provider, account: b.Account}}
						continue
					}
				}
			}
		}
		q.Births[b.ID] = LegacyLaunchProof{Phase: "unresolved", Evidence: "no matching birth, exit or supersession proof"}
		q.Blockers = append(q.Blockers, b.ID+": no matching birth, exit or supersession proof")
	}
	return q, unchanged()
}

func (m *Manager) qualifyLegacyWriter(ctx context.Context, boot string, w agentWriter) LegacyLaunchProof {
	return m.observeLegacyWriter(ctx, boot, w, false)
}

func (m *Manager) observeLegacyWriter(ctx context.Context, boot string, w agentWriter, stoppedPredecessor bool) LegacyLaunchProof {
	unresolved := func(reason string) LegacyLaunchProof { return LegacyLaunchProof{Phase: "unresolved", Evidence: reason} }
	if w.awaitingRecoveryWriter() && strings.EqualFold(boot, w.Boot) {
		live, e := m.detachedWriter(ctx, w, w.LaunchID)
		if e != nil {
			return unresolved("recovery child has no confirmed peer; original journal retained")
		}
		w = live
	}
	if !api.ValidUUID(strings.ToLower(w.Boot)) || w.PID <= 0 || w.Start == "" || w.NotStarted || w.Target == nil {
		return unresolved("writer lacks an exact recorded process and birth")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	observed, err := process.Observe(w.PID)
	sameBoot := strings.EqualFold(w.Boot, boot)
	gone := !sameBoot || errors.Is(err, process.ErrProcessAbsent) || (err == nil && observed.StartIdentity != w.Start)
	if gone {
		if w.Socket != "" {
			a, e := m.readRetirement(w.LaunchID)
			matched := e == nil && a.targets(w)
			if matched {
				state, e := m.retirementObservation(a)
				gen, freed := m.releasedWorkerGeneration(w.Socket)
				if e == nil && state == "retired" && freed == nil && gen == w.LaunchID {
					return LegacyLaunchProof{Phase: "ended", Evidence: "confirmed provider retirement " + a.Receipt.ID + " and released writer " + w.LaunchID}
				}
			}
			if stoppedPredecessor && (matched || errors.Is(e, os.ErrNotExist)) {
				if proof := m.stoppedLegacyWriter(ctx, w); proof.Phase == LegacyLaunchStopped {
					return proof
				}
			}
			if errors.Is(e, os.ErrNotExist) && w.Conversation.Provider == agentruntime.ProviderClaude.String() {
				if native := m.releasedLegacyClaude(ctx, w); native != "" {
					return LegacyLaunchProof{Phase: "ended", Conversation: w.Conversation, NativeThread: native,
						Evidence: "released worker generation and verified Claude conversation outside the live roster"}
				}
			}
		}
		if stoppedPredecessor && w.NativeGeneration != "" {
			if proof := m.lostLegacyNativeWriter(w); proof.Phase == "historical" {
				return proof
			}
		}
		return unresolved("local process ended; provider retirement or released generation unproved")
	}
	if err != nil {
		return unresolved("original process identity unavailable")
	}
	if w.NativeGeneration != "" {
		t := w.Target
		server, e := parseLifetime(t.TmuxID, t.IdentityToken)
		if e != nil || m.requireManagedLifetime(ctx, server) != nil {
			return unresolved("native workspace changed")
		}
		owner, e := m.tmux.ReadRawPane(ctx, server, t.TmuxID, t.PaneID, w.NativeGeneration)
		if e != nil {
			return unresolved("native pane or generation changed")
		}
		fg, agent, env, e := paneWriter(process.PID(owner.ShellPID))
		if e != nil || fg == nil || agent.WorkerSocket != "" || fg.PID != w.PID || fg.StartIdentity != w.Start || agent.Provider.String() != w.Conversation.Provider {
			return unresolved("native writer foreground changed")
		}
		if agent.Provider == agentruntime.ProviderCodex {
			return unresolved("the stock codex terminal does not prove a live writer")
		}
		activeScope := ""
		birth, birthErr := m.readBirth(w.NativeGeneration)
		if birthErr == nil && birth.Settings != nil && birth.Settings.ActiveAntigravity && birth.matchesConversation(w.Conversation) {
			activeScope = w.Conversation.Account
		}
		account, native, e := m.observedNativeVisit(ctx, agent.Provider, env, *fg, t.IdentityToken, t.PaneID, activeScope)
		if e != nil || account != w.Conversation.Account || !api.ValidUUID(w.NativeThread) {
			return unresolved("native writer account or thread unproved")
		}
		app, canonical, e := m.nativeConversationIDs(ctx, w.Conversation, "", true)
		after, afterErr := process.ObserveForeground(process.PID(owner.ShellPID))
		if e != nil || native != w.NativeThread || app != w.Conversation.Thread || canonical != native || afterErr != nil || after != *fg {
			return unresolved("native alias or foreground changed")
		}
		return LegacyLaunchProof{Phase: "active", Conversation: w.Conversation, Socket: w.Socket, Generation: w.LaunchID, Boot: w.Boot, PID: w.PID, Start: w.Start, Binding: api.NewOwnedBinding(*t, w.NativeGeneration), NativeThread: native, Evidence: "exact native process, pane, account and provider thread"}
	}
	if observed.TerminalDevice != 0 || w.Target.ConversationID != w.Conversation.Thread {
		return unresolved("worker is not the recorded detached conversation")
	}
	// A v0.39 worker predates lifecycle-birth. Its journal binds the actual
	// provider/account/native alias, and its peer-bound session handshake
	// returns the live public thread and editor epoch. Bracket both reads
	// with the original launch marker and the exact worker's identity.
	path := m.workerLockPath(w.Socket)
	if _, err := m.releasedWorkerGeneration(w.Socket); !errors.Is(err, syscall.EWOULDBLOCK) {
		return unresolved("worker journal lease not held")
	}
	marker, e := privatefile.Read(path, 37)
	if e != nil || string(marker) != w.LaunchID+"\n" {
		return unresolved("journal generation changed")
	}
	env, e := process.AccountEnvironment(w.PID)
	if e != nil || env["SKID_LAUNCH_ID"] != w.LaunchID || env["SKID_MANAGED_SOCKET"] != w.Socket || env["SKID_MANAGED_PROVIDER"] != w.Conversation.Provider {
		return unresolved("kernel worker launch identity changed")
	}
	provider := agentruntime.Provider(w.Conversation.Provider)
	if provider == agentruntime.ProviderCodex || provider == agentruntime.ProviderClaude {
		account, err := agentruntime.ObservedAccountScope(provider, env)
		if err != nil || account != w.Conversation.Account {
			return unresolved("worker process account differs from its writer claim")
		}
	}
	native, e := m.legacyWorkerNativeThread(w)
	if e != nil {
		return unresolved("worker journal does not bind the selected provider, account and thread")
	}
	live, e := managedworker.BoundSessionHandshake(ctx, w.Socket, w.PID, w.Start)
	if e != nil || live.Protocol != api.ManagedSessionProtocol || live.ExecutionBackend != managedworker.ExecutionBackend || live.Thread != w.Conversation.Thread || !api.ValidUUID(live.Epoch) {
		return unresolved("exact unix peer has no compatible live conversation and epoch")
	}
	after, e := privatefile.Read(path, 37)
	last, aliasErr := m.legacyWorkerNativeThread(w)
	if e != nil || string(after) != string(marker) || aliasErr != nil || last != native {
		return unresolved("writer journal changed during adoption")
	}
	account := api.BoundSubscriber(w.Conversation.Account)
	if provider == agentruntime.ProviderAntigravity {
		birth, err := m.readBirth(w.birthID())
		if err != nil || birth.Settings == nil || !birth.matchesConversation(w.Conversation) {
			return unresolved("agy writer has no verified account requirement")
		}
		profile, ok := m.Profile(agentruntime.ProfileKey(birth.Settings.Profile))
		if !ok || profile.Provider != provider {
			return unresolved("agy writer account enrollment is unavailable")
		}
		if birth.Settings.ActiveAntigravity {
			scope, err := agentruntime.ActiveAntigravityScope(profile)
			if err != nil || scope != w.Conversation.Account {
				return unresolved("agy writer login home changed")
			}
			account = api.BoundOwnerHome(scope)
		} else if agentruntime.ConfiguredAccountScope(profile) != w.Conversation.Account {
			return unresolved("agy writer subscriber requirement is unverified")
		}
	}
	return LegacyLaunchProof{Phase: "active", Conversation: w.Conversation, Socket: w.Socket, Generation: w.LaunchID, Boot: w.Boot, PID: w.PID, Start: w.Start, Binding: api.ManagedBinding{Conversation: w.Conversation.Thread, Account: account, Epoch: live.Epoch}, NativeThread: native, Evidence: "matching boot, pid/start, peer, journal generation, account, thread and epoch"}
}

func legacyServerAbsent(pid string) bool {
	n, err := strconv.Atoi(pid)
	if err != nil {
		return false
	}
	_, err = process.Observe(process.PID(n))
	return errors.Is(err, process.ErrProcessAbsent)
}

func lostNativeTerminalHistory(target api.Target, provider agentruntime.Provider, account string) LegacyLaunchProof {
	return LegacyLaunchProof{Phase: "historical", Evidence: "original terminal server process is gone; selected conversation and provider exit unproved",
		nativeHistory: &legacyNativeTerminalHistory{target: target, provider: provider, account: account, lostServer: true}}
}

func (m *Manager) lostLegacyNativeWriter(w agentWriter) LegacyLaunchProof {
	server, err := parseLifetime(w.Target.TmuxID, w.Target.IdentityToken)
	if err != nil || w.NativeGeneration != w.LaunchID || !legacyServerAbsent(server.PID) || !api.ValidUUID(w.NativeThread) {
		return LegacyLaunchProof{}
	}
	b, err := m.readBirth(w.NativeGeneration)
	if err != nil || !b.matchesConversation(w.Conversation) || b.ResumeThread != w.NativeThread ||
		b.Receipt.Interface != api.LaunchNative || b.Receipt.State != "created" || b.Receipt.Target == nil || *b.Receipt.Target != *w.Target ||
		b.Assignment != nil || b.Receipt.NativeInput != nil || b.Receipt.NativeArchiveRestored || !api.ValidSHA256(b.Account) {
		return LegacyLaunchProof{}
	}
	return lostNativeTerminalHistory(*w.Target, agentruntime.Provider(b.Provider), b.Account)
}

// The predecessor could dispatch Codex without confirming a selected receiver.
// This admits only the original pane, never the recorded conversation as live.
func (m *Manager) retainedLegacyCodexPane(ctx context.Context, boot string, w agentWriter) (api.OwnedBinding, bool) {
	if w.Conversation.Provider != "Codex" || w.NativeGeneration != w.LaunchID || !api.ValidUUID(w.LaunchID) ||
		w.Socket != "" || w.NotStarted || !strings.EqualFold(w.Boot, boot) || w.PID <= 0 || w.Start == "" {
		return api.OwnedBinding{}, false
	}
	birth, err := m.readBirth(w.LaunchID)
	if err != nil || !birth.selectedNativeCodex() || !birth.matchesConversation(w.Conversation) ||
		birth.Settings == nil || birth.Settings.NativeCodexImage != "" || !api.ValidUUID(birth.ResumeThread) ||
		w.NativeThread != "" && w.NativeThread != birth.ResumeThread || birth.Receipt.State != "unknown" && birth.Receipt.State != "created" {
		return api.OwnedBinding{}, false
	}
	target, err := m.rawGenerationTarget(ctx, w.LaunchID)
	if err != nil || target == nil || w.Target != nil && *w.Target != *target ||
		birth.Receipt.Target != nil && *birth.Receipt.Target != *target || birth.Receipt.State == "created" && birth.Receipt.Target == nil {
		return api.OwnedBinding{}, false
	}
	server, err := parseLifetime(target.TmuxID, target.IdentityToken)
	if err != nil || m.requireManagedLifetime(ctx, server) != nil {
		return api.OwnedBinding{}, false
	}
	owner, err := m.tmux.ReadRawPane(ctx, server, target.TmuxID, target.PaneID, w.LaunchID)
	if err != nil || process.PID(owner.ShellPID) != w.PID {
		return api.OwnedBinding{}, false
	}
	fg, agent, env, err := paneWriter(w.PID)
	if err != nil || fg == nil || fg.PID != w.PID || fg.StartIdentity != w.Start || agent.Provider != agentruntime.ProviderCodex || agent.WorkerSocket != "" {
		return api.OwnedBinding{}, false
	}
	account, err := agentruntime.ObservedAccountScope(agent.Provider, env)
	if err != nil || account != w.Conversation.Account || m.codexWriterDigest(ctx, fg.Executable, fg.PID, "") == "" {
		return api.OwnedBinding{}, false
	}
	route, err := privatefile.Read(m.birthPath(w.LaunchID)+".native-route", 64)
	after, afterErr := process.ObserveForeground(w.PID)
	if err != nil || string(route) != fmt.Sprint(w.PID)+"\n" || afterErr != nil || after != *fg {
		return api.OwnedBinding{}, false
	}
	return api.NewOwnedBinding(*target, w.LaunchID), true
}

func (m *Manager) legacyWorkerNativeThread(w agentWriter) (string, error) {
	path := filepath.Join(managedworker.ResultDirectory(filepath.Dir(m.recovery.path)), "managed-"+filepath.Base(w.Socket)+".identity.json")
	data, err := privatefile.Read(path, 1<<20)
	var identity struct{ Environment, Provider, Account, Thread, Native string }
	if err != nil || json.Unmarshal(data, &identity) != nil || identity.Environment != m.recovery.machine.String() || !strings.EqualFold(identity.Provider, w.Conversation.Provider) || identity.Account != w.Conversation.Account || identity.Thread != w.Conversation.Thread || !api.ValidUUID(identity.Native) {
		return "", errWriterUnavailable
	}
	return identity.Native, nil
}

// Detached workers can outlive a replaced writer record. Compare the private
// socket and journal namespaces, including held leases before socket readiness.
// A stale socket pathname alone is not a holder.
func (m *Manager) unownedLegacyJournals(ctx context.Context, known map[string]bool) ([]string, error) {
	state := filepath.Dir(m.recovery.path)
	var blockers []string
	for _, dir := range []string{managedworker.SocketDirectory(state), managedworker.ResultDirectory(state)} {
		files, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range files {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			name := entry.Name()
			journal := dir == managedworker.ResultDirectory(state)
			if journal {
				var ok bool
				name, ok = strings.CutPrefix(name, "managed-")
				if !ok {
					continue
				}
				name, ok = strings.CutSuffix(name, ".lock")
				if !ok {
					continue
				}
			} else if entry.Type()&os.ModeSocket == 0 {
				continue
			}
			socket := filepath.Join(managedworker.SocketDirectory(state), name)
			if known[socket] {
				continue
			}
			if _, err := managedworker.SocketKey(state, socket); err != nil {
				return nil, fmt.Errorf("invalid managed socket key %s", name)
			}
			if journal {
				if _, e := m.releasedWorkerGeneration(socket); e != nil {
					blockers = append(blockers, "unregistered managed journal "+name+": "+e.Error())
				}
				continue
			}
			dialer := net.Dialer{Timeout: 250 * time.Millisecond}
			conn, e := dialer.DialContext(ctx, "unix", socket)
			if e == nil {
				conn.Close()
				blockers = append(blockers, "unregistered live worker socket "+name)
			} else if !errors.Is(e, syscall.ECONNREFUSED) && !errors.Is(e, os.ErrNotExist) {
				blockers = append(blockers, "unregistered worker socket "+name+": "+e.Error())
			}
		}
	}
	return blockers, nil
}
