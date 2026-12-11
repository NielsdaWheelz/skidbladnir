package api

import "encoding/json"

// Edits preserve the exact displayed snapshot, including false lifecycle flags.
type ProjectActionRequest struct {
	CWD      string          `json:"cwd,omitempty"`
	Project  string          `json:"project,omitempty"`
	Action   json.RawMessage `json:"action,omitempty"`
	Previous json.RawMessage `json:"previous,omitempty"`
	ID       string          `json:"id,omitempty"`

	// Empty expects the exclusive hook to be unassigned.
	SetupOwner  *string `json:"setupOwner,omitempty"`
	SettleOwner *string `json:"settleOwner,omitempty"`
}

type ProjectAction struct {
	ID                  string `json:"id,omitempty"`
	Name                string `json:"name"`
	Command             string `json:"command"`
	RunOnWorktreeCreate bool   `json:"runOnWorktreeCreate"`
	Async               bool   `json:"async"`
	RunOnSettle         bool   `json:"runOnSettle"`
	StopOnSettle        bool   `json:"stopOnSettle"`
}

type ProjectActionRun struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	State    string `json:"state"`
	Terminal string `json:"terminal,omitempty"`
	ExitCode *int   `json:"exitCode,omitempty"`
}

type ProjectActions struct {
	Project   string            `json:"project"`
	CWD       string            `json:"cwd"`
	Actions   []ProjectAction   `json:"actions"`
	Available []ProjectAction   `json:"available"`
	Problem   string            `json:"problem,omitempty"`
	Run       *ProjectActionRun `json:"run,omitempty"`
}
