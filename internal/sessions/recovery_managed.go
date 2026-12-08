package sessions

import (
	"context"
	"errors"
	"reflect"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

// A managed binding names the editor epoch. Its live peer and journal prove
// which kernel birth and generation lock belong to that epoch.
type ManagedRecoveryWriter struct {
	Binding      api.ManagedBinding
	Conversation api.AgentConversation
	NativeThread string
	Generation   string
	Boot         string
	PID          process.PID
	Start        process.StartIdentity
}

type ManagedRecoveryExit struct {
	Writer ManagedRecoveryWriter
	Reason string // boot_changed or worker_generation_released
}

type ManagedRecoveryObservation struct {
	Live           *ManagedRecoveryWriter
	Exited         *ManagedRecoveryExit
	SettingsLaunch string
	Settings       *RecoveryLaunchSettings
	Reason         string
}

// The caller supplies its admitted binding and exact writer claim. Only a
// previous positive epoch-to-generation proof can establish exit when the peer
// is gone. This read takes no action on the worker or the lifecycle claim.
func (m *Manager) ObserveManagedRecovery(ctx context.Context, binding api.ManagedBinding, claim api.AgentConversation, native string, prior *ManagedRecoveryWriter) (out ManagedRecoveryObservation, err error) {
	claim.Provider = registeredProvider(claim.Provider)
	if claim.Provider == "" || !api.ValidSHA256(claim.Account) || !api.ValidUUID(claim.Thread) || !api.ValidUUID(native) ||
		claim.Thread != binding.Conversation || claim.Account != binding.Account.Scope() || !api.ValidUUID(binding.Epoch) {
		out.Reason = "managed_claim_unverified"
		return out, nil
	}
	w, err := m.readWriter(claim)
	if err != nil {
		out.Reason = "managed_writer_unavailable"
		return out, err
	}
	if w.NativeGeneration != "" || w.Socket == "" || w.NotStarted || !api.ValidUUID(strings.ToLower(w.Boot)) ||
		w.PID <= 0 || w.Start == "" || w.Target == nil || w.Target.ConversationID != claim.Thread {
		out.Reason = "managed_birth_unverified"
		return out, nil
	}
	boot, err := process.BootIdentity()
	if err != nil {
		return out, err
	}
	writer := ManagedRecoveryWriter{Binding: binding, Conversation: claim, NativeThread: native,
		Generation: w.LaunchID, Boot: w.Boot, PID: w.PID, Start: w.Start}
	if prior != nil && *prior != writer {
		out.Reason = "managed_writer_changed"
		return out, nil
	}
	ob, observeErr := process.Observe(w.PID)
	rebooted := !strings.EqualFold(boot, w.Boot)
	gone := rebooted || errors.Is(observeErr, process.ErrProcessAbsent) || observeErr == nil && ob.StartIdentity != w.Start
	switch {
	case gone:
		if prior == nil {
			out.Reason = "prior_epoch_unverified"
			return out, nil
		}
		reason := "boot_changed"
		if !rebooted {
			generation, err := m.releasedWorkerGeneration(w.Socket)
			if err != nil || generation != writer.Generation {
				out.Reason = "worker_generation_release_unverified"
				return out, nil
			}
			reason = "worker_generation_released"
		}
		out.Exited = &ManagedRecoveryExit{Writer: writer, Reason: reason}
	case observeErr != nil:
		out.Reason = "managed_process_unavailable"
		return out, observeErr
	default:
		proof := m.qualifyLegacyWriter(ctx, boot, w)
		if proof.Phase != "active" || proof.Binding != binding || proof.Conversation != claim || proof.NativeThread != native ||
			proof.Generation != writer.Generation || proof.PID != writer.PID || proof.Start != writer.Start {
			out.Reason = "managed_peer_or_alias_unverified"
			return out, ctx.Err()
		}
		out.Live = &writer
	}
	birth, err := m.readBirth(w.birthID())
	if err == nil && birth.Receipt.Interface == api.LaunchManaged {
		settings, e := birth.exactSettings(claim, "")
		if e == nil {
			profile, enrolled := m.Profile(agentruntime.ProfileKey(settings.Profile))
			scope := agentruntime.AccountScope
			if settings.ActiveAntigravity {
				scope = agentruntime.ActiveAntigravityScope
			}
			if account, err := scope(profile); enrolled && err == nil && profile.Provider.String() == claim.Provider && account == claim.Account {
				route := launchRouteDigest(api.LaunchManaged, profile, account, "")
				if settings.RouteDigest == route {
					copy := *settings
					copy.RecoveryRouteDigest = route
					out.SettingsLaunch, out.Settings = w.birthID(), &copy
				}
			}
		}
	}
	if out.Settings == nil {
		out.Reason = "original_launch_settings_unverified"
	}
	last, e := m.readWriter(claim)
	if e != nil || !reflect.DeepEqual(w, last) {
		return ManagedRecoveryObservation{Reason: "managed_writer_changed"}, e
	}
	if e := ctx.Err(); e != nil {
		return ManagedRecoveryObservation{}, e
	}
	return out, nil
}
