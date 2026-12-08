package api

import "time"

const (
	CurrentPageRows  = 128
	CurrentPageBytes = 1 << 20
)

type CurrentRevision struct {
	Epoch    string `json:"epoch"`
	Revision uint64 `json:"revision"`
}

// CurrentRow is a last observation. Its target still requires exact admission.
type CurrentRow struct {
	Target           LiveTarget      `json:"target"`
	Name             string          `json:"name"`
	Group            string          `json:"group,omitempty"`
	Workspace        string          `json:"workspace,omitempty"`
	Status           *TerminalStatus `json:"status,omitempty"`
	ObservedAt       time.Time       `json:"observed_at"`
	Display          *Session        `json:"display,omitempty"` // cached metadata, never an admission witness
	ManagedAgent     *Agent          `json:"agent,omitempty"`   // observed writer, outside the durable display
	Parent           *LiveTarget     `json:"parent,omitempty"`
	ParentRevision   string          `json:"parentRevision,omitempty"`
	ParentUnresolved bool            `json:"parentUnresolved,omitempty"`
}

type CurrentPage struct {
	CurrentRevision
	ObservedAt time.Time         `json:"observed_at"`
	ExpiresAt  time.Time         `json:"expires_at"`
	Rows       []CurrentRow      `json:"rows"`
	Next       string            `json:"next,omitempty"`
	Authority  *HostCapabilities `json:"authority,omitempty"` // first page only
	Profiles   []Profile         `json:"profiles,omitempty"`  // loaded host settings, first page only
}
