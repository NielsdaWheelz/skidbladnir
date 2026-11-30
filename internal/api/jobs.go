package api

import "strings"

const (
	JobAnswerLimit = 16 * 1024 * 1024
	JobPageSize    = 32 * 1024
)

type JobRequest struct {
	Profile string  `json:"profile,omitempty"`
	CWD     string  `json:"cwd,omitempty"`
	Brief   string  `json:"brief"`
	Model   *string `json:"model,omitempty"`
	Effort  *string `json:"effort,omitempty"`
	After   string  `json:"after,omitempty"`
}

type JobTerminal struct {
	TmuxID        string `json:"tmuxId"`
	IdentityToken string `json:"identityToken"`
	PaneID        string `json:"paneId"`
}

type JobState string

const (
	JobAccepted    JobState = "accepted"
	JobAnswered    JobState = "answered"
	JobFailed      JobState = "failed"
	JobInterrupted JobState = "interrupted"
	JobUnknown     JobState = "unknown"
)

func (state JobState) Terminal() bool {
	return state == JobAnswered || state == JobFailed || state == JobInterrupted || state == JobUnknown
}

type JobReceipt struct {
	JobID    string       `json:"job_id"`
	State    JobState     `json:"state"`
	Reason   string       `json:"reason,omitempty"`
	Terminal *JobTerminal `json:"terminal,omitempty"`
}

type JobResult struct {
	JobReceipt
	Length int    `json:"length"`
	SHA256 string `json:"sha256"`
	Offset int    `json:"offset"`
	Page   []byte `json:"page"`
}

// ValidUUID accepts the canonical lowercase spelling without imposing a version or variant.
func ValidUUID(id string) bool {
	return len(id) == 36 && id[8] == '-' && id[13] == '-' && id[18] == '-' && id[23] == '-' &&
		strings.Count(id, "-") == 4 && strings.Trim(id, "0123456789abcdef-") == ""
}

type PeerForeground struct {
	Provider      string `json:"provider"`
	PID           int64  `json:"pid"`
	StartIdentity string `json:"startIdentity"`
}

func ValidPeerForeground(foreground PeerForeground) bool {
	return (foreground.Provider == "Codex" || foreground.Provider == "Claude") &&
		foreground.PID > 0 && foreground.StartIdentity != "" && len(foreground.StartIdentity) <= 20 &&
		strings.Trim(foreground.StartIdentity, "0123456789") == ""
}

type PeerAddress struct {
	Sender string `json:"sender"`
	Digest string `json:"digest"`
}
