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
	Outcome TerminalListenerOutcome `json:"outcome"`
	Rows    []TerminalListener      `json:"rows,omitempty"`
	Refusal string                  `json:"refusal,omitempty"`
}

type TerminalListenerOutcome string

const (
	TerminalListenersListed TerminalListenerOutcome = "listed"
	// TerminalStopRequested acknowledges signal delivery, not process exit.
	TerminalStopRequested   TerminalListenerOutcome = "stop_requested"
	TerminalListenerRefused TerminalListenerOutcome = "refused"
)
