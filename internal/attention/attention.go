// Package attention is the hub's notification contract: the state clients
// reconcile against and the acknowledgement they return.
package attention

import (
	"errors"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

var ErrUnavailable = errors.New("notifications unavailable")

type Availability string

const (
	Fresh Availability = "fresh"
	Gap   Availability = "gap" // the hub could not read this machine: keep its notices
)

// Delivery is the hub's verdict for one session's notice.
type Delivery string

const (
	Post  Delivery = "post"  // current and unhandled: show it, alerting once per episode
	Keep  Delivery = "keep"  // unhandled but unverified: never post, never remove
	Clear Delivery = "clear" // resolved, handled, replaced or no cause: remove any copy
)

// State is GET /v1/notifications/state.
type State struct {
	Machines []Machine `json:"machines"`
}

type Machine struct {
	Machine      string       `json:"machine"`
	Availability Availability `json:"availability"`
	Sessions     []Session    `json:"sessions,omitempty"` // fresh machines only
}

// Session is one session lifetime. Title, Body and Episode are set unless
// Delivery is Clear; ReadyGeneration and Foreground only while ready is pending.
type Session struct {
	Slot            string              `json:"slot"`              // native notice identifier
	Ref             string              `json:"ref"`               // attention and presence key
	OpenRef         string              `json:"openRef,omitempty"` // exact native click target
	Title           string              `json:"title,omitempty"`
	Body            string              `json:"body,omitempty"`
	Episode         int64               `json:"episode,omitempty"`
	Decision        api.RequestDecision `json:"decision,omitzero"`
	Delivery        Delivery            `json:"delivery"`
	ReadyGeneration int64               `json:"readyGeneration,omitempty"`
	Foreground      *Foreground         `json:"foreground,omitempty"`
}

type Foreground struct {
	Provider      string `json:"provider"`
	PID           int64  `json:"pid"`
	StartIdentity string `json:"startIdentity"`
}

func SameForeground(left, right *Foreground) bool {
	return left == nil && right == nil || left != nil && right != nil && *left == *right
}

// Handled is POST /v1/notifications/handled. Each nonzero field applies only
// while it equals that session's current value; anything else is a no-op.
type Handled struct {
	Slot            string `json:"slot"`
	Episode         int64  `json:"episode"`
	ReadyGeneration int64  `json:"readyGeneration"`
}
