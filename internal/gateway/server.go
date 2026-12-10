package gateway

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/quota"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

const (
	readHeaderTimeout = 5 * time.Second
	idleTimeout       = 60 * time.Second
	shutdownTimeout   = 9 * time.Second
)

func Serve(ctx context.Context, listener net.Listener, gateway *Gateway) (result error) {
	defer func() {
		// justify-ignore-error: HTTP shutdown already closes the owned listener;
		// net.ErrClosed confirms that release, while other close failures remain.
		if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			result = errors.Join(result, fmt.Errorf("close gateway listener: %w", err))
		}
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := gateway.sessions.DisableLegacyRawDetachHook(ctx); err != nil {
		return fmt.Errorf("retire private tmux detach hook: %w", err)
	}
	stopRecovery, err := gateway.sessions.StartRecovery(ctx, func(change sessions.RecoveryChange) {
		attrs := []any{"skidbladnir.recovery.at", change.At.UTC().Format(time.RFC3339Nano), "skidbladnir.recovery.state", string(change.Recovery.State)}
		if savedAt := change.Recovery.SavedAt; savedAt != nil {
			attrs = append(attrs, "skidbladnir.recovery.saved_at", savedAt.UTC().Format(time.RFC3339Nano))
		}
		if failure := change.Recovery.Failure; failure != nil {
			attrs = append(attrs, "skidbladnir.recovery.failure_at", failure.At.UTC().Format(time.RFC3339Nano), "skidbladnir.recovery.phase", string(failure.Phase), "skidbladnir.recovery.cause", string(failure.Cause))
		}
		if change.Operation != "" {
			attrs = append(attrs, "skidbladnir.recovery.operation", change.Operation)
		}
		if change.Errno != 0 {
			attrs = append(attrs, "skidbladnir.recovery.errno", uint64(change.Errno)) // slog writes an Errno as its text
		}
		if protocol := change.Protocol; protocol != nil {
			attrs = append(attrs, "skidbladnir.recovery.protocol_record", protocol.Record, "skidbladnir.recovery.protocol_reason", protocol.Reason)
			if protocol.Field > 0 {
				attrs = append(attrs, "skidbladnir.recovery.protocol_field", protocol.Field)
			}
		}
		if change.DispatchUnknown {
			attrs = append(attrs, "skidbladnir.recovery.dispatch_unknown", true)
		}
		gateway.logger.Info("Workspace.RecoveryChanged", attrs...)
	}, func(coverage sessions.WorkspaceCoverage) {
		if gateway.current != nil {
			gateway.current.PublishWorkspaceCoverage(coverage)
		}
	})
	if err != nil {
		return err
	}
	gateway.quota = quota.NewObserver(ctx, gateway.sessions, gateway.logger)
	var maintenance sync.WaitGroup
	maintenance.Go(func() { gateway.RunQuota(ctx) })
	if gateway.current != nil {
		maintenance.Go(func() { gateway.runLifecycleCurrent(ctx) })
		maintenance.Go(func() {
			tick := time.NewTicker(5 * time.Second)
			defer tick.Stop()
			for {
				if err := gateway.closes.Reconcile(ctx); err != nil && ctx.Err() == nil {
					gateway.logger.Warn("Lifecycle.CloseReconciliationPending", "error", err)
				}
				if err := gateway.lifecycle.ReconcileMoved(ctx, gateway.peers); err != nil && ctx.Err() == nil {
					gateway.logger.Warn("Parent.CleanupPending", "error", err)
				}
				if gateway.enrolledHub(gateway.lifecycle.Capabilities()) {
					if r, err := gateway.lifecycle.ActiveReparent(ctx); err == nil && !r.Historical && gateway.ownsParent(r.Request) {
						_, _ = gateway.lifecycle.RunReparent(ctx, r.Operation, r.Request, gateway)
					}
				}
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
				case <-gateway.closeWake:
				}
			}
		})
	}
	maintenance.Go(func() { gateway.runSettlements(ctx) })
	maintenance.Go(func() { gateway.recoverMessageQuestions(ctx) })
	maintenance.Go(func() { gateway.runPullWatches(ctx) })
	maintenance.Go(func() { gateway.runWorktreeMoves(ctx) })
	maintenance.Go(func() { gateway.runDelegations(ctx) })
	maintenance.Go(func() { gateway.runAssignments(ctx) })
	pendingSchedules, err := gateway.schedules.Running()
	if err != nil {
		gateway.logger.Warn("Schedule.RecoveryFailed", "error", err)
	}
	maintenance.Go(func() { gateway.runSchedules(ctx, pendingSchedules) })
	maintenance.Go(func() {
		gateway.workflows.Supervise(ctx, func(err error) {
			gateway.logger.Warn("Workflow.StartFailed", "error", err)
		})
	})
	maintenance.Go(func() {
		ticks := time.NewTicker(time.Minute)
		defer ticks.Stop()
		for {
			if err := gateway.reviews.SweepAttachments(); err != nil {
				gateway.logger.Warn("Review.AttachmentCleanupFailed")
			}
			select {
			case <-ctx.Done():
				return
			case <-ticks.C:
			}
		}
	})
	defer func() {
		if err := stopRecovery(); err != nil {
			result = errors.Join(result, fmt.Errorf("close workspace recovery: %w", err))
		}
	}()
	server := &http.Server{
		Handler:           gateway,
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    int(MaximumBodyBytes),
	}
	serveResult := make(chan error, 1)
	gateway.logger.Info("Gateway.Started")
	go func() {
		serveResult <- server.Serve(listener)
	}()
	var serveErr error
	serveFinished := false
	select {
	case serveErr = <-serveResult:
		serveFinished = true
	case <-ctx.Done():
	}
	cancel()
	gateway.quota.Close()
	maintenance.Wait()
	shutdownContext, cancelShutdown := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancelShutdown()
	if err := gateway.closeLiveConnections(shutdownContext); err != nil {
		result = errors.Join(result, fmt.Errorf("close live connections: %w", err))
	}
	if err := server.Shutdown(shutdownContext); err != nil {
		result = errors.Join(result, fmt.Errorf("shut down gateway HTTP: %w", err))
		if err := server.Close(); err != nil {
			result = errors.Join(result, fmt.Errorf("close gateway HTTP: %w", err))
		}
	}
	if !serveFinished {
		serveErr = <-serveResult
	}
	// justify-ignore-error: ErrServerClosed is HTTP's confirmed normal shutdown.
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		result = errors.Join(result, fmt.Errorf("serve gateway HTTP: %w", serveErr))
	}
	return result
}
