package sessions

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

func validGitOID(oid string) bool {
	return (len(oid) == 40 || len(oid) == 64) && strings.Trim(oid, "0123456789abcdef") == ""
}

var ErrWorktreeAccountChanged = errors.New("the selected worktree account changed")

func (manager *Manager) AgentWorktrees(ctx context.Context, input api.AgentWorktreesRequest) (api.AgentWorktreePage, error) {
	var page api.AgentWorktreePage
	if input.Profile == "" || !api.ValidSHA256(input.Account) || input.CWD == "" ||
		input.After != "" && !validWorkspacePath(input.After) ||
		input.InspectBaseRef != nil && (input.After != "" || *input.InspectBaseRef != "" && (!validLaunchOption(*input.InspectBaseRef, 255) || strings.HasPrefix(*input.InspectBaseRef, "-"))) {
		return page, workdir.Invalid
	}
	profile, found := manager.Profile(agentruntime.ProfileKey(input.Profile))
	if !found || profile.Provider == "" {
		return page, ErrRetainedUnavailable
	}
	account := profile
	if profile.AuthHome != "" {
		account.Home = profile.AuthHome
	}
	scope, err := agentruntime.AccountScope(account)
	if err != nil || scope != input.Account {
		return page, ErrWorktreeAccountChanged
	}
	cwd, err := manager.workdir.ParseStart(input.CWD)
	if err != nil {
		return page, err
	}
	cwd, err = filepath.EvalSymlinks(cwd)
	if err != nil || workdir.CheckStart(cwd) != nil {
		return page, workdir.Unavailable
	}
	args := []string{"--worktrees", "--cwd", cwd, "--after", input.After}
	if input.InspectBaseRef != nil {
		args = append(args, "--inspect-base-ref="+*input.InspectBaseRef)
	}
	if err = manager.retainedCommand(ctx, profile, "worktree.list", scope, args, &page); err != nil ||
		page.Account != scope || page.CWD != cwd || page.Worktrees == nil || len(page.Worktrees) > 24 {
		return api.AgentWorktreePage{}, ErrRetainedUnavailable
	}
	if input.InspectBaseRef != nil {
		p := page.Project
		if p == nil || p.Root != cwd || page.Next != "" || len(page.Worktrees) != 0 ||
			p.Head != "" && !validGitOID(p.Head) || p.BaseOID != "" && (!validGitOID(p.BaseOID) || p.Head == "" || p.BaseRef == "") ||
			p.BaseRef != "" && ((*input.InspectBaseRef != "" && p.BaseRef != *input.InspectBaseRef) || (*input.InspectBaseRef == "" && p.BaseRef != p.Branch)) {
			return api.AgentWorktreePage{}, ErrRetainedUnavailable
		}
	}
	previous := input.After
	for _, row := range page.Worktrees {
		if !validWorkspacePath(row.Root) || row.Root <= previous ||
			!validGitOID(row.Head) {
			return api.AgentWorktreePage{}, ErrRetainedUnavailable
		}
		switch row.State {
		case "unowned", "unavailable":
			if row.Owner != nil {
				return api.AgentWorktreePage{}, ErrRetainedUnavailable
			}
		case "archived", "resumable":
			if row.Owner == nil || row.Owner.Archived != (row.State == "archived") ||
				!validRetainedRow(*row.Owner, profile.Provider, scope) {
				return api.AgentWorktreePage{}, ErrRetainedUnavailable
			}
		default:
			return api.AgentWorktreePage{}, ErrRetainedUnavailable
		}
		if row.Registration != "" && (!api.ValidWorktreeRegistration(row.Registration) || row.State == "unavailable") {
			return api.AgentWorktreePage{}, ErrRetainedUnavailable
		}
		previous = row.Root
	}
	if page.Next != "" && (len(page.Worktrees) != 24 || page.Next != previous) {
		return api.AgentWorktreePage{}, ErrRetainedUnavailable
	}
	return page, nil
}
