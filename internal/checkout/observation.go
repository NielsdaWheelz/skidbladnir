package checkout

import (
	"context"
	"path/filepath"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// Observation names the request that produced a section. A keyed section can
// only be joined to the core that named that precise Git subject.
type Observation struct {
	Incarnation api.StoreIncarnation `json:"incarnation" required:"true"`
	Target      api.LiveTarget       `json:"target" required:"true"`
	Part        string               `json:"part" required:"true"`
	State       string               `json:"state" required:"true"`
	ObservedAt  time.Time            `json:"observedAt" required:"true"`
	Key         *api.CheckoutKey     `json:"key,omitempty"`
	Report      *Report              `json:"report,omitempty"`
	Rows        []api.SessionRef     `json:"rows,omitempty"`
	Reason      string               `json:"reason,omitempty"`
	History     *HistorySubject      `json:"history,omitempty"`
}

// HistorySubject keeps a late squash-merge correction on its published heads.
// These names and object IDs are local observations and contain no credentials.
type HistorySubject struct {
	Origin      string `json:"origin"`
	Base        string `json:"base"`
	Head        string `json:"head"`
	DefaultOID  string `json:"defaultOid"`
	UpstreamOID string `json:"upstreamOid"`
}

func (s *Service) Core(ctx context.Context, folder string) (Report, error) {
	report, _, err := s.status(ctx, folder, nil)
	return report, err
}

func (r *Report) Key() api.CheckoutKey {
	if r.Repository == nil {
		return api.CheckoutKey{}
	}
	return api.CheckoutKey{Worktree: r.Folder, GitDir: r.Repository.gitDir, Branch: r.Repository.Branch, Head: r.Repository.baseOID}
}

func (s *Service) HistorySubject(ctx context.Context, r Report) *HistorySubject {
	if r.Repository == nil {
		return nil
	}
	target, known := s.forgeTarget(ctx, r)
	if !known {
		return nil
	}
	r.reviewTarget = target
	return r.ReviewSubject()
}

// The forge response belongs to the target passed to gh before the call.
// Re-reading a configured remote afterwards could misattribute the response.
func (r *Report) ReviewSubject() *HistorySubject {
	t := r.reviewTarget
	return &HistorySubject{t.origin, t.base, t.head, r.Repository.defaultOID, r.Repository.upstreamOID}
}

func (s *Service) Review(ctx context.Context, r *Report, profile agentruntime.Profile) (bool, error) {
	if err := s.readHistory(ctx, r.Folder, r.Repository); err != nil {
		return false, err
	}
	ready := s.pullRequestOffer(ctx, r, profile)
	s.actions.mu.Lock()
	current := s.actions.runs[r.Repository.gitDir]
	s.actions.mu.Unlock()
	review := current.review
	target := r.reviewTarget
	if "refs/heads/"+target.head == review.command.Head && "refs/heads/"+target.base == review.command.Base &&
		target.origin == review.command.Repository && r.Repository.upstreamOID == review.command.HeadOID {
		if r.PullRequest == nil && review.pull != nil {
			r.PullRequest = review.pull.pr
		}
		if current.receipt.Phase == api.CheckoutRunning || current.receipt.Phase == api.CheckoutUnknown || r.PullRequest != nil {
			r.ReviewCommand = nil
		}
		r.PullRequestOutcomeUnknown = current.receipt.Phase == api.CheckoutUnknown && r.PullRequest == nil
	}
	return ready || r.PullRequest != nil, nil
}

func (s *Service) Sharing(ctx context.Context, top string, candidates []Standing, incomplete bool) ([]api.SessionRef, bool) {
	seen := make(map[string]bool)
	var rows []api.SessionRef
	inspected := 0
	for _, candidate := range candidates {
		if !filepath.IsAbs(candidate.Folder) {
			incomplete = true
			continue
		}
		folder, err := filepath.EvalSymlinks(candidate.Folder)
		if err != nil {
			incomplete = true
			continue
		}
		rel, err := filepath.Rel(top, folder)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		if inspected == maximumSharers {
			incomplete = true
			break
		}
		inspected++
		if rel == "." {
			rows = append(rows, candidate.Ref)
			continue
		}
		shared, ok := seen[folder]
		if !ok {
			root, exit, err := s.output(ctx, folder, nil, "rev-parse", "--path-format=absolute", "--show-toplevel")
			if exit != 0 || err != nil {
				incomplete = true
				continue
			}
			shared = root == top+"\n"
			seen[folder] = shared
		}
		if shared {
			rows = append(rows, candidate.Ref)
		}
	}
	return rows, incomplete
}

func (o Observation) Valid() bool {
	keyed := o.Key != nil && o.Key.Valid()
	switch o.Part {
	case "core":
		if o.State == "unavailable" {
			return o.Reason != "" && o.Key == nil && o.Report == nil
		}
		if o.Report == nil || o.Report.Folder == "" {
			return false
		}
		if o.State == "outside_git" {
			return o.Key == nil && o.Report.Repository == nil
		}
		return o.State == "repository" && keyed && o.Report.Repository != nil && o.Report.Folder == o.Key.Worktree && o.Report.Repository.Branch == o.Key.Branch
	case "detail", "review":
		return keyed && (o.State == "ready" && o.Report != nil && o.Report.Folder == o.Key.Worktree && o.Report.Repository != nil && o.Report.Repository.Branch == o.Key.Branch || o.State == "unavailable" && o.Reason != "")
	case "sharing":
		return keyed && (o.State == "complete" && o.Reason == "" || (o.State == "incomplete" || o.State == "unavailable") && o.Reason != "")
	}
	return false
}
