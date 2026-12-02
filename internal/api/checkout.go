package api

// CheckoutStepsRequest identifies a pane and the checkout it displayed when its
// operator chose the host's next steps.
type CheckoutStepsRequest struct {
	IdentityToken     string   `json:"identityToken" required:"true"`
	PaneID            string   `json:"paneId" required:"true"`
	Worktree          string   `json:"worktree" required:"true"`
	Branch            string   `json:"branch" required:"true"`
	Steps             []string `json:"steps" required:"true"`
	PullRequestTarget string   `json:"pullRequestTarget,omitempty"`
}
