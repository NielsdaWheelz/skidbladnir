package api

import (
	"strings"
	"time"
)

// Attention carries only structured worker evidence. The reason is a closed
// set of codes and never contains provider error text or account data.
type Attention struct {
	Kind     string    `json:"kind"`
	Reason   string    `json:"reason"`
	ResetsAt time.Time `json:"resetsAt,omitzero"`
}

// AttentionForReason assigns a presentation category to an admitted reason.
func AttentionForReason(reason string) Attention {
	kind := ""
	switch reason {
	case "credential_unavailable", "credential_expired", "credential_revoked", "credential_rejected":
		kind = "sign_in"
	case "rate_limited", "quota_exhausted":
		kind = "usage_limit"
	case "connection_lost":
		kind = "offline"
	case "provider_failed", "permission_denied":
		kind = "work_failure"
	default:
		return Attention{}
	}
	return Attention{Kind: kind, Reason: reason}
}

func (attention Attention) valid() bool {
	return attention == (Attention{}) ||
		attention.Kind != "" && attention.Kind == AttentionForReason(attention.Reason).Kind &&
			(attention.ResetsAt.IsZero() || attention.Kind == "usage_limit")
}

func (attention Attention) labelDetail() (label, detail string) {
	if attention.Kind != AttentionForReason(attention.Reason).Kind {
		return "", ""
	}
	switch attention.Kind {
	case "sign_in":
		return "sign-in needed", "profile credentials " + strings.TrimPrefix(attention.Reason, "credential_")
	case "usage_limit":
		if !attention.ResetsAt.IsZero() {
			detail = "resets " + attention.ResetsAt.UTC().Format("2006-01-02 15:04 UTC")
		}
		return "usage limit", detail
	case "offline":
		return "offline", ""
	case "work_failure":
		if attention.Reason == "permission_denied" {
			return "access denied", "the provider refused this request"
		}
		return "work failed", ""
	default:
		return "", ""
	}
}

// Text is the same copy used for the launch refusal and fleet status.
func (attention Attention) Text() string {
	label, detail := attention.labelDetail()
	if detail != "" {
		return label + " · " + detail
	}
	return label
}
