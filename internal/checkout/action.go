package checkout

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

var (
	ErrChanged = errors.New("the checkout changed. read it and try again.")
	ErrBusy    = errors.New("this checkout is already running an action.")
)

type actions struct {
	mu   sync.Mutex
	runs map[string]run
}

type run struct {
	receipt api.CheckoutReceipt
	review  actionReview
}

type actionReview struct {
	command api.CheckoutPullRequest
	pull    *retainedReview
}

func supportsMessage(profile agentruntime.Profile) bool {
	return profile.Home != "" && (profile.Provider == agentruntime.ProviderClaude || profile.Provider == agentruntime.ProviderCodex)
}

func (r *Report) ApplyActionOffers(profile agentruntime.Profile, blocked bool) {
	repo := r.Repository
	if blocked {
		if r.Push != nil {
			r.Push = &PushOffer{Reason: "session unavailable"}
		}
		return
	}
	if r.Push != nil && r.Push.Ready {
		r.Push = &PushOffer{Reason: "cannot bind this push destination safely"}
	}
	if repo.Conflicts > 0 {
		r.CanResolve = profile.Key != ""
		return
	}
	if repo.Branch == "" || repo.Operation != "" || repo.OldCopies > 0 ||
		repo.Upstream != nil && repo.Upstream.Ahead > 0 && repo.Upstream.Behind > 0 {
		return
	}
	switch {
	case repo.Changed == 0 && repo.Upstream != nil && repo.Upstream.Behind > 0:
		r.UnavailableAction = "pull"
	case repo.Changed > 0 && supportsMessage(profile):
		r.UnavailableAction = "commit"
	}
}

func (s *Service) pullRequestOffer(ctx context.Context, report *Report, profile agentruntime.Profile) bool {
	known, listed := s.readPullRequest(ctx, report, supportsMessage(profile))
	if offer := report.ReviewCommand; offer != nil {
		verify, cancel := context.WithTimeout(ctx, time.Second)
		repository, err := s.reviewedForgeRepository(verify, report.Folder, *offer)
		cancel()
		if err != nil {
			report.ReviewCommand = nil
			return false
		}
		offer.RepositoryID = repository
	}
	return known && (listed || report.reviewTarget == (reviewTarget{}))
}

func (s *Service) StartPullRequest(ctx context.Context, report Report, profile agentruntime.Profile, receipt api.CheckoutReceipt) string {
	a := &s.actions
	a.mu.Lock()
	defer a.mu.Unlock()
	key := report.Repository.gitDir
	current := a.runs[key]
	for _, existing := range a.runs {
		if existing.receipt.ID == receipt.ID {
			return api.CheckoutDuplicate
		}
	}
	switch {
	case current.receipt.Phase == api.CheckoutRunning:
		return api.CheckoutBusy
	case current.review.command.RepositoryID == report.ReviewCommand.RepositoryID &&
		current.review.command.Head == report.ReviewCommand.Head && current.review.command.Base == report.ReviewCommand.Base &&
		(current.receipt.Phase == api.CheckoutUnknown || current.receipt.Phase == api.CheckoutSucceeded):
		return api.CheckoutAwaitingResult
	case ctx.Err() != nil:
		return api.CheckoutSubjectChanged
	}
	if a.runs == nil {
		a.runs = make(map[string]run)
	}
	receipt.Phase = api.CheckoutRunning
	current = run{receipt: receipt, review: actionReview{command: *report.ReviewCommand}}
	a.runs[key] = current
	go func() {
		created, err := s.createPullRequest(report, profile)
		receipt.Phase = api.CheckoutSucceeded
		switch {
		case created != nil && created.pr == nil:
			receipt.Phase = api.CheckoutUnknown
		case err != nil:
			receipt.Phase, receipt.Reason = api.CheckoutFailed, "could not create pull request"
			if err == ErrChanged {
				receipt.Reason = "branch changed · review again"
			}
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		current := a.runs[key]
		current.receipt, current.review.pull = receipt, created
		a.runs[key] = current
	}()
	return ""
}

func (s *Service) ObserveAction(ctx context.Context, receipt api.CheckoutReceipt, reconcile bool) api.CheckoutReceipt {
	a := &s.actions
	var current run
	var key string
	a.mu.Lock()
	for worktree, entry := range a.runs {
		r := entry.receipt
		if r.ID == receipt.ID && r.Worktree == receipt.Worktree && r.Target == receipt.Target && r.Incarnation == receipt.Incarnation {
			current, key = entry, worktree
			break
		}
	}
	a.mu.Unlock()
	if key == "" {
		receipt.Phase = api.CheckoutUnknown
		return receipt
	}
	if !reconcile || current.receipt.Phase != api.CheckoutUnknown {
		return current.receipt
	}
	pull := s.checkCreatedPull(ctx, current.receipt.Worktree, current.review.command)
	if pull == nil {
		return current.receipt
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.runs[key].receipt != current.receipt {
		receipt.Phase = api.CheckoutUnknown
		return receipt
	}
	current.receipt.Phase = api.CheckoutSucceeded
	current.review.pull = pull
	a.runs[key] = current
	return current.receipt
}
