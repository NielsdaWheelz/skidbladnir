package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

var (
	ErrLayoutInvalid = errors.New("invalid project or worktree layout command")
	ErrLayoutChanged = errors.New("the selected project command or its approval changed")
)

func layoutDigest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// Resolve and read through the same worker that plans the checkout. The raw
// declaration has no authority until its digest matches the paired owner's grant.
func (m *Manager) projectLayout(ctx context.Context, cwd string) (api.WorktreeLayout, error) {
	var layout api.WorktreeLayout
	command := exec.CommandContext(ctx, m.workerExecutable, "--inspect-worktree-layout", "--cwd", cwd)
	command.WaitDelay = time.Second
	out, err := command.Output()
	if err != nil {
		return layout, err
	}
	if len(out) > 256<<10 || strictjson.Decode(out, &layout) != nil || !filepath.IsAbs(layout.Project) ||
		layout.Commands == nil || len(layout.Commands) > 2 || len(layout.StaleGrants) != 0 ||
		(layout.Problem != "" && (layout.Problem != "invalid_project_worktree_layout" || len(layout.Commands) != 0)) {
		return layout, errors.New("invalid worktree layout response from worker")
	}
	return layout, nil
}

// WorktreeLayout shares the allocation/removal lock with the command consumer.
// A grant binds the canonical project, command kind and exact UTF-8 command.
func (m *Manager) WorktreeLayout(ctx context.Context, verb string, selection api.WorktreeLayoutSelection) (api.WorktreeLayout, error) {
	var empty api.WorktreeLayout
	if !filepath.IsAbs(selection.Project) {
		return empty, ErrLayoutInvalid
	}
	info, err := os.Stat(selection.Project)
	if err != nil {
		return empty, err
	}
	if !info.IsDir() {
		return empty, ErrLayoutInvalid
	}
	results := managedworker.ResultDirectory(filepath.Dir(m.recovery.path))
	if verb != "inspect" {
		if !selection.ValidMutation(verb) {
			return empty, ErrLayoutInvalid
		}
		lock, err := privatefile.Lock(ctx, filepath.Join(results, "worktree-operations.lock"))
		if err != nil {
			return empty, err
		}
		defer lock.Close()
	}
	layout, err := m.projectLayout(ctx, selection.Project)
	if err != nil {
		return empty, err
	}
	exact, err := filepath.EvalSymlinks(selection.Project)
	if err != nil {
		return empty, err
	}
	if verb == "approve" && selection.Project != layout.Project || verb == "revoke" && selection.Project != exact {
		return empty, ErrLayoutChanged
	}
	grants, err := readLayoutGrants(results, layout.Project)
	if err != nil {
		return empty, err
	}
	// A nested project's old grants remain visible after the project definition
	// disappears and the worker starts resolving its cwd to an enclosing repo.
	nested := map[string]string{}
	if exact != layout.Project {
		nested, err = readLayoutGrants(results, exact)
		if err != nil {
			return empty, err
		}
	}
	selected, owner := grants, layout.Project
	if verb == "revoke" && exact != layout.Project {
		selected, owner = nested, exact
	}
	digest := selection.SHA256
	if selection.Command != "" {
		digest = layoutDigest(selection.Command)
	}
	switch verb {
	case "approve":
		matched := false
		for _, command := range layout.Commands {
			if command.Kind == selection.Kind && command.Command == selection.Command {
				matched = true
			}
		}
		if !matched {
			return empty, ErrLayoutChanged
		}
		selected[selection.Kind] = digest
	case "revoke":
		if current := selected[selection.Kind]; current != "" && current != digest {
			return empty, ErrLayoutChanged
		}
		delete(selected, selection.Kind)
	}
	if verb != "inspect" {
		data, err := json.Marshal(selected)
		if err != nil {
			return empty, err
		}
		if err := privatefile.WriteFile(grantsPath(results, owner), data); err != nil {
			return empty, err
		}
	}
	for i, command := range layout.Commands {
		if grants[command.Kind] == command.SHA256 {
			layout.Commands[i].Approved = true
			delete(grants, command.Kind)
		}
	}
	for _, kind := range []string{"create", "remove"} {
		if digest := grants[kind]; digest != "" {
			layout.StaleGrants = append(layout.StaleGrants, api.WorktreeLayoutGrant{Project: layout.Project, Kind: kind, SHA256: digest})
		}
		if digest := nested[kind]; digest != "" {
			layout.StaleGrants = append(layout.StaleGrants, api.WorktreeLayoutGrant{Project: exact, Kind: kind, SHA256: digest})
		}
	}
	return layout, nil
}

func grantsPath(results, project string) string {
	return filepath.Join(results, "layout-approvals", layoutDigest(project)+".json")
}

func readLayoutGrants(results, project string) (map[string]string, error) {
	grants := map[string]string{}
	data, err := privatefile.Read(grantsPath(results, project), 8192)
	if errors.Is(err, os.ErrNotExist) {
		return grants, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &grants); err != nil || grants == nil {
		return nil, errors.New("invalid stored worktree layout approvals")
	}
	return grants, nil
}
