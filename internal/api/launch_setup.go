package api

import (
	"strings"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

const NativeLaunchSetupQuery = "view=launch-setup"

// NativeLaunchSetup is the setup of one admitted native pane. An omitted
// profile means an ordinary terminal, not an unobserved agent.
type NativeLaunchSetup struct {
	Target   LiveTarget `json:"target" required:"true"`
	CWD      string     `json:"cwd" required:"true"`
	Profile  string     `json:"profile,omitempty"`
	Provider string     `json:"provider,omitempty"`
}

func (setup NativeLaunchSetup) Valid() bool {
	_, native := setup.Target.BindingTarget()
	return native && setup.Target.Address.Valid() && strings.HasPrefix(setup.CWD, "/") && len(setup.CWD) <= 4096 &&
		utf8.ValidString(setup.CWD) && !strings.ContainsFunc(setup.CWD, displaytext.IsControl) &&
		!strings.ContainsFunc(setup.Profile+setup.Provider, displaytext.IsControl) &&
		(setup.Profile != "" || setup.Provider == "")
}
