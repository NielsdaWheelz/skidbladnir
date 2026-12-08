package sessions

import (
	"context"

	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
)

// Darwin associates flock with the file description. An open vnode in this
// process and a busy lock in this home cannot identify which process won.
func (m *Manager) codexResumeOwner(context.Context, processinfo.Observation, string, string) (bool, bool) {
	return false, false
}
