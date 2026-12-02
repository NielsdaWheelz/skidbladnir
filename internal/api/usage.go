package api

import "time"

// UsageDetail is the fresh observation of one configured profile on one machine.
type UsageDetail struct {
	Machine     Machine      `json:"machine"`
	ObservedAt  time.Time    `json:"observedAt"`
	Profile     ProfileUsage `json:"profile"`
	ClaudeUsage *ClaudeUsage `json:"claudeUsage,omitempty"`
}

type QuotaMeter struct {
	ID      string             `json:"id"`
	Label   string             `json:"label"`
	Windows []QuotaMeterWindow `json:"windows"`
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
	Grant        QuotaGrant `json:"grant" required:"true"`
	RequestID    string     `json:"requestId" required:"true"`
}

type QuotaRedeemResult struct {
	Outcome string `json:"outcome"`
	Message string `json:"message"`
}
