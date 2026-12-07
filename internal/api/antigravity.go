package api

import (
	"math"
	"strings"
	"time"
)

// NativeStatus is the last snapshot from this exact foreground. An absent
// confirmation field is different from a known positive native dialog.
type NativeStatus struct {
	State                   string    `json:"state"`
	ObservedAt              time.Time `json:"observedAt"`
	ConversationID          string    `json:"conversationId,omitempty"`
	Model                   string    `json:"model,omitempty"`
	Effort                  string    `json:"effort,omitempty"`
	ContextUsedPercent      *float64  `json:"contextUsedPercent,omitempty"`
	ToolConfirmationPending *bool     `json:"toolConfirmationPending,omitempty"`
}

func (s NativeStatus) Valid() bool {
	switch s.State {
	case "idle", "working", "tool_use", "reviewing", "authenticating", "initializing", "error":
	default:
		return false
	}
	return !s.ObservedAt.IsZero() && (s.ConversationID == "" || ValidUUID(s.ConversationID)) &&
		len(s.Model) <= 256 && len(s.Effort) <= 32 && !strings.ContainsAny(s.Model+s.Effort, "\x00\r\n") &&
		(s.ContextUsedPercent == nil || (*s.ContextUsedPercent >= 0 && *s.ContextUsedPercent <= 100))
}

func (s NativeStatus) Activity() Activity {
	switch s.State {
	case "working", "tool_use":
		return ActivityWorking
	case "idle":
		return ActivityIdle
	default:
		return ActivityUnknown
	}
}
func (s NativeStatus) Interaction() Interaction {
	if s.ToolConfirmationPending != nil && *s.ToolConfirmationPending {
		return InteractionPermission
	}
	return InteractionNone
}
func (s NativeStatus) TerminalStatus() TerminalStatus {
	return TerminalStatus{Source: SourceNative, Reason: ReasonRecognized, Activity: s.Activity(), Interaction: s.Interaction(), Native: &s}
}

// AntigravityUsage keeps the provider's named buckets and the time they last
// materially changed. SnapshotAt orders complete snapshots, including removals.
type AntigravityUsage struct {
	SnapshotAt time.Time           `json:"snapshotAt"`
	Buckets    []AntigravityBucket `json:"buckets"`
}
type AntigravityBucket struct {
	ID                string     `json:"id"`
	RemainingFraction *float64   `json:"remainingFraction,omitempty"`
	RemainingAmount   *float64   `json:"remainingAmount,omitempty"`
	ResetsAt          *time.Time `json:"resetsAt,omitempty"`
	Disabled          *bool      `json:"disabled,omitempty"`
	ObservedAt        time.Time  `json:"observedAt"`
}

func (u AntigravityUsage) Valid() bool {
	if u.SnapshotAt.IsZero() || len(u.Buckets) > 128 {
		return false
	}
	previous := ""
	for _, b := range u.Buckets {
		if b.ID <= previous || len(b.ID) > 128 || strings.TrimSpace(b.ID) != b.ID || strings.ContainsAny(b.ID, "\x00\r\n") || b.ObservedAt.IsZero() || b.ObservedAt.After(u.SnapshotAt) {
			return false
		}
		if b.RemainingFraction != nil && (b.RemainingAmount != nil || !(*b.RemainingFraction >= 0 && *b.RemainingFraction <= 1)) {
			return false
		}
		if b.RemainingAmount != nil && (!(*b.RemainingAmount >= 0) || math.IsInf(*b.RemainingAmount, 0)) {
			return false
		}
		previous = b.ID
	}
	return true
}
