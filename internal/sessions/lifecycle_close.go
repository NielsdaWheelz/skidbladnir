package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
	"github.com/NielsdaWheelz/skidbladnir/internal/workload"
)

// CloseTarget receives one durable dispatch authorization. It never retries an
// ambiguous interrupt or tmux command. The writer provider comes from the
// instance's indexed claim, because thread ids alone do not identify a writer.
// Explicit close may lose unfinished work. Lossless retirement is separate.
func (m *Manager) CloseTarget(ctx context.Context, key api.OperationKey, t api.LiveTarget, mode, provider string, runAs api.CloseAuthority) api.CloseEffect {
	if !key.Valid() || !t.Valid() {
		return api.CloseEffect{Phase: "refused", Reason: "target_changed"}
	}
	if runAs != api.CloseSelectedLogin {
		return api.CloseEffect{Phase: "refused", Reason: "close_not_authorized"}
	}
	effectID := api.WorkflowID("lifecycle-close", key.String()+"/"+string(t.Address.Instance))
	effectKey := api.OperationKey{Incarnation: key.Incarnation, ID: effectID}
	switch b := t.Binding.(type) {
	case api.OwnedBinding:
		if mode != "terminal" && mode != "interrupt" {
			break
		}
		target, _ := t.BindingTarget()
		server, err := parseLifetime(target.TmuxID, target.IdentityToken)
		if err != nil {
			return api.CloseEffect{Phase: "refused", Reason: "target_changed"}
		}
		raw, err := m.tmux.ResolveRawTerminal(ctx, b.Pane, b.Generation)
		if err != nil || raw == nil {
			return api.CloseEffect{Phase: "refused", Reason: "terminal_unverified"}
		}
		anchor, _ := m.tmux.ReadRawPane(ctx, server, target.TmuxID, b.Pane, b.Generation)
		birth, err := m.readBirth(b.Generation)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return api.CloseEffect{Phase: "refused", Reason: "terminal_unverified", Terminal: "not_sent"}
		}
		root, err := processinfo.Observe(processinfo.PID(raw.ShellPID))
		if err != nil || root.StartIdentity == "" {
			return api.CloseEffect{Phase: "refused", Reason: "terminal_unverified", Terminal: "not_sent"}
		}
		pin := m.nativeClosePin(birth, target, raw.ShellPID, provider)
		pin.Raw = &rawClosePin{Server: raw.InnerServer, PID: root.PID, Start: root.StartIdentity}
		if root.ExecutableBase() == "systemd-run" {
			start, _ := workload.AutomaticStart(ctx, workload.Shell, b.Generation)
			pin.Raw.PendingJob = start.JobID
		}
		if err := m.saveNativeClosePin(effectID, pin); err != nil {
			return api.CloseEffect{Phase: "refused", Reason: "terminal_unverified", Terminal: "not_sent"}
		}
		instance := string(t.Address.Instance)
		armed, err := m.tmux.ArmRawClose(ctx, *raw, effectKey, instance)
		if err != nil || !armed {
			return api.CloseEffect{Phase: "refused", Reason: "close_unarmed", Terminal: "not_sent"}
		}
		interrupt := ""
		if mode == "interrupt" {
			written, err := m.tmux.InterruptRawTerminal(ctx, *raw, effectKey, instance)
			if errors.Is(err, tmux.ErrDispatchUnknown) {
				return api.CloseEffect{Phase: "unresolved", Reason: "interrupt_reply_lost", Interrupt: "unknown", Terminal: "not_sent"}
			}
			if err != nil || !written {
				return api.CloseEffect{Phase: "refused", Reason: "interrupt_refused", Interrupt: "not_sent", Terminal: "not_sent"}
			}
			interrupt = "written"
		}
		killed, err := m.tmux.CloseRawTerminal(ctx, *raw, effectKey, instance, interrupt != "")
		if errors.Is(err, tmux.ErrDispatchUnknown) {
			return api.CloseEffect{Phase: "unresolved", Reason: "terminal_reply_lost", Interrupt: interrupt, Terminal: "unknown"}
		}
		if err != nil || !killed {
			if interrupt != "" {
				return api.CloseEffect{Phase: "unresolved", Reason: "terminal_changed_after_interrupt", Interrupt: interrupt, Terminal: "not_sent"}
			}
			return api.CloseEffect{Phase: "refused", Reason: "terminal_changed", Terminal: "not_sent"}
		}
		if !m.waitRawExit(ctx, b) {
			return api.CloseEffect{Phase: "unresolved", Reason: "raw_exit_unconfirmed", Interrupt: interrupt, Terminal: "unknown"}
		}
		if anchor != nil && anchor.InnerServer == raw.InnerServer && anchor.InnerSession == raw.InnerSession &&
			anchor.InnerPane == raw.InnerPane && anchor.ShellPID == raw.ShellPID {
			_, _ = m.tmux.CleanupRawAnchor(ctx, server, target.TmuxID, *anchor, effectKey)
		}
		return m.ownedCloseEffect(ctx, effectID, b.Generation, pin, interrupt, ownedRawExitProof(b, raw.InnerServer))
	case api.ImportedBinding:
		bound, err := m.importedClose(ctx, t, mode)
		if err != nil {
			reason := "terminal_changed"
			if errors.Is(err, tmux.ErrAttachmentCapabilityMissing) {
				reason = "imported_close_guard_unavailable"
			}
			return api.CloseEffect{Phase: "refused", Reason: reason, Terminal: "not_sent"}
		}
		target, _ := t.BindingTarget()
		rootPID, _, _ := strings.Cut(b.Birth, ".")
		pid, _ := strconv.Atoi(rootPID)
		pin := m.nativeClosePin(agentBirth{}, target, pid, provider)
		if err := m.saveNativeClosePin(effectID, pin); err != nil {
			return api.CloseEffect{Phase: "refused", Reason: "terminal_unverified", Terminal: "not_sent"}
		}
		interrupt, terminal := m.tmux.CloseImportedSession(ctx, bound, effectKey, string(t.Address.Instance))
		outcome := api.CloseEffect{Phase: "unresolved", Interrupt: interrupt, Terminal: terminal}
		switch {
		case terminal == "closed":
			return nativeCloseEffect(ctx, pin, interrupt, "tmux_session_closed/"+b.Session+"/"+b.Pane+"/"+b.Birth)
		case terminal == "unknown":
			outcome.Reason = "terminal_reply_lost"
		case interrupt == "unknown":
			outcome.Reason = "interrupt_reply_lost"
		case interrupt == "written":
			outcome.Reason = "terminal_changed_after_interrupt"
			if proof, err := m.ObserveNativeExit(ctx, b); err == nil && proof != "" {
				outcome.Terminal, outcome.ExitProof = "observed_ended", proof
			}
		default:
			outcome.Phase, outcome.Reason = "refused", "terminal_changed"
		}
		return outcome
	case api.ManagedBinding:
		if mode != "managed" {
			break
		}
		w, ok := m.selectedCloseWriter(b, provider)
		if !ok {
			return api.CloseEffect{Phase: "refused", Reason: "writer_changed"}
		}
		return m.selectedWorkerClose(ctx, w, b, effectID, false)
	}
	return api.CloseEffect{Phase: "refused", Reason: "mode_changed"}
}

// ObserveCloseTarget reads effect-owner evidence only. A missing native marker,
// socket or process cannot complete a close. It never sends input or a stop.
func (m *Manager) ObserveCloseTarget(ctx context.Context, key api.OperationKey, t api.LiveTarget, mode, provider string) (api.CloseEffect, bool) {
	effectID := api.WorkflowID("lifecycle-close", key.String()+"/"+string(t.Address.Instance))
	switch b := t.Binding.(type) {
	case api.OwnedBinding:
		raw, err := m.tmux.ResolveRawTerminal(ctx, b.Pane, b.Generation)
		if err != nil {
			return api.CloseEffect{}, false
		}
		pin := m.readNativeClosePin(effectID)
		var server tmux.ServerIdentity
		if pin.Raw != nil {
			server = pin.Raw.Server
		} else if raw != nil {
			server = raw.InnerServer
		}
		if server == (tmux.ServerIdentity{}) {
			return api.CloseEffect{}, false
		}
		instance := string(t.Address.Instance)
		marker, markerErr := m.tmux.ObserveRawClose(ctx, server, effectID, instance)
		if markerErr != nil {
			marker = ""
		}
		if raw != nil && raw.InnerServer == server && markerErr == nil && (marker == "" || marker == "revoked") &&
			m.tmux.RevokeUnarmedRawClose(ctx, server, effectID, instance) {
			return api.CloseEffect{Phase: "refused", Reason: "close_revoked_before_effect", Terminal: "not_sent"}, true
		}
		if raw != nil {
			return api.CloseEffect{}, false
		}
		proof := ownedRawExitProof(b, server)
		if marker == b.Generation {
			return m.ownedCloseEffect(ctx, effectID, b.Generation, pin, closeInterrupt(mode), proof), true
		}
		// A missing socket or an armed marker says nothing about whether the
		// original private shell is still running. Its kernel birth can prove
		// an exit, but not which effect caused it.
		if pin.Raw == nil || !processBirthExited(pin.Raw.PID, pin.Raw.Start) {
			return api.CloseEffect{}, false
		}
		proof += "/" + strconv.Itoa(int(pin.Raw.PID)) + "/" + string(pin.Raw.Start)
		e := api.CloseEffect{Phase: "unresolved", Reason: "close_attribution_unknown", Terminal: "observed_ended", ExitProof: proof}
		if marker == "interrupted" {
			e.Interrupt = "written"
		} else if mode == "interrupt" {
			e.Interrupt = "unknown"
		}
		return e, true
	case api.ImportedBinding:
		native, ok := t.BindingTarget()
		if !ok {
			return api.CloseEffect{}, false
		}
		server, err := parseLifetime(native.TmuxID, native.IdentityToken)
		if err != nil {
			return api.CloseEffect{}, false
		}
		instance := string(t.Address.Instance)
		value, _ := m.tmux.ReadCloseMarker(ctx, server, effectID, instance)
		switch value {
		case "closed":
			return nativeCloseEffect(ctx, m.readNativeClosePin(effectID), closeInterrupt(mode), "tmux_session_closed/"+b.Session+"/"+b.Pane+"/"+b.Birth), true
		case "", "revoked":
			if m.tmux.RevokeUnarmedClose(ctx, server, effectID, instance) {
				return api.CloseEffect{Phase: "refused", Reason: "close_revoked_before_effect", Terminal: "not_sent"}, true
			}
		}
		if proof, err := m.ObserveNativeExit(ctx, b); err == nil && proof != "" {
			e := api.CloseEffect{Phase: "unresolved", Reason: "close_attribution_unknown", Terminal: "observed_ended", ExitProof: proof}
			if value == "interrupted" {
				e.Interrupt = "written"
			} else if mode == "interrupt" {
				e.Interrupt = "unknown"
			}
			return e, true
		}
		if value == "interrupted" {
			return api.CloseEffect{Phase: "unresolved", Reason: "terminal_reply_lost", Interrupt: "written", Terminal: "unknown"}, true
		}
	case api.ManagedBinding:
		w, ok := m.selectedCloseWriter(b, provider)
		if ok {
			return m.selectedWorkerClose(ctx, w, b, effectID, true), true
		}
	}
	return api.CloseEffect{}, false
}

func (m *Manager) selectedCloseWriter(b api.ManagedBinding, provider string) (agentWriter, bool) {
	provider = registeredProvider(provider)
	w, err := m.readWriter(api.AgentConversation{Provider: provider, Account: b.Account.Scope(), Thread: b.Conversation})
	return w, provider != "" && err == nil && w.Target != nil && w.Target.ConversationID == b.Conversation &&
		w.PID > 0 && w.Start != "" && w.Socket != ""
}

func (m *Manager) selectedWorkerClose(ctx context.Context, w agentWriter, b api.ManagedBinding, id string, observe bool) api.CloseEffect {
	unresolved := api.CloseEffect{Phase: "unresolved", Reason: "writer_exit_unconfirmed", Writer: "unknown"}
	path := filepath.Join(managedworker.ResultDirectory(filepath.Dir(m.recovery.path)), "managed-"+filepath.Base(w.Socket)+".close-"+id+".json")
	read := func() (managedworker.CloseReceipt, error) {
		var receipt managedworker.CloseReceipt
		data, err := privatefile.Read(path, 4096)
		if err == nil {
			err = strictjson.Decode(data, &receipt)
		}
		return receipt, err
	}
	receipt, err := read()
	pending := false
	if errors.Is(err, os.ErrNotExist) {
		request := func(ctx context.Context, op string) (managedworker.Response, error) {
			return managedworker.CallWriter(ctx, w.Socket, w.PID, w.Start, managedworker.Request{
				Op: op, SessionProtocol: api.ManagedSessionProtocol, ID: id, Thread: b.Conversation, Epoch: b.Epoch,
			})
		}
		var event managedworker.Response
		var callErr error
		if observe {
			event, callErr = request(ctx, "session-close-observe")
		} else {
			// Reserve part of the dispatch wait for a same-key observation.
			// Neither socket timeout ends the work already accepted by the worker.
			wait, cancel := context.WithTimeout(ctx, 4*time.Second)
			event, callErr = request(wait, "session-close-selected")
			timedOut := errors.Is(wait.Err(), context.DeadlineExceeded)
			cancel()
			if callErr == nil && event.State == "refused" && event.Reason == "target_changed" {
				return api.CloseEffect{Phase: "refused", Reason: "writer_changed"}
			}
			if timedOut && ctx.Err() == nil {
				event, callErr = request(ctx, "session-close-observe")
			}
		}
		pending = callErr == nil && event.State == string(managedworker.ClosePending) &&
			event.ID == id && event.Thread == b.Conversation && event.Epoch == b.Epoch
		receipt, err = read()
	}
	if pending && errors.Is(err, os.ErrNotExist) {
		return api.CloseEffect{Phase: api.EffectPending}
	}
	if err != nil || receipt.ID != id || receipt.Thread != b.Conversation || receipt.Epoch != b.Epoch {
		return unresolved
	}
	switch receipt.State {
	case managedworker.CloseRefused:
		if receipt.Reason != "" {
			return api.CloseEffect{Phase: "refused", Reason: receipt.Reason}
		}
	case managedworker.CloseClosed:
		wait, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
		defer cancel()
		if m.waitForWriterExit(wait, w, w.Boot) {
			return api.CloseEffect{Phase: "closed", Writer: "provider_released", ExitProof: id + "/" + w.LaunchID + "/" + b.Epoch}
		}
	}
	return unresolved
}

func (m *Manager) waitRawExit(ctx context.Context, b api.OwnedBinding) bool {
	deadline, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	for {
		raw, err := m.tmux.ResolveRawTerminal(deadline, b.Pane, b.Generation)
		if err != nil {
			return false
		}
		if raw == nil {
			return true
		}
		select {
		case <-deadline.Done():
			return false
		case <-time.After(5 * time.Millisecond):
		}
	}
}

type nativeClosePin struct {
	Provider bool
	PID      processinfo.PID
	Start    processinfo.StartIdentity
	Raw      *rawClosePin `json:"raw,omitempty"`
}

type rawClosePin struct {
	PendingJob uint32 `json:"pendingJob,omitempty"`
	Server     tmux.ServerIdentity
	PID        processinfo.PID
	Start      processinfo.StartIdentity
}

func ownedRawExitProof(b api.OwnedBinding, server tmux.ServerIdentity) string {
	return "raw_terminal_exited/" + server.PID + "/" + server.StartTime + "/" + server.Epoch + "/" + b.Generation
}

// The terminal guard authorizes the effect. This pin can only improve what
// we report afterward. An opaque or replaced foreground proves no exit.
func (m *Manager) nativeClosePin(birth agentBirth, target api.Target, root int, provider string) nativeClosePin {
	pin := nativeClosePin{Provider: true}
	foreground, err := processinfo.ObserveForeground(processinfo.PID(root))
	if err != nil {
		return pin
	}
	a, isAgent := agentruntime.Classify(foreground)
	if birth.FirstInputRoot != nil || birth.Conversation != nil {
		if birth.Receipt.Target == nil || *birth.Receipt.Target != target {
			return pin
		}
		if first := birth.FirstInputRoot; first != nil &&
			(first.PID != foreground.PID || first.Start != foreground.StartIdentity) {
			return pin
		}
		if birth.Conversation != nil {
			w, err := m.readWriter(*birth.Conversation)
			if err != nil || w.NativeGeneration != birth.Receipt.LaunchID || w.Target == nil || *w.Target != target ||
				w.PID != foreground.PID || w.Start != foreground.StartIdentity {
				return pin
			}
		}
		if !isAgent || a.Provider.String() != birth.Provider {
			return pin
		}
	}
	if !isAgent && provider == "" && birth.Provider == "" {
		if processinfo.InteractiveRootShell(processinfo.PID(root), foreground, m.settings.Load().shellPath) {
			return nativeClosePin{}
		}
		// A retained alternate shell can settle only after this exact idle root exits.
		if (foreground.ExecutableBase() == "bash" || foreground.ExecutableBase() == "zsh") &&
			target.Root == strconv.Itoa(root)+"."+string(foreground.StartIdentity) &&
			processinfo.InteractiveRootShell(processinfo.PID(root), foreground, foreground.Executable) {
			return nativeClosePin{PID: foreground.PID, Start: foreground.StartIdentity}
		}
	}
	if isAgent && provider != "" && a.Provider.String() != registeredProvider(provider) {
		return pin
	}
	if isAgent && a.Provider == agentruntime.ProviderCodex {
		// The tmux marker proves closure of this terminal. Exiting stock
		// Codex does not prove which conversation released its writer, if any.
		return nativeClosePin{}
	}
	if isAgent && foreground.PID == processinfo.PID(root) {
		pin.PID, pin.Start = foreground.PID, foreground.StartIdentity
	}
	return pin
}

func (m *Manager) nativeClosePinPath(id string) string {
	return filepath.Join(managedworker.ResultDirectory(filepath.Dir(m.recovery.path)), "native-close-"+id+".json")
}

func (m *Manager) saveNativeClosePin(id string, pin nativeClosePin) error {
	data, err := json.Marshal(pin)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(m.nativeClosePinPath(id), data)
}

func (m *Manager) readNativeClosePin(id string) nativeClosePin {
	var pin nativeClosePin
	data, err := privatefile.Read(m.nativeClosePinPath(id), 4096)
	if err != nil || strictjson.Decode(data, &pin) != nil {
		return nativeClosePin{Provider: true}
	}
	return pin
}

// If this exact activation is still queued after its launcher exited, the
// terminal could never have run the payload. A slot opening during close
// falls back to ordinary provider exit evidence.
func (m *Manager) ownedCloseEffect(ctx context.Context, effectID, generation string, pin nativeClosePin, interrupt, proof string) api.CloseEffect {
	raw := pin.Raw
	if raw != nil && raw.PendingJob != 0 && processBirthExited(raw.PID, raw.Start) {
		start, err := workload.AutomaticStart(ctx, workload.Shell, generation)
		if err == nil && start.JobID == raw.PendingJob {
			closed := nativeClosePin{PID: raw.PID, Start: raw.Start, Raw: &rawClosePin{Server: raw.Server, PID: raw.PID, Start: raw.Start}}
			if m.saveNativeClosePin(effectID, closed) == nil {
				pin = closed
			}
		}
	}
	return nativeCloseEffect(ctx, pin, interrupt, proof)
}

func nativeCloseEffect(ctx context.Context, pin nativeClosePin, interrupt, proof string) api.CloseEffect {
	closed := api.CloseEffect{Phase: "closed", Interrupt: interrupt, Terminal: "closed", ExitProof: proof}
	if !pin.Provider && pin.PID == 0 && pin.Start == "" {
		return closed
	}
	partial := api.CloseEffect{Phase: "unresolved", Reason: "conversation_exit_unconfirmed", Interrupt: interrupt, Terminal: "outer_closed", ExitProof: proof}
	if !pin.Provider {
		partial.Reason = "shell_exit_unconfirmed"
	}
	if pin.PID > 0 && pin.Start != "" {
		wait, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			if processBirthExited(pin.PID, pin.Start) {
				closed.ExitProof += "/" + strconv.Itoa(int(pin.PID)) + "/" + string(pin.Start)
				if pin.Provider {
					closed.Writer = "provider_released"
				}
				return closed
			}
			select {
			case <-wait.Done():
				return partial
			case <-tick.C:
			}
		}
	}
	return partial
}

func processBirthExited(pid processinfo.PID, start processinfo.StartIdentity) bool {
	if pid <= 0 || start == "" {
		return false
	}
	live, err := processinfo.Observe(pid)
	return errors.Is(err, processinfo.ErrProcessAbsent) || err == nil && live.StartIdentity != start
}

func (m *Manager) importedClose(ctx context.Context, t api.LiveTarget, mode string) (tmux.ImportedCloseTarget, error) {
	native, ok := t.BindingTarget()
	if !ok || native.Root == "" || mode != "terminal" && mode != "interrupt" {
		return tmux.ImportedCloseTarget{}, tmux.ErrTargetChanged
	}
	server, err := parseLifetime(native.TmuxID, native.IdentityToken)
	if err != nil {
		return tmux.ImportedCloseTarget{}, err
	}
	if err := m.requireManagedLifetime(ctx, server); err != nil {
		return tmux.ImportedCloseTarget{}, err
	}
	pidText, _, _ := strings.Cut(native.Root, ".")
	pid, err := strconv.Atoi(pidText)
	if err != nil {
		return tmux.ImportedCloseTarget{}, err
	}
	return m.tmux.ResolveImportedClose(ctx, tmux.PaneTarget{Server: server, SessionID: native.TmuxID, PaneID: native.PaneID, Root: native.Root, ProcessID: pid}, mode == "interrupt")
}

func closeInterrupt(mode string) string {
	if mode == "interrupt" {
		return "written"
	}
	return ""
}
