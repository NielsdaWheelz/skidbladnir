package sessions

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// CloseTarget receives one durable dispatch authorization. It never retries an
// ambiguous interrupt or tmux command. The writer provider comes from the
// instance's indexed claim, because thread ids alone do not identify a writer.
// Interactive retirement requires the explicit owner intent in the close operation.
func (m *Manager) CloseTarget(ctx context.Context, key api.OperationKey, t api.LiveTarget, mode, provider string, runAs api.CloseAuthority) api.CloseEffect {
	if !key.Valid() || !t.Valid() {
		return api.CloseEffect{Phase: "refused", Reason: "target_changed"}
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
		if err := m.requireManagedLifetime(ctx, server); err != nil {
			return api.CloseEffect{Phase: "refused", Reason: "server_changed"}
		}
		owner, err := m.tmux.ReadRawPane(ctx, server, target.TmuxID, b.Pane, b.Generation)
		if err != nil {
			return api.CloseEffect{Phase: "refused", Reason: "terminal_unverified"}
		}
		birth, err := m.readBirth(b.Generation)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return api.CloseEffect{Phase: "refused", Reason: "terminal_unverified", Terminal: "not_sent"}
		}
		if birth.Receipt.FirstInputID != "" {
			if birth.FirstInputRoot == nil || birth.Receipt.Target == nil || *birth.Receipt.Target != target {
				return api.CloseEffect{Phase: "refused", Reason: "target_changed", Terminal: "not_sent"}
			}
			// This birth owns a native writer. A pane exit cannot prove stock saved it.
			return api.CloseEffect{Phase: "refused", Reason: "native_drain_unverified", Terminal: "not_sent"}
		}
		armed, err := m.tmux.ArmOwnedClose(ctx, server, target.TmuxID, b.Pane, b.Generation, owner.OuterPID, effectKey, string(t.Address.Instance))
		if err != nil || !armed {
			return api.CloseEffect{Phase: "refused", Reason: "close_unarmed", Terminal: "not_sent"}
		}
		interrupt := ""
		if mode == "interrupt" {
			if err := m.tmux.InterruptLifecycleShell(ctx, *owner, key.Incarnation); err != nil {
				if errors.Is(err, tmux.ErrWriteUnknown) {
					return api.CloseEffect{Phase: "unresolved", Reason: "interrupt_reply_lost", Interrupt: "unknown", Terminal: "not_sent"}
				}
				return api.CloseEffect{Phase: "refused", Reason: "interrupt_refused", Interrupt: "not_sent", Terminal: "not_sent"}
			}
			interrupt = "written"
		}
		killed, err := m.tmux.CloseOwnedSession(ctx, server, target.TmuxID, b.Pane, b.Generation, owner.OuterPID, effectKey, string(t.Address.Instance))
		if errors.Is(err, tmux.ErrDispatchUnknown) {
			return api.CloseEffect{Phase: "unresolved", Reason: "terminal_reply_lost", Interrupt: interrupt, Terminal: "unknown"}
		}
		if err != nil || !killed {
			if interrupt != "" {
				return api.CloseEffect{Phase: "unresolved", Reason: "terminal_changed_after_interrupt", Interrupt: interrupt, Terminal: "not_sent"}
			}
			return api.CloseEffect{Phase: "refused", Reason: "terminal_changed", Terminal: "not_sent"}
		}
		if !m.waitRawExit(ctx, b.Generation) {
			return api.CloseEffect{Phase: "unresolved", Reason: "raw_exit_unconfirmed", Interrupt: interrupt, Terminal: "outer_closed"}
		}
		return api.CloseEffect{Phase: "closed", Interrupt: interrupt, Terminal: "closed", ExitProof: server.SessionToken(target.TmuxID) + "/" + b.Pane + "/" + b.Generation}
	case api.ImportedBinding:
		bound, err := m.importedClose(ctx, t, mode)
		if err != nil {
			reason := "terminal_changed"
			if errors.Is(err, tmux.ErrAttachmentCapabilityMissing) {
				reason = "imported_close_guard_unavailable"
			}
			return api.CloseEffect{Phase: "refused", Reason: reason, Terminal: "not_sent"}
		}
		interrupt, terminal := m.tmux.CloseImportedSession(ctx, bound, effectKey, string(t.Address.Instance))
		outcome := api.CloseEffect{Phase: "unresolved", Interrupt: interrupt, Terminal: terminal}
		switch {
		case terminal == "closed":
			return importedCloseEvidence(b, mode)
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
		provider = registeredProvider(provider)
		if provider == "" {
			return api.CloseEffect{Phase: "refused", Reason: "writer_unverified"}
		}
		conversation := api.AgentConversation{Provider: provider, Account: b.Account.Scope(), Thread: b.Conversation}
		w, err := m.readWriter(conversation)
		if err != nil || w.Target == nil || w.Target.ConversationID != b.Conversation {
			return api.CloseEffect{Phase: "refused", Reason: "writer_changed"}
		}
		w, err = m.detachedWriter(ctx, w, w.LaunchID)
		if err != nil {
			return api.CloseEffect{Phase: "refused", Reason: "writer_unverified"}
		}
		interactive := provider == agentruntime.ProviderAntigravity.String() && runAs == api.CloseSelectedLogin
		st, err := managedworker.CallWriter(ctx, w.Socket, w.PID, w.Start, managedworker.Request{Op: "session-retire-status", Interactive: interactive})
		if err != nil || st.Thread != b.Conversation || st.Epoch != b.Epoch {
			return api.CloseEffect{Phase: "refused", Reason: "writer_changed"}
		}
		if st.State == "blocked" {
			switch st.Reason {
			case "account_unverified", "native_drain_unverified", "draining", "work_pending", "unsettled_input", "result_pending", "unacknowledged_result":
				return api.CloseEffect{Phase: "refused", Reason: st.Reason}
			}
		}
		if st.State != "ready" {
			return api.CloseEffect{Phase: "refused", Reason: "writer_unverified"}
		}
		// The provider journals this id before its effect. Reuse the exit
		// verifier, including the native receipt plus the exact worker's death.
		attempt := retirementAttempt{Writer: w, Receipt: retirementReceipt{ID: effectID, Thread: b.Conversation, Epoch: b.Epoch, State: "pending"}}
		err = m.applyRetirement(ctx, attempt, interactive, func(retirementAttempt) error { return nil })
		switch {
		case errors.Is(err, errRetireRefused):
			return api.CloseEffect{Phase: "refused", Reason: "provider_refused", Writer: "retirement_refused"}
		case err != nil:
			return api.CloseEffect{Phase: "unresolved", Reason: "writer_exit_unconfirmed", Writer: "unknown"}
		}
		return api.CloseEffect{Phase: "closed", Writer: "retired_and_exited", ExitProof: effectID + "/" + w.Boot + "/" + strconv.Itoa(int(w.PID)) + "/" + string(w.Start)}
	}
	return api.CloseEffect{Phase: "refused", Reason: "mode_changed"}
}

// ObserveCloseTarget reads effect-owner evidence only. A missing native marker,
// socket or process cannot complete a close. It never sends input or a stop.
func (m *Manager) ObserveCloseTarget(ctx context.Context, key api.OperationKey, t api.LiveTarget, mode, provider string) (api.CloseEffect, bool) {
	effectID := api.WorkflowID("lifecycle-close", key.String()+"/"+string(t.Address.Instance))
	switch b := t.Binding.(type) {
	case api.OwnedBinding:
		target, ok := t.BindingTarget()
		if !ok {
			return api.CloseEffect{}, false
		}
		server, err := parseLifetime(target.TmuxID, target.IdentityToken)
		if err != nil {
			return api.CloseEffect{}, false
		}
		applied := m.tmux.ObserveOwnedClose(ctx, server, b.Generation, effectID, string(t.Address.Instance))
		if !applied && m.tmux.RevokeUnarmedClose(ctx, server, effectID, string(t.Address.Instance)) {
			return api.CloseEffect{Phase: "refused", Reason: "close_revoked_before_effect", Terminal: "not_sent"}, true
		}
		present, rawErr := m.tmux.RawGenerationPresent(ctx, b.Generation)
		if rawErr != nil || present {
			return api.CloseEffect{}, false
		}
		if !applied {
			pid, err := strconv.Atoi(server.PID)
			if err != nil {
				return api.CloseEffect{}, false
			}
			if _, err := processinfo.Observe(processinfo.PID(pid)); !errors.Is(err, processinfo.ErrProcessAbsent) {
				return api.CloseEffect{}, false
			}
			e := api.CloseEffect{Phase: "unresolved", Reason: "close_attribution_unknown", Terminal: "observed_ended", ExitProof: "server_exited/" + b.Session + "/" + b.Generation}
			if mode == "interrupt" {
				e.Interrupt = "unknown"
			}
			return e, true
		}
		e := api.CloseEffect{Phase: "closed", Terminal: "closed", ExitProof: b.Session + "/" + b.Pane + "/" + b.Generation}
		if mode == "interrupt" {
			e.Interrupt = "written"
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
			return importedCloseEvidence(b, mode), true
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
		provider = registeredProvider(provider)
		if provider == "" {
			return api.CloseEffect{}, false
		}
		w, err := m.readWriter(api.AgentConversation{Provider: provider, Account: b.Account.Scope(), Thread: b.Conversation})
		if err != nil || w.PID <= 0 || w.Start == "" {
			return api.CloseEffect{}, false
		}
		a := retirementAttempt{Writer: w, Receipt: retirementReceipt{ID: effectID, Thread: b.Conversation, Epoch: b.Epoch, State: "pending"}}
		state, err := m.retirementObservation(a)
		if err != nil {
			return api.CloseEffect{}, false
		}
		switch state {
		case "blocked":
			return api.CloseEffect{Phase: "refused", Reason: "provider_refused", Writer: "retirement_refused"}, true
		case "retired":
			if !m.previousWriterExited(w, w.Boot) {
				return api.CloseEffect{Phase: "unresolved", Reason: "writer_exit_unconfirmed", Writer: "retired_exit_unconfirmed"}, true
			}
			return api.CloseEffect{Phase: "closed", Writer: "retired_and_exited", ExitProof: effectID + "/" + w.Boot + "/" + strconv.Itoa(int(w.PID)) + "/" + string(w.Start)}, true
		}
	}
	return api.CloseEffect{}, false
}

func (m *Manager) waitRawExit(ctx context.Context, generation string) bool {
	deadline, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	for {
		present, err := m.tmux.RawGenerationPresent(deadline, generation)
		if err != nil {
			return false
		}
		if !present {
			return true
		}
		select {
		case <-deadline.Done():
			return false
		case <-time.After(5 * time.Millisecond):
		}
	}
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

func (m *Manager) CanCloseImported(ctx context.Context, t api.LiveTarget, mode string) bool {
	bound, err := m.importedClose(ctx, t, mode)
	return err == nil && m.tmux.CheckImportedClose(ctx, bound)
}

// The terminal is the registered surface. The synchronous kill proves exit of
// that exact session and pane. Descendant jobs can survive losing their pty.
func importedCloseEvidence(b api.ImportedBinding, mode string) api.CloseEffect {
	e := api.CloseEffect{Phase: "closed", Terminal: "closed", ExitProof: "tmux_session_closed/" + b.Session + "/" + b.Pane + "/" + b.Birth}
	if mode == "interrupt" {
		e.Interrupt = "written"
	}
	return e
}
