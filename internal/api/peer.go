package api

import "strings"

type PeerForeground struct {
	Provider      string `json:"provider"`
	PID           int64  `json:"pid"`
	StartIdentity string `json:"startIdentity"`
}

func ValidPeerForeground(foreground PeerForeground) bool {
	return (foreground.Provider == "Codex" || foreground.Provider == "Claude" || foreground.Provider == "Antigravity") && foreground.ValidProcess()
}

func (foreground PeerForeground) ValidProcess() bool {
	return foreground.PID > 0 && foreground.StartIdentity != "" && len(foreground.StartIdentity) <= 20 &&
		strings.Trim(foreground.StartIdentity, "0123456789") == ""
}

type PeerAddress struct {
	Sender string `json:"sender"`
	Digest string `json:"digest"`
}
