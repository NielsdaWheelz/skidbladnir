package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
)

var ErrProjectAction = errors.New("project action selection is unavailable")

// The gateway resolves the thread. Clients may compare their inspected project,
// but cannot substitute a caller-selected working directory or terminal server.
func (m *Manager) ProjectActions(ctx context.Context, thread, op string, req api.ProjectActionRequest) (api.ProjectActions, error) {
	var view api.ProjectActions
	if err := m.acquire(ctx); err != nil {
		return view, err
	}
	defer m.release()
	owner, err := m.CurrentConversation(ctx, thread)
	if err != nil {
		return view, err
	}
	if err := m.projectActionCommand(ctx, owner, op, req, &view); err != nil {
		return view, err
	}
	return view, nil
}

func (m *Manager) projectActionCommand(ctx context.Context, owner ConversationDescriptor, op string, request any, output any) error {
	results := managedworker.ResultDirectory(filepath.Dir(m.recovery.path))
	cmd := exec.CommandContext(ctx, m.workerExecutable, "--project-actions", results, owner.Thread, owner.CWD, op)
	cmd.Env = append(os.Environ(), "SKID_PROJECT_TERMINAL="+m.projectTerminalHost())
	data, err := json.Marshal(request)
	if err != nil {
		return err
	}
	cmd.Stdin = bytes.NewReader(data)
	cmd.WaitDelay = time.Second
	raw, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 2 {
			return errors.Join(ErrProjectAction, errors.New(string(bytes.TrimSpace(exit.Stderr))))
		}
		return errors.Join(errors.New("project action host response unavailable"), err)
	}
	return json.Unmarshal(raw, output)
}

func (m *Manager) projectTerminalHost() string {
	host := m.tmux.WithShell(m.settings.Load().shellPath).ProjectTerminalHost(m.admittedServer())
	data, _ := json.Marshal(host)
	return string(data)
}
