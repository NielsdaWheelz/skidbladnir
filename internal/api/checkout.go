package api

import (
	"encoding/json"
	"path/filepath"
	"strings"
)

const CheckoutProtocol = "checkout/2"

// CheckoutKey identifies one observed Git subject, including a branch whose
// tip happens to equal another branch's. Detached HEAD has no branch,
// and an unborn branch has no object ID.
type CheckoutKey struct {
	Worktree string `json:"worktree" required:"true"`
	GitDir   string `json:"gitDir" required:"true"`
	Branch   string `json:"branch" required:"true"`
	Head     string `json:"head" required:"true"`
}

func (k CheckoutKey) Valid() bool {
	return filepath.IsAbs(k.Worktree) && filepath.IsAbs(k.GitDir) &&
		(((len(k.Head) == 40 || len(k.Head) == 64) && strings.Trim(k.Head, "0123456789abcdef") == "") || k.Head == "" && k.Branch != "")
}

type CheckoutEnvelope struct {
	Incarnation StoreIncarnation `json:"incarnation" required:"true"`
	Target      LiveTarget       `json:"target" required:"true"`
	Request     json.RawMessage  `json:"request" required:"true"`
}

type CheckoutReadRequest struct {
	Kind string       `json:"kind" required:"true"`
	Key  *CheckoutKey `json:"key,omitempty"`
}

func (r CheckoutReadRequest) Valid() bool {
	switch r.Kind {
	case "core":
		return r.Key == nil
	case "detail", "sharing", "review":
		return r.Key != nil && r.Key.Valid()
	}
	return false
}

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
