package api

import (
	"cmp"
	"time"
)

// QuotaProfile identifies a declaration in the fleet's accepted configuration.
type QuotaProfile struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Provider string `json:"provider"`
}

const (
	QuotaReady           = "ready"
	QuotaUnavailable     = "unavailable"
	QuotaAccountConflict = "account_conflict"
)

// QuotaProfileView is the source-free projection of one declared profile.
type QuotaProfileView struct {
	QuotaProfile
	State            string            `json:"state"`
	AccountLabel     string            `json:"accountLabel,omitempty"`
	WorkspaceLabel   string            `json:"workspaceLabel,omitempty"`
	Plan             string            `json:"plan,omitempty"`
	FiveHour         *QuotaWindow      `json:"fiveHour,omitempty"`
	SevenDay         *QuotaWindow      `json:"sevenDay,omitempty"`
	WindowsAt        time.Time         `json:"windowsAt,omitzero"`
	Meters           []QuotaMeter      `json:"meters,omitempty"`
	BankedCount      *int              `json:"bankedCount,omitempty"`
	CountAt          time.Time         `json:"countAt,omitzero"`
	ExpiryKnown      bool              `json:"expiryKnown,omitempty"`
	NextExpiry       *time.Time        `json:"nextExpiry,omitempty"`
	ExpiryAt         time.Time         `json:"expiryAt,omitzero"`
	AntigravityUsage *AntigravityUsage `json:"antigravityUsage,omitempty"`
	ClaudeUsage      *QuotaClaudeView  `json:"claudeUsage,omitempty"`
}

type QuotaClaudeView struct {
	FiveHour      ClaudeWindow `json:"fiveHour,omitzero"`
	SevenDay      ClaudeWindow `json:"sevenDay,omitzero"`
	FableSevenDay ClaudeWindow `json:"fableSevenDay,omitzero"`
}

// QuotaBinding is one machine's last established identity for a declared profile.
// An empty account records a cleared binding. Principal can identify a user
// independently of their active workspace.
type QuotaBinding struct {
	Profile        string    `json:"profile"`
	Provider       string    `json:"provider"`
	Scope          string    `json:"scope"`
	ObservedAt     time.Time `json:"observedAt"`
	Account        string    `json:"account,omitempty"`
	Principal      string    `json:"principal,omitempty"`
	AccountLabel   string    `json:"accountLabel,omitempty"`
	WorkspaceLabel string    `json:"workspaceLabel,omitempty"`
	Plan           string    `json:"plan,omitempty"`
}

type QuotaSnapshot struct {
	FleetID        string         `json:"fleetId"`
	Machine        string         `json:"machine"`
	DeviceID       string         `json:"deviceId"`
	ConfigRevision uint64         `json:"configRevision"`
	Bindings       []QuotaBinding `json:"bindings"`
}

type QuotaEvidence struct {
	Binding     QuotaSnapshot               `json:"binding"`
	Antigravity map[string]AntigravityUsage `json:"antigravity,omitempty"`
	Codex       map[string]CodexEvidence    `json:"codex"`
	Claude      []ClaudeUsage               `json:"claude"`
}

// QuotaOrder names the original measurement and breaks ties independently of
// arrival order. Origin and Digest are evidence fields, private to quota.
type QuotaOrder struct {
	At     time.Time `json:"at"`
	Detail bool      `json:"detail"`
	Origin string    `json:"origin"`
	Digest string    `json:"digest"`
}

func (o QuotaOrder) Compare(other QuotaOrder) int {
	if order := o.At.Compare(other.At); order != 0 {
		return order
	}
	if o.Detail != other.Detail {
		if o.Detail {
			return 1
		}
		return -1
	}
	if order := cmp.Compare(o.Origin, other.Origin); order != 0 {
		return order
	}
	return cmp.Compare(o.Digest, other.Digest)
}

type CodexEvidence struct {
	Windows []CodexWindows        `json:"windows,omitempty"`
	Meters  map[string]CodexMeter `json:"meters,omitempty"`
	Count   *CodexCount           `json:"count,omitempty"`
	Differ  *CodexCount           `json:"differ,omitempty"`
	Terms   *CodexTerms           `json:"terms,omitempty"`
}

type CodexWindows struct {
	Order    QuotaOrder   `json:"order"`
	FiveHour *QuotaWindow `json:"fiveHour,omitempty"`
	SevenDay *QuotaWindow `json:"sevenDay,omitempty"`
}

type CodexMeter struct {
	Order QuotaOrder `json:"order"`
	Meter QuotaMeter `json:"meter"`
}

type CodexCount struct {
	Order QuotaOrder `json:"order"`
	Value int        `json:"value"`
}

type CodexTerms struct {
	Order  QuotaOrder   `json:"order"`
	Count  *int         `json:"count,omitempty"`
	Grants []QuotaGrant `json:"grants"`
}
