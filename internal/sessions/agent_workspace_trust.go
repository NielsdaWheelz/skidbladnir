package sessions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

var (
	ErrWorkspaceTrustInvalid     = errors.New("invalid workspace trust selection")
	ErrWorkspaceTrustConflict    = errors.New("this decision id belongs to another workspace trust selection")
	ErrWorkspaceTrustUnavailable = errors.New("the native account's workspace trust is unavailable")
)

func validTrustTarget(t api.AgentWorkspaceTrustTarget, id string) bool {
	if t.Profile == "" || t.Provider != "Claude" || !api.ValidSHA256(t.Account) || !validWorkspacePath(t.CWD) || !validWorkspacePath(t.Root) {
		return false
	}
	switch t.Scope {
	case "project":
		return t.LaunchID == "" || t.CWD == t.Root && api.ValidUUID(t.LaunchID) && (id == "" || id == t.LaunchID)
	case "session":
		return t.CWD == t.Root && (t.LaunchID == "" && id == "" || api.ValidUUID(t.LaunchID) && (id == "" || id == t.LaunchID))
	default:
		return false
	}
}

func (manager *Manager) trustPath(id string) string {
	return filepath.Join(filepath.Dir(manager.recovery.path), "agent-workspace-trust", id+".json")
}

func (manager *Manager) readTrust(id string) (api.AgentWorkspaceTrustReceipt, error) {
	var receipt api.AgentWorkspaceTrustReceipt
	if !api.ValidUUID(id) {
		return receipt, ErrWorkspaceTrustInvalid
	}
	data, err := privatefile.Read(manager.trustPath(id), 1<<16)
	if err != nil {
		return receipt, err
	}
	if strictjson.Decode(data, &receipt) != nil || receipt.ID != id || !validTrustTarget(receipt.Target(), id) {
		return receipt, errors.New("invalid saved workspace trust decision")
	}
	switch receipt.State {
	case "applied", "observed", "refused", "unknown":
		return receipt, nil
	default:
		return receipt, errors.New("invalid saved workspace trust outcome")
	}
}

func (manager *Manager) storeTrust(receipt api.AgentWorkspaceTrustReceipt) (api.AgentWorkspaceTrustReceipt, error) {
	data, err := api.EncodeJSON(receipt)
	if err == nil {
		err = privatefile.WriteFile(manager.trustPath(receipt.ID), data)
	}
	return receipt, err
}

type nativeTrust struct {
	CWD, Root, Scope, State, Reason, TrustedBy string
}

func (manager *Manager) inspectTrust(ctx context.Context, input api.AgentWorkspaceTrustInspect, operation string) (api.AgentWorkspaceTrustView, agentruntime.Profile, error) {
	var view api.AgentWorkspaceTrustView
	profile, ok := manager.Profile(agentruntime.ProfileKey(input.Profile))
	if !ok || profile.Provider != agentruntime.ProviderClaude || input.Profile == "" || (input.CWD == "") != input.Scratch ||
		input.Scratch && !api.ValidUUID(input.LaunchID) ||
		input.LaunchID != "" && !api.ValidUUID(input.LaunchID) {
		return view, profile, ErrWorkspaceTrustInvalid
	}
	var cwd string
	var err error
	if input.Scratch {
		cwd, err = manager.scratchPath(input.LaunchID)
	} else {
		cwd, err = manager.workdir.ParseStart(input.CWD)
		if err != nil {
			return view, profile, ErrWorkspaceTrustInvalid
		}
		cwd, err = filepath.EvalSymlinks(cwd)
	}
	if err != nil {
		return view, profile, ErrWorkspaceTrustUnavailable
	}
	args := []string{"--cwd", cwd}
	if input.Scratch {
		args = append(args, "--planned-scratch")
	}
	var row nativeTrust
	account, err := agentruntime.AccountScope(profile)
	if err != nil || manager.accountCommand(ctx, profile, "--workspace-trust", operation, account, args, &row) != nil {
		return view, profile, ErrWorkspaceTrustUnavailable
	}
	view = api.AgentWorkspaceTrustView{
		Profile: input.Profile, Provider: "Claude", Account: account, CWD: row.CWD, Root: row.Root, Scope: row.Scope,
		State: row.State, TrustedBy: row.TrustedBy}
	if row.Scope == "session" || input.Scratch {
		view.LaunchID = input.LaunchID
	}
	if row.CWD != cwd || !validTrustTarget(view.Target(), "") || row.State != "trusted" && row.State != "needs_approval" ||
		input.Scratch && row.Scope != "project" ||
		(row.Scope == "project" && row.State == "trusted") != (row.TrustedBy != "") ||
		row.TrustedBy != "" && !validWorkspacePath(row.TrustedBy) {
		return api.AgentWorkspaceTrustView{}, profile, ErrWorkspaceTrustUnavailable
	}
	if view.Scope == "session" && view.LaunchID != "" {
		receipt, err := manager.readTrust(view.LaunchID)
		if err == nil && receipt.Target() == view.Target() && receipt.State == "applied" {
			view.State = "trusted"
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return view, profile, err
		}
	}
	return view, profile, nil
}

func (manager *Manager) InspectWorkspaceTrust(ctx context.Context, input api.AgentWorkspaceTrustInspect) (api.AgentWorkspaceTrustView, error) {
	view, _, err := manager.inspectTrust(ctx, input, "")
	return view, err
}

func (manager *Manager) InspectWorktreeTrust(ctx context.Context, input api.AgentWorktreeTrustInspect) (api.AgentWorktreeTrustView, error) {
	var result api.AgentWorktreeTrustView
	profile, ok := manager.Profile(agentruntime.ProfileKey(input.Profile))
	if !ok || profile.Provider != agentruntime.ProviderClaude || !api.ValidSHA256(input.Account) ||
		!api.ValidUUID(input.LaunchID) || len(input.Repositories) > 128 || !validAdditionalDirectories(input.Repositories) {
		return result, ErrWorkspaceTrustInvalid
	}
	cwd, err := manager.workdir.ParseStart(input.CWD)
	if err != nil {
		return result, ErrWorkspaceTrustInvalid
	}
	cwd, err = filepath.EvalSymlinks(cwd)
	if err != nil {
		return result, ErrWorkspaceTrustUnavailable
	}
	args := []string{"--cwd", cwd, "--worktree-results", managedworker.ResultDirectory(filepath.Dir(manager.recovery.path))}
	if input.Repositories != nil && len(input.Repositories) == 0 {
		args = append(args, "--no-repos")
	}
	for i, path := range input.Repositories {
		if slices.Contains(input.Repositories[:i], path) {
			return result, ErrWorkspaceTrustInvalid
		}
		args = append(args, "--repo", path)
	}
	var rows []nativeTrust
	if err := manager.accountCommand(ctx, profile, "--workspace-trust", "", input.Account, args, &rows); err != nil || rows == nil || len(rows) > 129 {
		return result, ErrWorkspaceTrustUnavailable
	}
	result.LaunchID = input.LaunchID
	result.Roots = make([]api.AgentWorkspaceTrustView, 0, len(rows))
	for _, row := range rows {
		view := api.AgentWorkspaceTrustView{Profile: input.Profile, Provider: "Claude", Account: input.Account,
			CWD: row.CWD, Root: row.Root, Scope: row.Scope, State: row.State, TrustedBy: row.TrustedBy}
		if !validTrustTarget(view.Target(), "") || row.Scope != "project" || row.State != "trusted" && row.State != "needs_approval" ||
			row.State == "trusted" && row.TrustedBy != row.Root || row.State == "needs_approval" && row.TrustedBy != "" ||
			row.CWD != row.Root ||
			slices.ContainsFunc(result.Roots, func(prior api.AgentWorkspaceTrustView) bool { return prior.Root == row.Root }) {
			return api.AgentWorktreeTrustView{}, ErrWorkspaceTrustUnavailable
		}
		result.Roots = append(result.Roots, view)
	}
	return result, nil
}

func trustInspection(target api.AgentWorkspaceTrustTarget) api.AgentWorkspaceTrustInspect {
	selection := api.AgentWorkspaceTrustInspect{Profile: target.Profile, CWD: target.CWD, LaunchID: target.LaunchID}
	if target.Scope == "project" && target.LaunchID != "" {
		selection.CWD, selection.Scratch = "", true
	}
	return selection
}

// A saved grant below a repository root can admit this working directory
// without covering the root named by an explicit decision.
func coversWorkspaceRoot(view api.AgentWorkspaceTrustView) bool {
	return view.State == "trusted" && (view.CWD == view.Root || view.TrustedBy == view.Root)
}

func (manager *Manager) GrantWorkspaceTrust(ctx context.Context, id string, input api.AgentWorkspaceTrustGrant) (api.AgentWorkspaceTrustReceipt, error) {
	target := input.Target()
	result := target.WithOutcome(id, "refused")
	if !api.ValidUUID(id) || !validTrustTarget(target, id) {
		return result, ErrWorkspaceTrustInvalid
	}
	if input.SessionProtocol != api.ManagedSessionProtocol {
		return result, ErrAgentLaunchProtocol
	}
	if err := manager.acquire(ctx); err != nil {
		return result, err
	}
	defer manager.release()
	existing, err := manager.readTrust(id)
	if err == nil {
		if existing.Target() != target {
			return result, ErrWorkspaceTrustConflict
		}
		return manager.observeTrust(ctx, existing)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	if manager.InstalledSessionProtocol(ctx) != api.ManagedSessionProtocol {
		return result, ErrAgentLaunchProtocol
	}
	selection := trustInspection(target)
	view, profile, err := manager.inspectTrust(ctx, selection, "workspace.trust")
	if err != nil {
		if errors.Is(err, ErrWorkspaceTrustUnavailable) || errors.Is(err, ErrWorkspaceTrustInvalid) {
			result.Reason = "workspace_inspection_failed"
			return manager.storeTrust(result)
		}
		return result, err
	}
	if view.Target() != target {
		result.Reason = "workspace_selection_changed"
		return manager.storeTrust(result)
	}
	if target.LaunchID != "" {
		_, err := manager.readBirth(id)
		if errors.Is(err, os.ErrNotExist) {
			_, err = os.Lstat(manager.launchSelectionPath(id))
		}
		if err == nil {
			result.Reason = "launch_id_already_used"
			return manager.storeTrust(result)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return result, err
		}
		if target.Scope == "session" {
			result.State = "applied"
			return manager.storeTrust(result)
		}
	}
	if coversWorkspaceRoot(view) {
		result.State = "observed"
		result.TrustedBy = view.TrustedBy
		return manager.storeTrust(result)
	}
	// This claim precedes all account writes. A later call may only observe.
	result.State = "unknown"
	if _, err := manager.storeTrust(result); err != nil {
		return result, err
	}
	if selection.Scratch {
		// Opening the native grant needs a real cwd. Only the admitted
		// approval allocates it, after the exact read-only recheck above.
		if _, err := manager.newScratch(id, target.CWD); err != nil {
			result.State, result.Reason = "refused", "workspace_selection_changed"
			return manager.storeTrust(result)
		}
	}
	var effect nativeTrust
	err = manager.accountCommand(ctx, profile, "--workspace-trust", "workspace.trust", target.Account, []string{"--cwd", target.CWD, "--grant", target.Root}, &effect)
	if errors.Is(err, errAccountOperationUnqualified) || errors.Is(err, errAccountCommandNotStarted) {
		result.State, result.Reason = "refused", "workspace_inspection_failed"
		return manager.storeTrust(result)
	}
	if err != nil || effect.CWD != target.CWD || effect.Root != target.Root || effect.Scope != target.Scope {
		return result, nil
	}
	switch effect.State {
	case "applied", "observed":
		if !validWorkspacePath(effect.TrustedBy) || target.CWD != target.Root && effect.TrustedBy != target.Root {
			return result, nil
		}
		result.State = effect.State
		result.TrustedBy = effect.TrustedBy
	case "refused":
		result.State = effect.State
		switch effect.Reason {
		case "native_workspace_trust_not_recorded", "workspace_selection_changed", "workspace_inspection_failed":
			result.Reason = effect.Reason
		}
	default:
		return result, nil
	}
	return manager.storeTrust(result)
}

func (manager *Manager) observeTrust(ctx context.Context, receipt api.AgentWorkspaceTrustReceipt) (api.AgentWorkspaceTrustReceipt, error) {
	if receipt.State != "unknown" || receipt.Scope != "project" {
		return receipt, nil
	}
	view, _, err := manager.inspectTrust(ctx, trustInspection(receipt.Target()), "")
	if err == nil && view.Target() == receipt.Target() && coversWorkspaceRoot(view) {
		receipt.State = "observed"
		receipt.TrustedBy = view.TrustedBy
		return manager.storeTrust(receipt)
	}
	return receipt, nil
}

func (manager *Manager) ObserveWorkspaceTrust(ctx context.Context, id string) (api.AgentWorkspaceTrustReceipt, error) {
	if err := manager.acquire(ctx); err != nil {
		return api.AgentWorkspaceTrustReceipt{}, err
	}
	defer manager.release()
	r, err := manager.readTrust(id)
	if err != nil {
		return r, err
	}
	return manager.observeTrust(ctx, r)
}
