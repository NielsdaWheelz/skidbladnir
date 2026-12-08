package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
)

// A published successor answers peer reads while its lifecycle gate is closed.
// Finalization is repeatable after any installer, network or gateway failure.
func runPredecessorCutover(ctx context.Context, store *lifecycle.Store, control *fleet.Service, logger *slog.Logger) {
	previous := ""
	for {
		own, active, err := store.PredecessorPublication(ctx)
		if errors.Is(err, sql.ErrNoRows) || active || errors.Is(err, lifecycle.ErrIncarnation) {
			return
		}
		if err == nil {
			local, _ := control.Watch()
			roster := map[string]string{}
			for _, m := range local.Members {
				if m.Kind == "computer" {
					roster[m.Machine] = m.DeviceID
				}
			}
			if local.FleetID != own.Snapshot.Fleet || !maps.Equal(roster, own.Snapshot.Roster) {
				err = errors.New("frozen fleet enrollment differs from current membership")
			} else {
				proofs := map[string]api.PredecessorPublication{local.Machine: own}
				for host := range roster {
					if host == local.Machine {
						continue
					}
					remote, e := fleet.FetchPredecessorPublication(ctx, local, host)
					if e != nil {
						err = fmt.Errorf("predecessor proof from %s: %w", host, e)
						break
					}
					proofs[host] = remote
				}
				if err == nil {
					err = store.CompletePredecessor(ctx, proofs)
				}
			}
		}
		if err == nil {
			return
		}
		if ctx.Err() != nil {
			return
		}
		if err.Error() != previous {
			logger.Warn("lifecycle cutover is gated", "reason", err)
			previous = err.Error()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}
