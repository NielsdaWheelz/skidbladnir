package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

var (
	ErrRetainedUnavailable      = errors.New("the selected profile's retained conversations are unavailable")
	errAccountCommandNotStarted = fmt.Errorf("%w: account control did not start", ErrRetainedUnavailable)
	errRetainedChanged          = errors.New("the saved conversation changed or is unavailable. choose it again")
)

func (manager *Manager) AgentConversations(ctx context.Context, request api.AgentConversationsRequest) (api.AgentConversationPage, error) {
	profile, found := manager.Profile(agentruntime.ProfileKey(request.Profile))
	if !found || profile.Provider == "" {
		return api.AgentConversationPage{}, ErrRetainedUnavailable
	}
	if request.CWD != "" {
		cwd, err := manager.workdir.ParseStart(request.CWD)
		if err != nil {
			return api.AgentConversationPage{}, err
		}
		cwd, err = filepath.EvalSymlinks(cwd)
		if err != nil || workdir.CheckStart(cwd) != nil {
			return api.AgentConversationPage{}, workdir.Unavailable
		}
		request.CWD = cwd
	}
	return manager.readAgentConversations(ctx, profile, request.CWD, request.Query, "")
}

// The router checks the enrolled profile/executable pair. The read then runs
// that worker with one account home and no inherited authorization variables.
func (manager *Manager) readAgentConversations(ctx context.Context, profile agentruntime.Profile, cwd, query, thread string) (api.AgentConversationPage, error) {
	var page api.AgentConversationPage
	if err := manager.retainedCommand(ctx, profile, "", "", []string{"--cwd", cwd, "--query=" + query, "--thread", thread}, &page); err != nil ||
		page.Conversations == nil || len(page.Conversations) > 60 {
		return api.AgentConversationPage{}, ErrRetainedUnavailable
	}
	account := profile
	if profile.AuthHome != "" {
		account.Home = profile.AuthHome
	}
	scope, err := agentruntime.AccountScope(account)
	if err != nil {
		return api.AgentConversationPage{}, ErrRetainedUnavailable
	}
	seen := make(map[string]bool, len(page.Conversations))
	for _, row := range page.Conversations {
		ident := row.Conversation
		if !validRetainedRow(row, profile.Provider, scope) || seen[ident.Thread] ||
			thread != "" && ident.Thread != thread || cwd != "" && cwd != row.CWD {
			return api.AgentConversationPage{}, ErrRetainedUnavailable
		}
		seen[ident.Thread] = true
	}
	return page, nil
}

func validRetainedRow(row api.AgentConversationRow, provider agentruntime.Provider, scope string) bool {
	if !row.Conversation.MatchesAccount(provider.String(), scope) || !api.ValidUUID(row.Conversation.Thread) ||
		!validWorkspacePath(row.CWD) || !validPinOperation(row, provider) ||
		row.Archived && provider != agentruntime.ProviderCodex || row.DeleteArchived && !row.Archived ||
		len(row.ReadRevision) > 256 || strings.ContainsFunc(row.ReadRevision, displaytext.IsControl) {
		return false
	}
	for _, text := range []string{row.Name, row.Project, row.Tag} {
		if len(text) > 480 || strings.ContainsFunc(text, displaytext.IsControl) {
			return false
		}
	}
	_, err := time.Parse(time.RFC3339, row.UpdatedAt)
	return err == nil
}

func validPinOperation(row api.AgentConversationRow, provider agentruntime.Provider) bool {
	if row.PinOperation == "" {
		return true
	}
	return provider == agentruntime.ProviderCodex && !row.Archived && row.Pinned != nil &&
		((*row.Pinned && row.PinOperation == "thread.unpin") || (!*row.Pinned && row.PinOperation == "thread.pin"))
}

// The profile router resolves the enrolled pair. Only the named account and
// common process environment reach the short-lived metadata connection.
func (manager *Manager) retainedCommand(ctx context.Context, profile agentruntime.Profile, operation, expectedAccount string, args []string, output any, files ...*os.File) error {
	return manager.accountCommand(ctx, profile, "--list-conversations", operation, expectedAccount, args, output, files...)
}

func (manager *Manager) accountCommand(ctx context.Context, profile agentruntime.Profile, mode, operation, expectedAccount string, args []string, output any, files ...*os.File) error {
	account := profile
	if profile.AuthHome != "" {
		account.Home = profile.AuthHome
	}
	scope, err := agentruntime.AccountScope(account)
	if err != nil || expectedAccount != "" && expectedAccount != scope {
		return errAccountCommandNotStarted
	}
	var options []string
	if operation != "" {
		options = []string{"--account-operation", operation}
	}
	resolved, err := manager.qualifiedProfile(ctx, profile, false, options)
	if err != nil {
		if operation != "" {
			return errAccountOperationUnqualified
		}
		return errAccountCommandNotStarted
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	argv := []string{mode, strings.ToLower(profile.Provider.String()), "--account-home", account.Home,
		"--expected-account", scope, "--executable", resolved[0]}
	command := exec.CommandContext(ctx, resolved[1], append(argv, args...)...)
	command.ExtraFiles = files
	command.WaitDelay = time.Second
	owner, err := manager.workdir.ParseStart("~")
	if err != nil {
		return errAccountCommandNotStarted
	}
	owner, err = filepath.EvalSymlinks(owner)
	if err != nil {
		return errAccountCommandNotStarted
	}
	command.Env = []string{"HOME=" + owner}
	for _, key := range []string{"PATH", "USER", "LOGNAME", "LANG", "LC_ALL", "TMPDIR"} {
		if value, found := os.LookupEnv(key); found {
			command.Env = append(command.Env, key+"="+value)
		}
	}
	data, err := command.Output()
	if err != nil && command.Process == nil {
		return errAccountCommandNotStarted
	}
	if err != nil || len(data) > 256<<10 || json.Unmarshal(data, output) != nil {
		return ErrRetainedUnavailable
	}
	current, found := manager.Profile(profile.Key)
	observed, err := agentruntime.AccountScope(account)
	if !found || current != profile || err != nil || observed != scope {
		return ErrRetainedUnavailable
	}
	return nil
}

func (manager *Manager) checkRetainedSelection(ctx context.Context, profile agentruntime.Profile, cwd string, request api.AgentLaunchRequest) error {
	if request.Conversation == nil || !api.ValidUUID(request.Conversation.Thread) ||
		request.ExpectedAccount != request.Conversation.Account || cwd != request.CWD {
		return errRetainedChanged
	}
	page, err := manager.readAgentConversations(ctx, profile, cwd, "", request.Conversation.Thread)
	if err != nil || len(page.Conversations) != 1 || page.Truncated {
		return errRetainedChanged
	}
	row := page.Conversations[0]
	if row.Conversation != *request.Conversation || row.Archived != request.RestoreArchive {
		return errRetainedChanged
	}
	return nil
}

// Read the already provisioned local T3 shell, even when it has no open Skid pane.
// The worker checks the source's permitted environments before reading any titles.
func (manager *Manager) HostThreadReferences(ctx context.Context, query api.HostThreadReferenceQuery) (api.HostThreadReferences, error) {
	var out api.HostThreadReferences
	data, err := json.Marshal(query)
	if err != nil {
		return out, err
	}
	command := exec.CommandContext(ctx, manager.workerExecutable, "--t3-reference-catalog", filepath.Join(filepath.Dir(manager.recovery.path), "t3"))
	command.Stdin = bytes.NewReader(data)
	command.WaitDelay = time.Second
	data, err = command.Output()
	if err != nil || len(data) > 256<<10 || json.Unmarshal(data, &out) != nil || out.Threads == nil || len(out.Threads) > 50 {
		return api.HostThreadReferences{}, ErrRetainedUnavailable
	}
	out.Machine = manager.recovery.machine.String()
	return out, nil
}
