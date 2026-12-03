package gateway

import (
	"context"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/hostconfig"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

type settlementBranch struct{ cwd, branch string }

type settlementObservation struct {
	pr    *checkout.SettlementPR
	known bool
	read  time.Time
}

func (g *Gateway) runSettlements(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	branches := make(map[settlementBranch]settlementObservation)
	for ctx.Err() == nil {
		if err := g.resumeDueConversations(ctx); err != nil && ctx.Err() == nil {
			g.logger.Warn("Conversation.UsageRecoveryUnavailable", "error", err)
		}
		if err := g.settleIdleConversations(ctx, branches); err != nil && ctx.Err() == nil {
			g.logger.Warn("Conversation.AutoSettlementUnavailable", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func settlementTime(c sessions.SettlementCandidate, p hostconfig.SettlementPolicy, pr *checkout.SettlementPR, known bool, now time.Time) string {
	if pr != nil {
		resuming, err := time.Parse(time.RFC3339Nano, c.Snapshot.Resuming)
		if err != nil {
			return ""
		}
		outcome := pr.ClosedAt
		if pr.State == "MERGED" {
			outcome = pr.MergedAt
		}
		if (pr.State == "CLOSED" || pr.State == "MERGED" && p.OnMerge) && outcome != nil && !outcome.Before(resuming) {
			return c.Snapshot.Activity
		}
	}
	if p.KeepPullRequests && (!known || pr != nil) {
		return ""
	}
	idle, err := time.Parse(time.RFC3339Nano, c.Snapshot.Idle)
	if err == nil && p.AfterDays > 0 && idle.Before(now.Add(-time.Duration(p.AfterDays*float64(24*time.Hour)))) {
		return c.Snapshot.Idle
	}
	return ""
}

func (g *Gateway) settleIdleConversations(ctx context.Context, branches map[settlementBranch]settlementObservation) error {
	local, _ := g.fleet.Watch()
	if !local.Settings.AutoSettle.SettlementEnabled(local.Name) {
		return nil
	}
	for key, obs := range branches {
		// Recheck open and absent results within five minutes. A terminal result
		// is only shared in this sweep so a later open PR cannot inherit it.
		if time.Since(obs.read) >= 5*time.Minute || !obs.known || obs.pr != nil && obs.pr.State != "OPEN" {
			delete(branches, key)
		}
	}
	for after := ""; ; {
		page, err := g.sessions.SettlementCandidates(ctx, after)
		if err != nil {
			return err
		}
		for _, c := range page.Candidates {
			if err := ctx.Err(); err != nil {
				return err
			}
			local, _ := g.fleet.Watch()
			policy := local.Settings.AutoSettle.Policy(local.Name, c.Project)
			obs := settlementObservation{known: c.Branch != nil && *c.Branch == ""}
			// Inactivity can settle without a forge lookup when no PR protection applies.
			if c.Branch != nil && *c.Branch != "" && settlementTime(c, policy, nil, false, time.Now()) == "" && g.checkout != nil {
				key := settlementBranch{c.CWD, *c.Branch}
				var ok bool
				if obs, ok = branches[key]; !ok {
					obs.pr, obs.known = g.checkout.SettlementPullRequest(ctx, c.CWD, *c.Branch)
					obs.read = time.Now()
					branches[key] = obs
				}
			}
			local, _ = g.fleet.Watch()
			if !local.Settings.AutoSettle.SettlementEnabled(local.Name) {
				return nil
			}
			c.Snapshot.SettledAt = settlementTime(c, local.Settings.AutoSettle.Policy(local.Name, c.Project), obs.pr, obs.known, time.Now())
			if c.Snapshot.SettledAt == "" {
				continue
			}
			tasks, unlock, err := g.archiveTasks(true)
			if err == nil && !tasks[c.Thread] {
				err = g.sessions.AutoSettle(ctx, c)
			}
			unlock()
			if err != nil && ctx.Err() == nil {
				g.logger.Warn("Conversation.AutoSettlementSkipped", "thread", c.Thread, "error", err)
			}
		}
		if page.Next == "" {
			return nil
		}
		after = page.Next
	}
}
