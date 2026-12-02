package api

import "time"

type QuotaMeter struct {
	ID         string             `json:"id,omitempty"`
	Label      string             `json:"label"`
	Windows    []QuotaMeterWindow `json:"windows"`
	MeasuredAt time.Time          `json:"measuredAt,omitzero"`
}

type QuotaMeterWindow struct {
	DurationMinutes int        `json:"durationMinutes"`
	UsedPercent     float64    `json:"usedPercent"`
	ResetsAt        *time.Time `json:"resetsAt,omitempty"`
}

// QuotaGrant carries the exact terms shown at confirmation. A present null expiry means non-expiring.
type QuotaGrant struct {
	ID          string     `json:"id" required:"true"`
	Type        string     `json:"type" required:"true"`
	Title       string     `json:"title" required:"true"`
	Description string     `json:"description" required:"true"`
	ExpiresAt   *time.Time `json:"expiresAt" required:"true"`
}

// Equal compares the exact grant terms, including the absolute expiry instant.
func (g QuotaGrant) Equal(other QuotaGrant) bool {
	if g.ID != other.ID || g.Type != other.Type || g.Title != other.Title || g.Description != other.Description {
		return false
	}
	if g.ExpiresAt == nil || other.ExpiresAt == nil {
		return g.ExpiresAt == other.ExpiresAt
	}
	return g.ExpiresAt.Equal(*other.ExpiresAt)
}

type QuotaRedeem struct {
	AccountScope string     `json:"accountScope" required:"true"`
	Seat         string     `json:"seat" required:"true"`
	Count        *int       `json:"count" required:"true"`
	Order        QuotaOrder `json:"order" required:"true"`
	Grant        QuotaGrant `json:"grant" required:"true"`
	RequestID    string     `json:"requestId" required:"true"`
}

type QuotaRedeemResult struct {
	Version int    `json:"version"`
	Outcome string `json:"outcome"`
}
