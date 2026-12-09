package api

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

type CheckoutVerb string

const (
	CheckoutCommit   CheckoutVerb = "commit"
	CheckoutPull     CheckoutVerb = "pull_ff"
	CheckoutPush     CheckoutVerb = "push"
	CheckoutCreatePR CheckoutVerb = "create_pr"
)

type CheckoutActionRequest struct {
	Verb CheckoutVerb `json:"kind" required:"true"`
	ID   string       `json:"id" required:"true"`
	Key  CheckoutKey  `json:"key" required:"true"`
}

type CheckoutPullRequest struct {
	Repository   string `json:"repository" required:"true"`
	RepositoryID string `json:"repositoryId" required:"true"`
	Base         string `json:"base" required:"true"`
	Head         string `json:"head" required:"true"`
	BaseOID      string `json:"baseOid" required:"true"`
	HeadOID      string `json:"headOid" required:"true"`
}

type CheckoutCreatePRRequest struct {
	Action CheckoutActionRequest
	Review CheckoutPullRequest
}

type checkoutPullRequestWire struct {
	Verb   CheckoutVerb        `json:"kind" required:"true"`
	ID     string              `json:"id" required:"true"`
	Key    CheckoutKey         `json:"key" required:"true"`
	Review CheckoutPullRequest `json:"review" required:"true"`
}

func (r CheckoutCreatePRRequest) MarshalJSON() ([]byte, error) {
	return json.Marshal(checkoutPullRequestWire{CheckoutCreatePR, r.Action.ID, r.Action.Key, r.Review})
}

type CheckoutAction interface {
	checkoutAction()
	Scope() CheckoutActionRequest
}

func (CheckoutActionRequest) checkoutAction()                  {}
func (CheckoutCreatePRRequest) checkoutAction()                {}
func (r CheckoutActionRequest) Scope() CheckoutActionRequest   { return r }
func (r CheckoutCreatePRRequest) Scope() CheckoutActionRequest { return r.Action }

func DecodeCheckoutAction(data []byte) (CheckoutAction, bool) {
	var tag struct{ Kind CheckoutVerb }
	if json.Unmarshal(data, &tag) != nil {
		return nil, false
	}
	var action CheckoutAction
	switch tag.Kind {
	case CheckoutCreatePR:
		var wire checkoutPullRequestWire
		if strictjson.Decode(data, &wire) != nil {
			return nil, false
		}
		action = CheckoutCreatePRRequest{CheckoutActionRequest{wire.Verb, wire.ID, wire.Key}, wire.Review}
	case CheckoutCommit, CheckoutPull, CheckoutPush:
		var request CheckoutActionRequest
		if strictjson.Decode(data, &request) != nil {
			return nil, false
		}
		action = request
	default:
		return nil, false
	}
	scope := action.Scope()
	return action, ValidUUID(scope.ID) && scope.Key.Valid()
}

type CheckoutRunRequest struct {
	Kind      string `json:"kind" required:"true"`
	Worktree  string `json:"worktree" required:"true"`
	ID        string `json:"id" required:"true"`
	Reconcile bool   `json:"reconcile,omitempty"`
}

func (r CheckoutRunRequest) Valid() bool {
	return r.Kind == "run" && ValidUUID(r.ID) && filepath.IsAbs(r.Worktree)
}

type CheckoutPhase string

const (
	CheckoutAccepted  CheckoutPhase = "accepted"
	CheckoutRefused   CheckoutPhase = "refused"
	CheckoutRunning   CheckoutPhase = "running"
	CheckoutSucceeded CheckoutPhase = "succeeded"
	CheckoutFailed    CheckoutPhase = "failed"
	CheckoutUnknown   CheckoutPhase = "unknown"
)

const (
	CheckoutSubjectChanged  = "subject_changed"
	CheckoutReadUnavailable = "checkout_unavailable"
	CheckoutAwaitingResult  = "awaiting_result"
	CheckoutBusy            = "busy"
	CheckoutDuplicate       = "already_received"
	CheckoutUnbound         = "cannot_bind_worktree"
	CheckoutUnboundPush     = "cannot_bind_push_destination"
)

type CheckoutReceipt struct {
	Incarnation StoreIncarnation `json:"incarnation" required:"true"`
	Target      LiveTarget       `json:"target" required:"true"`
	Worktree    string           `json:"worktree" required:"true"`
	ID          string           `json:"id" required:"true"`
	Phase       CheckoutPhase    `json:"phase" required:"true"`
	Reason      string           `json:"reason,omitempty"`
}

func (r CheckoutReceipt) Matches(incarnation StoreIncarnation, target LiveTarget, worktree, id string) bool {
	if r.Incarnation != incarnation || r.Target != target || r.Worktree != worktree || r.ID != id {
		return false
	}
	switch r.Phase {
	case CheckoutAccepted, CheckoutRunning, CheckoutSucceeded, CheckoutUnknown:
		return r.Reason == ""
	case CheckoutRefused:
		switch r.Reason {
		case CheckoutSubjectChanged, CheckoutBusy, CheckoutDuplicate, CheckoutUnbound, CheckoutUnboundPush, CheckoutAwaitingResult, CheckoutReadUnavailable:
			return true
		}
	case CheckoutFailed:
		return r.Reason != "" && !strings.ContainsAny(r.Reason, "\r\n")
	}
	return false
}
