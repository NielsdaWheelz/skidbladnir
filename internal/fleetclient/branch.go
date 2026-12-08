package fleetclient

import "github.com/NielsdaWheelz/skidbladnir/internal/api"

// ClosePlan supplies the browser's human-facing names in display order.
type ClosePlan struct {
	Targets      []CloseTarget
	TerminalOnly bool
}

type CloseTarget struct {
	Ref     Reference          `json:"ref"`
	Name    string             `json:"name"`
	Label   string             `json:"machine"`
	Managed api.PeerForeground `json:"-"` // Per-target preview and dispatch choice.
}

func (target CloseTarget) WillInterrupt(terminalOnly bool) bool {
	return !terminalOnly && target.Managed.PID == 0
}

type CloseOutcome struct {
	CloseTarget
	Terminal  string `json:"terminal"`
	Interrupt string `json:"interrupt"`
	// Attempt retains local execution facts that the CLI's effect receipt does not carry.
	Attempt string `json:"-"`
}

type FenceReleaseFailure struct {
	CloseTarget
	Failure *Failure `json:"failure"`
}

type CloseReport struct {
	TerminalOnly   bool                  `json:"terminalOnly"`
	Proposed       []CloseTarget         `json:"proposed,omitempty"`
	Targets        []CloseOutcome        `json:"targets,omitempty"`
	Failure        *Failure              `json:"failure,omitempty"`
	CleanupFailure *Failure              `json:"cleanupFailure,omitempty"`
	FenceFailures  []FenceReleaseFailure `json:"fenceFailures,omitempty"`
}

// Complete reports whether every requested effect, including cleanup, is confirmed.
func (report CloseReport) Complete() bool {
	if len(report.Targets) == 0 || report.Failure != nil || report.CleanupFailure != nil || len(report.FenceFailures) != 0 {
		return false
	}
	for _, target := range report.Targets {
		if target.Terminal != "closed" || target.WillInterrupt(report.TerminalOnly) && target.Interrupt != "written" {
			return false
		}
	}
	return true
}
