package sessions

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

const catalogReadTimeout = 6 * time.Second

var (
	ErrConversationTransition   = errors.New("the conversation is changing providers")
	ErrRetainedUnavailable      = errors.New("the selected profile's retained conversations are unavailable")
	errConversationMissing      = fmt.Errorf("%w: unknown app conversation", ErrRetainedUnavailable)
	errAccountCommandNotStarted = fmt.Errorf("%w: account control did not start", ErrRetainedUnavailable)
	errRetainedChanged          = errors.New("the saved conversation changed or is unavailable. choose it again")
)

// NativeSavedQuery bounds the catalog's read of the host's own native starts.
type NativeSavedQuery struct {
	Profile     string
	Account     string
	CWD         string
	Query       string
	ClosedOnly  bool
	After       time.Time
	AfterThread string
}

type NativeSavedReader func(context.Context, NativeSavedQuery) ([]api.AgentConversationRow, error)

func (manager *Manager) AgentConversations(ctx context.Context, request api.AgentConversationsRequest, native NativeSavedReader) (api.AgentConversationPage, error) {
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
	if request.View == api.ConversationHistory {
		return manager.historyPage(ctx, profile, request, native)
	}
	page, err := manager.readConversationShelf(ctx, profile, request.CWD, request.Query, "", request.Shelf, request.Move)
	if err != nil {
		return page, err
	}
	return includeNativeSaved(ctx, profile, request, time.Time{}, "", page, native)
}

// Join app-owned native starts into the same history order and page boundary.
// A provider row may name the same conversation through its recorded alias.
func includeNativeSaved(ctx context.Context, profile agentruntime.Profile, in api.AgentConversationsRequest, after time.Time, afterThread string, page api.AgentConversationPage, native NativeSavedReader) (api.AgentConversationPage, error) {
	if profile.Provider != agentruntime.ProviderAntigravity || native == nil || in.Move != nil ||
		in.Shelf != "" && in.Shelf != "active" && in.Shelf != "recent" {
		return page, nil
	}
	account := profile
	if profile.AuthHome != "" {
		account.Home = profile.AuthHome
	}
	scope, err := retainedAccountScope(account)
	if err != nil {
		return api.AgentConversationPage{}, err
	}
	rows, err := native(ctx, NativeSavedQuery{Profile: in.Profile, Account: scope, CWD: in.CWD,
		Query: in.Query, ClosedOnly: in.ClosedOnly, After: after, AfterThread: afterThread})
	if err != nil || len(rows) == 0 {
		return page, err
	}
	index := make(map[string]int, len(page.Conversations))
	for i, row := range page.Conversations {
		index[row.Conversation.Thread] = i
	}
	var added []api.AgentConversationRow
	for _, row := range rows {
		if !validRetainedRow(row, profile.Provider, scope) {
			return api.AgentConversationPage{}, ErrRetainedUnavailable
		}
		if i, exists := index[row.Conversation.Thread]; exists {
			if page.Conversations[i].CWD != row.CWD {
				return api.AgentConversationPage{}, ErrRetainedUnavailable
			}
			page.Conversations[i].NativePrior = row.NativePrior
			continue
		}
		added = append(added, row)
	}
	compare := func(a, b api.AgentConversationRow) int {
		x, _ := time.Parse(time.RFC3339Nano, a.UpdatedAt)
		y, _ := time.Parse(time.RFC3339Nano, b.UpdatedAt)
		if !x.Equal(y) {
			return y.Compare(x)
		}
		return cmp.Compare(a.Conversation.Thread, b.Conversation.Thread)
	}
	if in.Shelf == "active" {
		// Preserve the existing app order, including pinned conversations.
		for _, row := range added {
			at := slices.IndexFunc(page.Conversations, func(existing api.AgentConversationRow) bool {
				return (existing.Pinned == nil || !*existing.Pinned) && compare(row, existing) < 0
			})
			if at < 0 {
				at = len(page.Conversations)
			}
			page.Conversations = slices.Insert(page.Conversations, at, row)
		}
	} else {
		page.Conversations = append(page.Conversations, added...)
		slices.SortStableFunc(page.Conversations, compare)
	}
	page.Truncated = len(page.PartialReasons) == 0 && (page.Truncated || len(page.Conversations) > 60)
	page.Conversations = page.Conversations[:min(60, len(page.Conversations))]
	return page, nil
}

// The router checks the enrolled profile/executable pair. The read then runs
// that worker with one account home and no inherited authorization variables.
func (manager *Manager) readAgentConversations(ctx context.Context, profile agentruntime.Profile, cwd, query, thread string) (api.AgentConversationPage, error) {
	return manager.readConversationShelf(ctx, profile, cwd, query, thread, "", nil)
}
func (manager *Manager) readConversationShelf(ctx context.Context, profile agentruntime.Profile, cwd, query, thread, shelf string, move *api.ConversationMove) (api.AgentConversationPage, error) {
	args := []string{"--cwd", cwd, "--query=" + query, "--thread", thread, "--shelf", shelf}
	if move != nil {
		encoded, err := json.Marshal(move)
		if err != nil {
			return api.AgentConversationPage{}, err
		}
		args = append(args, "--move", string(encoded))
	}
	return manager.retainedPage(ctx, profile, cwd, thread, "", args)
}

func (manager *Manager) retainedPage(ctx context.Context, profile agentruntime.Profile, cwd, thread, expectedAccount string, args []string) (api.AgentConversationPage, error) {
	var page api.AgentConversationPage
	if err := manager.retainedCommand(ctx, profile, "", expectedAccount, args, &page); err != nil {
		return api.AgentConversationPage{}, ErrRetainedUnavailable
	}
	return validateRetainedPage(page, profile, cwd, thread, expectedAccount)
}

func validateRetainedPage(page api.AgentConversationPage, profile agentruntime.Profile, cwd, thread, expectedAccount string) (api.AgentConversationPage, error) {
	if !page.ValidCatalog() {
		return api.AgentConversationPage{}, ErrRetainedUnavailable
	}
	account := profile
	if profile.AuthHome != "" {
		account.Home = profile.AuthHome
	}
	scope, err := retainedAccountScope(account)
	if err != nil || expectedAccount != "" && scope != expectedAccount {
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

func retainedAccountScope(profile agentruntime.Profile) (string, error) {
	if profile.Provider == agentruntime.ProviderAntigravity {
		return agentruntime.ActiveAntigravityScope(profile)
	}
	return agentruntime.AccountScope(profile)
}

func validRetainedRow(row api.AgentConversationRow, provider agentruntime.Provider, scope string) bool {
	if !row.Conversation.MatchesAccount(provider.String(), scope) || !api.ValidUUID(row.Conversation.Thread) ||
		row.NativePrior != nil && (provider != agentruntime.ProviderAntigravity || !row.NativePrior.Valid()) ||
		!validWorkspacePath(row.CWD) || !validPinOperation(row, provider) ||
		row.Archived && provider != agentruntime.ProviderCodex && (row.Lifecycle == nil || row.Lifecycle.State != "archived") ||
		row.NativeArchived && (!row.Archived || provider != agentruntime.ProviderCodex) ||
		row.ArchivedDeleteRoot != "" && (!row.NativeArchived || !api.ValidUUID(row.ArchivedDeleteRoot)) ||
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
	if row.Archived || row.Pinned == nil {
		return false
	}
	requested := "pin"
	if *row.Pinned {
		requested = "unpin"
	}
	return row.PinOperation == "app."+requested || provider == agentruntime.ProviderCodex && row.PinOperation == "thread."+requested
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
	scopeFor := agentruntime.AccountScope
	if mode == "--list-conversations" && operation == "" {
		scopeFor = retainedAccountScope
	}
	scope, err := scopeFor(account)
	if err != nil || expectedAccount != "" && expectedAccount != scope {
		return errAccountCommandNotStarted
	}
	worker := manager.workerExecutable
	provider := strings.ToLower(profile.Provider.String())
	recoveryTitle := mode == "--list-conversations" && operation == "" && profile.Provider == agentruntime.ProviderCodex &&
		len(args) > 0 && strings.HasPrefix(args[0], "--recovery-title=")
	var argv []string
	if operation == "worktree.handoff" || operation == "worktree.list" || operation == "worktree.remove" {
		results := managedworker.ResultDirectory(filepath.Dir(manager.recovery.path))
		argv = []string{"--managed-worktrees", results, provider, "--account-home", account.Home, "--expected-account", scope}
		if operation == "worktree.handoff" {
			argv[0] = "--managed-worktree-handoff"
		}
	} else {
		var options []string
		if operation != "" {
			options = []string{"--account-operation", operation}
		} else if recoveryTitle {
			options = []string{"--recovery-title-reader"}
		} else if mode == "--list-conversations" && profile.Provider == agentruntime.ProviderAntigravity {
			options = []string{"--agy-active"}
		}
		resolved, err := manager.qualifiedProfile(ctx, profile, false, options)
		if err != nil {
			if operation != "" {
				return errAccountOperationUnqualified
			}
			return errAccountCommandNotStarted
		}
		worker = resolved[1]
		argv = []string{mode, provider, "--account-home", account.Home, "--expected-account", scope, "--executable", resolved[0]}
		if mode == "--list-conversations" {
			argv = append(argv, "--results", managedworker.ResultDirectory(filepath.Dir(manager.recovery.path)), "--environment", manager.recovery.machine.String())
		}
	}
	timeout := catalogReadTimeout
	if recoveryTitle {
		timeout = 12 * time.Second // asynchronous fleet census, independent of the interactive picker deadline
	}
	if operation == "worktree.handoff" {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	command := exec.CommandContext(ctx, worker, append(argv, args...)...)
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
	// Preserve ordinary provider failures even near a deadline. Only a worker
	// terminated by its read deadline can fall back to an earlier complete read.
	if err != nil && mode == "--list-conversations" && operation == "" && ctx.Err() == context.DeadlineExceeded && command.ProcessState != nil && !command.ProcessState.Exited() {
		return errors.Join(ErrRetainedUnavailable, context.DeadlineExceeded)
	}
	if err != nil && command.Process == nil {
		return errAccountCommandNotStarted
	}
	if err != nil || len(data) > 256<<10 || json.Unmarshal(data, output) != nil {
		return ErrRetainedUnavailable
	}
	current, found := manager.Profile(profile.Key)
	observed, err := scopeFor(account)
	if !found || current != profile || err != nil || observed != scope {
		return ErrRetainedUnavailable
	}
	return nil
}

func (manager *Manager) checkRetainedSelection(ctx context.Context, profile agentruntime.Profile, cwd string, request api.AgentLaunchRequest) error {
	_, err := manager.retainedSelection(ctx, profile, cwd, request)
	return err
}

func (manager *Manager) retainedSelection(ctx context.Context, profile agentruntime.Profile, cwd string, request api.AgentLaunchRequest) (api.AgentConversationRow, error) {
	if request.Conversation == nil || !api.ValidUUID(request.Conversation.Thread) ||
		request.ExpectedAccount != request.Conversation.Account || cwd != request.CWD {
		return api.AgentConversationRow{}, errRetainedChanged
	}
	page, err := manager.readAgentConversations(ctx, profile, cwd, "", request.Conversation.Thread)
	if err != nil || len(page.Conversations) != 1 || page.Truncated || len(page.PartialReasons) != 0 {
		return api.AgentConversationRow{}, errRetainedChanged
	}
	row := page.Conversations[0]
	if row.Conversation != *request.Conversation || row.Archived != request.RestoreArchive || row.AppOnly && request.ForkFrom != nil {
		return api.AgentConversationRow{}, errRetainedChanged
	}
	return row, nil
}

// conversationIDs resolves either spelling in the selected native account without starting a writer.
func (manager *Manager) conversationIDs(ctx context.Context, provider, account, cwd, thread string, requireOpen bool) (app, native string, err error) {
	if !api.ValidUUID(thread) || !api.ValidSHA256(account) {
		return "", "", ErrRetainedUnavailable
	}
	data, err := json.Marshal(map[string]any{"environment": manager.recovery.machine.String(), "requireOpen": requireOpen, "resolve": map[string]string{"provider": provider, "account": account, "cwd": cwd, "thread": thread}})
	if err != nil {
		return "", "", err
	}
	var response struct{ App, Native string }
	if err = manager.readConversationCatalog(ctx, data, &response); err != nil || !api.ValidUUID(response.App) || !api.ValidUUID(response.Native) || thread != response.App && thread != response.Native {
		return "", "", ErrRetainedUnavailable
	}
	return response.App, response.Native, nil
}

func (manager *Manager) readConversationCatalog(ctx context.Context, data []byte, result any) error {
	return manager.readBoundedConversationCatalog(ctx, data, result, 256<<10)
}

func (manager *Manager) readBoundedConversationCatalog(ctx context.Context, data []byte, result any, limit int) error {
	command := exec.CommandContext(ctx, manager.workerExecutable, "--reference-catalog", managedworker.ResultDirectory(filepath.Dir(manager.recovery.path)), manager.recovery.machine.String())
	command.Stdin = bytes.NewReader(data)
	command.WaitDelay = time.Second
	output, err := command.Output()
	if err != nil || len(output) > limit || json.Unmarshal(output, result) != nil {
		return ErrRetainedUnavailable
	}
	return nil
}

// ConversationDescriptor is the native destination currently bound to one app thread.
type ConversationDescriptor struct {
	Thread   string `json:"thread"`
	Native   string `json:"native"`
	Provider string `json:"provider"`
	Profile  string `json:"profile"`
	Account  string `json:"account"`
	CWD      string `json:"cwd"`
}

var ErrConversationDeleted = errors.New("this app conversation was deleted")

func (manager *Manager) CurrentConversation(ctx context.Context, thread string) (ConversationDescriptor, error) {
	return manager.describeConversation(ctx, thread, false)
}

// ConversationPane reads the exact app thread without starting or resuming its provider.
func (manager *Manager) ConversationPane(ctx context.Context, thread string) (api.AgentConversation, api.Target, string, bool) {
	owner, err := manager.describeConversation(ctx, thread, true)
	if err != nil {
		return api.AgentConversation{}, api.Target{}, "", false
	}
	conversation := api.AgentConversation{Provider: owner.Provider, Account: owner.Account, Thread: owner.Thread}
	held, err := manager.readWriter(conversation)
	if err != nil || held.Target == nil || held.NotStarted {
		return conversation, api.Target{}, "", false
	}
	return conversation, *held.Target, held.LaunchID, true
}

func (manager *Manager) describeConversation(ctx context.Context, thread string, readOnly bool) (ConversationDescriptor, error) {
	var result ConversationDescriptor
	if !api.ValidUUID(thread) {
		return result, ErrRetainedUnavailable
	}
	var response struct {
		ConversationDescriptor
		Transition string `json:"transition"`
		Deleted    string `json:"deleted"`
		Missing    string `json:"missing"`
	}
	data, err := json.Marshal(map[string]any{"environment": manager.recovery.machine.String(), "current": thread, "readOnly": readOnly})
	if err != nil || manager.readConversationCatalog(ctx, data, &response) != nil {
		return result, ErrRetainedUnavailable
	}
	if response.Missing == thread {
		return result, errConversationMissing
	}
	if response.Deleted == thread {
		return result, ErrConversationDeleted
	}
	if api.ValidUUID(response.Transition) {
		return result, ErrConversationTransition
	}
	result = response.ConversationDescriptor
	if result.Thread != thread ||
		!api.ValidUUID(result.Native) || !api.ValidSHA256(result.Account) || !validWorkspacePath(result.CWD) {
		return ConversationDescriptor{}, ErrRetainedUnavailable
	}
	profile, ok := manager.Profile(agentruntime.ProfileKey(result.Profile))
	if !ok || !strings.EqualFold(result.Provider, profile.Provider.String()) {
		return ConversationDescriptor{}, ErrRetainedUnavailable
	}
	if profile.AuthHome != "" {
		profile.Home = profile.AuthHome
	}
	scope, err := agentruntime.AccountScope(profile)
	if err != nil || scope != result.Account {
		active, err := agentruntime.ActiveAntigravityScope(profile)
		if err != nil || active != result.Account {
			return ConversationDescriptor{}, ErrRetainedUnavailable
		}
	}
	result.Provider = profile.Provider.String()
	return result, nil
}

// HostThreadReferences reads only app conversations visible from the specified source.
func (manager *Manager) HostThreadReferences(ctx context.Context, query api.HostThreadReferenceQuery) (api.HostThreadReferences, error) {
	var result struct {
		api.HostThreadReferences
		Bindings map[string]struct{ Native, CWD, Account, Profile string } `json:"bindings"`
	}
	machine := manager.recovery.machine.String()
	if query.Environment != machine {
		return result.HostThreadReferences, ErrRetainedUnavailable
	}
	if len(query.ThreadIDs) == 0 {
		meta, _ := json.Marshal(struct {
			api.HostThreadReferenceQuery
			Inventory bool `json:"inventory"`
		}{query, true})
		if manager.readConversationCatalog(ctx, meta, &result) != nil || result.EnvironmentID != machine {
			return api.HostThreadReferences{}, ErrRetainedUnavailable
		}
		// One native membership read per enrolled profile, batched to the native page size.
		type scope struct{ profile, account string }
		groups := map[scope][]string{}
		for _, b := range result.Bindings {
			k := scope{b.Profile, b.Account}
			groups[k] = append(groups[k], b.Native)
		}
		// Profiles have independent native runtimes and account scopes. A slow
		// provider must not put every other profile behind its startup.
		type verifiedGroup struct {
			ids []string
			err error
		}
		verified := make(chan verifiedGroup, len(groups))
		var readers sync.WaitGroup
		for key, ids := range groups {
			profile, ok := manager.Profile(agentruntime.ProfileKey(key.profile))
			if !ok {
				continue
			}
			readers.Go(func() {
				found := verifiedGroup{}
				for chunk := range slices.Chunk(ids, 60) {
					selected, _ := json.Marshal(chunk)
					var page api.AgentConversationPage
					if err := manager.retainedCommand(ctx, profile, "", key.account, []string{"--reference-ids", string(selected)}, &page); err != nil || !page.ValidCatalog() || page.Truncated || len(page.PartialReasons) != 0 {
						found.err = ErrRetainedUnavailable
						break
					}
					for _, row := range page.Conversations {
						b, ok := result.Bindings[row.Conversation.Thread]
						if ok && !row.Archived && b.Account == key.account && b.Profile == key.profile && b.CWD == row.CWD {
							found.ids = append(found.ids, row.Conversation.Thread)
						}
					}
				}
				verified <- found
			})
		}
		readers.Wait()
		close(verified)
		eligible := []string{}
		for group := range verified {
			if group.err != nil {
				return api.HostThreadReferences{}, group.err
			}
			eligible = append(eligible, group.ids...)
		}
		data, _ := json.Marshal(struct {
			api.HostThreadReferenceQuery
			Eligible []string `json:"eligible"`
		}{query, eligible})
		result.Bindings = nil
		result.HostThreadReferences = api.HostThreadReferences{}
		if manager.readConversationCatalog(ctx, data, &result) != nil || result.EnvironmentID != machine || result.Threads == nil {
			return api.HostThreadReferences{}, ErrRetainedUnavailable
		}
		result.Machine = machine
		return result.HostThreadReferences, nil
	}
	data, err := json.Marshal(query)
	if err != nil || manager.readConversationCatalog(ctx, data, &result) != nil || result.EnvironmentID != machine || result.Threads == nil {
		return api.HostThreadReferences{}, ErrRetainedUnavailable
	}
	result.Machine = machine
	candidates := result.Threads
	result.Threads = []api.ReviewThreadRef{}
	for _, ref := range candidates {
		binding, ok := result.Bindings[ref.ThreadID]
		if !ok || !api.ValidUUID(binding.Native) {
			return api.HostThreadReferences{}, ErrRetainedUnavailable
		}
		profile, ok := manager.Profile(agentruntime.ProfileKey(binding.Profile))
		if !ok {
			return api.HostThreadReferences{}, ErrRetainedUnavailable
		}
		if query.Read {
			// The retained page operation checks current native membership and
			// folder in the same provider read that authorizes its saved text.
			var page api.ThreadReferencePage
			args := []string{"--cwd", binding.CWD, "--thread", ref.ThreadID, "--reference-page", "--after", query.After}
			if err := manager.retainedCommand(ctx, profile, "", binding.Account, args, &page); err != nil || page.Messages == nil {
				return api.HostThreadReferences{}, ErrRetainedUnavailable
			}
			page.Thread = ref
			result.Page = &page
		} else {
			page, err := manager.readAgentConversations(ctx, profile, binding.CWD, "", ref.ThreadID)
			if err != nil || page.Truncated || len(page.PartialReasons) != 0 || len(page.Conversations) > 1 {
				return api.HostThreadReferences{}, ErrRetainedUnavailable
			}
			if len(page.Conversations) == 0 {
				continue
			}
			row := page.Conversations[0]
			if row.Conversation.Thread != ref.ThreadID || row.Conversation.Account != binding.Account {
				return api.HostThreadReferences{}, ErrRetainedUnavailable
			}
			if row.Archived || row.AppOnly {
				continue
			}
		}
		result.Threads = append(result.Threads, ref)
	}
	return result.HostThreadReferences, nil
}
