package api

// TerminalListener describes a TCP socket observed under one pinned shell.
// Identity is regenerated from the shell, process birth and socket lifetime.
type TerminalListener struct {
	Port     int    `json:"port"`
	PID      int    `json:"pid"`
	Address  string `json:"address"`
	Command  string `json:"command"`
	Identity string `json:"identity"`
	Refusal  string `json:"refusal,omitempty"`
}

type TerminalListeners struct {
	Rows   []TerminalListener `json:"rows,omitempty"`
	Notice string             `json:"notice,omitempty"`
}
