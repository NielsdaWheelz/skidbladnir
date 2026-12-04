package api

const WorktreeLayoutPath = "/v1/worktree-layout"

type WorktreeLayoutSelection struct {
	Project string `json:"project"`
	Kind    string `json:"kind"`
	Command string `json:"command,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
}

// A revocation may identify either the inspected command or its stored digest.
func (s WorktreeLayoutSelection) ValidMutation(verb string) bool {
	if s.Kind != "create" && s.Kind != "remove" {
		return false
	}
	if s.Command != "" && s.SHA256 == "" {
		return verb == "approve" || verb == "revoke"
	}
	return verb == "revoke" && s.Command == "" && ValidSHA256(s.SHA256)
}

type WorktreeLayoutGrant struct {
	Project string `json:"project"`
	Kind    string `json:"kind"`
	SHA256  string `json:"sha256"`
}

type WorktreeLayoutCommand struct {
	Kind     string `json:"kind"`
	Command  string `json:"command"`
	SHA256   string `json:"sha256"`
	Approved bool   `json:"approved"`
}

type WorktreeLayout struct {
	Project     string                  `json:"project"`
	Commands    []WorktreeLayoutCommand `json:"commands"`
	StaleGrants []WorktreeLayoutGrant   `json:"staleGrants,omitempty"`
	Problem     string                  `json:"problem,omitempty"`
}
