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
				// Existing observations have already committed. A later forge or
				// evaluator error cannot withhold their original delivery.
				pending = owner.Pending
			}
			for _, notice := range pending {
				send, stop := context.WithTimeout(ctx, 40*time.Second)
				err := g.dispatchPullNotice(send, owner.Thread, notice)
				stop()
				if err != nil {
					g.logger.Warn("PullRequest.WatchNoticePending", "thread", owner.Thread, "id", notice.ID, "error", err)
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
		update := sessions.PullWatchAdvance{PullWatchTarget: link}
		update.Versions = nil // The store checks the predecessor event when committing the observation.
		key := pullWatchKey{owner.CWD, strings.ToLower(link.URL)}
		if owner.Settled {
			update.Ended, update.Next = true, link.Before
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
				update.Ended, update.Kinds, update.Next = true, []string{"unreadable"}, link.Before
			} else {
				update.Snapshot = &item.pr.Snapshot
				if err := g.workflows.EvaluatePullWatch(ctx, map[string]any{"before": link.Before, "versions": link.Versions, "observation": item.pr, "now": now.UnixMilli()}, &update); err != nil {
					g.logger.Warn("PullRequest.WatchEvaluationDeferred", "thread", owner.Thread, "url", link.URL, "error", err)
					continue
				}
			}
		}
		if len(update.Kinds) > 0 {
			if cmd.ID == "" {
				cmd.ID = api.NewUUID()
			}
			labels := make([]string, 0, len(update.Kinds))
			for _, kind := range update.Kinds {
				label, ok := pullWatchLabels[kind]
				if !ok {
					return nil, errors.New("unknown pull request observation")
				}
				if kind != "remarks" {
					labels = append(labels, label)
				}
			}
			if len(labels) != 0 {
				messages = append(messages, link.URL+" · "+strings.Join(labels, ", "))
			}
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
	if req != nil && (req.Target.Thread != thread || req.Session == nil || req.Session.Machine != g.machine.String() || req.Target.Session != *req.Session || len(req.Segments) != 1 || req.Segments[0].Text == nil || *req.Segments[0].Text != notice.Text || req.Automatic != "pull-request-watch") {
		return review.ErrStale
	}
	unreserved := req == nil
	if req != nil {
		_, reservationErr := g.reviews.Delivery(req.Target.Session.Handle(), notice.ID)
		if reservationErr != nil && !errors.Is(reservationErr, review.ErrMissing) {
			return reservationErr
		}
		if errors.Is(reservationErr, review.ErrMissing) {
			_, _, claimErr := g.reviews.Input(notice.ID, false)
			if claimErr != nil && !errors.Is(claimErr, review.ErrMissing) {
				return claimErr
			}
			unreserved = errors.Is(claimErr, review.ErrMissing)
		}
	}
	if unreserved {
		var err error
		req, err = g.bindPullNotice(ctx, thread, notice)
		if err != nil || req == nil {
			return err
		}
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

// Only the original app receives a watch notice. A replacement physical
// visit may receive it only while both the old reservation and execution claim
// are positively absent. A claimed or uncertain native input keeps its address.
func (g *Gateway) bindPullNotice(ctx context.Context, thread string, notice sessions.PullWatchNotice) (*api.ReviewDeliveryRequest, error) {
	cmd := sessions.PullWatchCommand{Operation: "prepare", Thread: thread, ID: notice.ID, Previous: notice.Delivery}
	page, err := g.sessions.PullWatch(ctx, cmd)
	if err != nil || !slices.ContainsFunc(page.Pending, func(p sessions.PullWatchNotice) bool { return p.ID == notice.ID }) {
		return nil, err
	}
	visit := notice.ID
	if prior := notice.Delivery; prior != nil {
		owner, err := g.sessions.CurrentConversation(ctx, thread)
		if err != nil {
			return nil, err
		}
		if owner.Account != prior.Target.Account || owner.Profile != prior.Target.Profile || owner.Provider != prior.Target.Foreground.Provider {
			return nil, review.ErrStale
		}
		visit += "/" + prior.Epoch
	}
	target, c, err := g.scheduleDestination(ctx, automation.Task{Scope: automation.Scope{Thread: thread}, ThreadMode: "continue", LaunchID: api.WorkflowID("pull request watch visit", visit)})
	if err != nil {
		return nil, err
	}
	if target.Thread != thread || target.Session.Machine != g.machine.String() || !slices.Contains(c.AvailableModes, "queue") {
		return nil, review.ErrStale
	}
	if prior := notice.Delivery; prior != nil && (target.Account != prior.Target.Account || target.Profile != prior.Target.Profile || target.Foreground.Provider != prior.Target.Foreground.Provider) {
		return nil, review.ErrStale
	}
	cmd.Operation = "bind"
	cmd.Delivery = &api.ReviewDeliveryRequest{Automatic: "pull-request-watch", SessionProtocol: api.ManagedSessionProtocol, Session: &target.Session, Target: target, Epoch: c.Epoch, Mode: "queue", Scope: "note", WantResult: true, Segments: []api.ReviewSegment{{Text: &notice.Text}}}
	page, err = g.sessions.PullWatch(ctx, cmd)
	if err != nil {
		return nil, err
	}
	for _, p := range page.Pending {
		if p.ID == notice.ID {
			return p.Delivery, nil
		}
	}
	return nil, nil
}
