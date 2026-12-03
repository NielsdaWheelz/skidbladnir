package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/automation"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

type pullWatchKey struct{ cwd, url string }
type pullWatchRead struct {
	pr  checkout.PullWatchRead
	err error
}

// The gateway's existing maintenance lifetime owns the clock. The packaged
// evaluator reads observations only; no authored workflow needs to be enabled.
func (g *Gateway) runPullWatches(ctx context.Context) {
	if g.checkout == nil {
		return
	}
	tick := time.NewTicker(2 * time.Minute)
	defer tick.Stop()
	failures := map[pullWatchKey]int{}
	for ctx.Err() == nil {
		if err := g.pullWatchPass(ctx, failures); err != nil && ctx.Err() == nil {
			g.logger.Warn("PullRequest.WatchReadUnavailable", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-g.pullWatchChanged:
		}
	}
}

func (g *Gateway) pullWatchPass(ctx context.Context, failures map[pullWatchKey]int) error {
	reads := map[pullWatchKey]pullWatchRead{}
	for after := ""; ; {
		page, err := g.sessions.PullWatch(ctx, sessions.PullWatchCommand{Operation: "list", After: after})
		if err != nil {
			return err
		}
		for _, owner := range page.Candidates {
			if err := ctx.Err(); err != nil {
				return err
			}
			pending, err := g.observePullWatches(ctx, owner, reads, failures)
			if err != nil {
				g.logger.Warn("PullRequest.WatchObservationDeferred", "thread", owner.Thread, "error", err)
				continue
			}
			for _, notice := range pending {
				send, stop := context.WithTimeout(ctx, 40*time.Second)
				err := g.dispatchPullNotice(send, owner.Thread, notice)
				stop()
				if err != nil {
					g.logger.Warn("PullRequest.WatchNoticePending", "thread", owner.Thread, "id", notice.ID, "error", err)
					break
				}
			}
		}
		if page.Next == "" {
			break
		}
		after = page.Next
	}
	for k := range failures {
		if _, used := reads[k]; !used {
			delete(failures, k)
		}
	}
	return nil
}

func (g *Gateway) observePullWatches(ctx context.Context, owner sessions.PullWatchOwner, reads map[pullWatchKey]pullWatchRead, failures map[pullWatchKey]int) ([]sessions.PullWatchNotice, error) {
	now := time.Now().UTC()
	cmd := sessions.PullWatchCommand{Operation: "advance", Thread: owner.Thread, At: now.Format(time.RFC3339Nano)}
	var messages []string
	for _, link := range owner.Links {
		if _, number := api.GitHubPullRequest(link.URL); number == 0 || !api.ValidUUID(link.Generation) {
			return nil, review.ErrStale
		}
		update := sessions.PullWatchAdvance{PullWatchTarget: link, Next: link.Before}
		key := pullWatchKey{owner.CWD, strings.ToLower(link.URL)}
		if owner.Settled {
			update.Ended = true
		} else {
			item, found := reads[key]
			if !found {
				read, cancel := context.WithTimeout(ctx, 30*time.Second)
				item.pr, item.err = g.checkout.WatchPullRequest(read, owner.CWD, link.URL)
				cancel()
				reads[key] = item
				if errors.Is(item.err, checkout.ErrPullWatchInaccessible) {
					failures[key]++
				} else {
					delete(failures, key)
				}
			}
			if item.err != nil {
				if failures[key] < 8 {
					continue
				}
				update.Ended, update.Kinds = true, []string{"unreadable"}
			} else {
				update.Snapshot = &item.pr.Snapshot
				if err := g.workflows.EvaluatePullWatch(ctx, map[string]any{"before": link.Before, "observation": item.pr, "now": now.UnixMilli()}, &update); err != nil {
					return nil, err
				}
			}
		}
		if len(update.Kinds) > 0 {
			labels := make([]string, 0, len(update.Kinds))
			for _, kind := range update.Kinds {
				label, ok := pullWatchLabels[kind]
				if !ok {
					return nil, errors.New("unknown pull request observation")
				}
				labels = append(labels, label)
			}
			messages = append(messages, link.URL+" · "+strings.Join(labels, ", "))
		}
		if len(update.Next) == 0 || !json.Valid(update.Next) {
			return nil, review.ErrStale
		}
		cmd.Updates = append(cmd.Updates, update)
	}
	if len(cmd.Updates) == 0 {
		return owner.Pending, nil
	}
	if len(messages) > 0 {
		// The event id is born with the cursor transaction. Identical CI failures
		// separated by a successful rerun are two genuine observations.
		cmd.ID = api.NewUUID()
		cmd.Text = "Pull request watch update.\n" + strings.Join(messages, "\n") + "\nWatch record " + cmd.ID
	}
	page, err := g.sessions.PullWatch(ctx, cmd)
	return page.Pending, err
}

// Names and text supplied by the forge are evidence for the reader. Only
// locally authored descriptions and the owner's chosen address enter a wake.
var pullWatchLabels = map[string]string{
	"checks-failed": "checks failed", "checks-passed": "checks passed", "checks-finished": "all checks finished",
	"checks-awaiting-approval": "checks await approval", "remarks": "new review activity", "no-checks": "no checks reported",
	"conflicting": "merge conflict", "needs-rebase": "rebase required", "merge-queue-removed": "removed from merge queue",
	"merged": "merged; watch ended", "closed": "closed; watch ended", "unreadable": "access unavailable; watch ended",
}

func (g *Gateway) dispatchPullNotice(ctx context.Context, thread string, notice sessions.PullWatchNotice) error {
	if !api.ValidUUID(notice.ID) || !api.ValidUUID(thread) {
		return review.ErrStale
	}
	req := notice.Delivery
	if req == nil {
		target, c, err := g.scheduleDestination(ctx, automation.Task{Scope: automation.Scope{Thread: thread}, ThreadMode: "continue", LaunchID: workflowID("pull request watch visit", notice.ID)})
		if err != nil {
			return err
		}
		if target.Thread != thread || target.Session.Machine != g.machine.String() || !slices.Contains(c.AvailableModes, "queue") {
			return review.ErrStale
		}
		request := &api.ReviewDeliveryRequest{Automatic: "pull-request-watch", SessionProtocol: api.ManagedSessionProtocol, Session: &target.Session, Target: target, Epoch: c.Epoch, Mode: "queue", Scope: "note", WantResult: true, Segments: []api.ReviewSegment{{Text: &notice.Text}}}
		page, err := g.sessions.PullWatch(ctx, sessions.PullWatchCommand{Operation: "bind", Thread: thread, ID: notice.ID, Delivery: request})
		if err != nil {
			return err
		}
		for _, p := range page.Pending {
			if p.ID == notice.ID {
				req = p.Delivery
				break
			}
		}
		if req == nil {
			return nil
		}
	}
	if req.Target.Thread != thread || req.Session == nil || req.Session.Machine != g.machine.String() || req.Target.Session != *req.Session || len(req.Segments) != 1 || req.Segments[0].Text == nil || *req.Segments[0].Text != notice.Text || req.Automatic != "pull-request-watch" {
		return review.ErrStale
	}
	r, err := g.submitManagedDelivery(ctx, req.Target.Session.Handle(), notice.ID, "pull request watch", *req)
	if err != nil {
		receipt, e := g.currentReviewInput(ctx, notice.ID, false)
		if e == nil {
			r = receipt
		} else {
			return err
		}
	}
	if r.Target != req.Target || r.ActionID != notice.ID || r.Epoch != req.Epoch {
		return review.ErrStale
	}
	switch r.State {
	case "accepted", "queued", "refused", "cancelled", "conflict", "invalid":
		_, err = g.sessions.PullWatch(ctx, sessions.PullWatchCommand{Operation: "finish", Thread: thread, ID: notice.ID, Receipt: &r})
		return err
	default:
		return review.ErrDeliveryUnknown
	}
}
