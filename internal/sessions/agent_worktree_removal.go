package sessions

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

var (
	ErrWorktreeRemovalInvalid  = errors.New("invalid checkout removal")
	ErrWorktreeRemovalConflict = errors.New("this action id already belongs to another checkout selection")
)

type worktreeRemovalRecord struct {
	Request   api.AgentWorktreeRemoval        `json:"request"`
	Receipt   api.AgentWorktreeRemovalReceipt `json:"receipt"`
	Witnesses []checkoutHolder                `json:"witnesses,omitempty"`
}

// The client names a refusal. The host retains the process births behind its
// displayed references, since respawn-pane can reuse the same pane id.
type checkoutHolder struct {
	Target     api.Target                `json:"target"`
	PID        processinfo.PID           `json:"pid"`
	Start      processinfo.StartIdentity `json:"start"`
	Executable string                    `json:"executable"`
}

func readRemoval(dir, id string) (worktreeRemovalRecord, error) {
	var record worktreeRemovalRecord
	data, err := privatefile.Read(filepath.Join(dir, id+".json"), 1<<20)
	if err != nil {
		return record, err
	}
	if err := strictjson.Decode(data, &record); err != nil || !validRemoval(record.Request) || record.Receipt.ActionID != id {
		return record, errors.New("invalid stored checkout removal")
	}
	return record, nil
}

func validRemoval(input api.AgentWorktreeRemoval) bool {
	return input.Confirm && input.Profile != "" && api.ValidSHA256(input.Account) &&
		validWorkspacePath(input.CWD) && validWorkspacePath(input.Root) &&
		(len(input.Head) == 40 || len(input.Head) == 64) && strings.Trim(input.Head, "0123456789abcdef") == "" &&
		(input.ConfirmHoldersOf == "" || api.ValidUUID(input.ConfirmHoldersOf)) &&
		api.ValidWorktreeRegistration(input.Registration) && (input.OwnerThread == "" || api.ValidUUID(input.OwnerThread))
}

// GET can observe a lost acknowledgement. Neither GET nor a duplicate PUT may
// dispatch Git after this id's original effect boundary.
func (manager *Manager) WorktreeRemoval(ctx context.Context, id string, selection *api.AgentWorktreeRemoval) (api.AgentWorktreeRemovalReceipt, error) {
	if !api.ValidUUID(id) || selection != nil && (!validRemoval(*selection) || selection.ConfirmHoldersOf == id) {
		return api.AgentWorktreeRemovalReceipt{}, ErrWorktreeRemovalInvalid
	}
	if err := manager.acquire(ctx); err != nil {
		return api.AgentWorktreeRemovalReceipt{}, err
	}
	defer manager.release()
	dir := filepath.Dir(manager.recovery.path)
	receipts := filepath.Join(dir, "agent-worktree-removals")
	record, err := readRemoval(receipts, id)
	first := errors.Is(err, os.ErrNotExist)
	if first && selection == nil || err != nil && !first {
		return record.Receipt, err
	}
	if !first {
		if selection != nil && record.Request != *selection {
			return record.Receipt, ErrWorktreeRemovalConflict
		}
		if record.Receipt.State != "unknown" {
			return record.Receipt, nil
		}
	} else {
		record = worktreeRemovalRecord{Request: *selection, Receipt: api.AgentWorktreeRemovalReceipt{ActionID: id}}
	}
	store := func(state, reason string, witnesses []checkoutHolder) (api.AgentWorktreeRemovalReceipt, error) {
		next := worktreeRemovalRecord{Request: record.Request, Receipt: api.AgentWorktreeRemovalReceipt{ActionID: id, State: state, Reason: reason}, Witnesses: witnesses}
		for _, witness := range witnesses {
			next.Receipt.Holders = append(next.Receipt.Holders, witness.Target)
		}
		data, err := api.EncodeJSON(next)
		if err == nil {
			err = privatefile.WriteFile(filepath.Join(receipts, id+".json"), data)
		}
		if err == nil {
			record = next
		}
		return record.Receipt, err
	}
	in := record.Request
	profile, found := manager.Profile(agentruntime.ProfileKey(in.Profile))
	if !found || profile.Provider == "" {
		if first {
			return store("refused", "profile_unavailable", nil)
		}
		return record.Receipt, nil
	}
	lockPath := filepath.Join(managedworker.ResultDirectory(dir), "worktree-operations.lock")
	var lease *os.File
	approved := make(map[checkoutHolder]bool)
	if first && in.ConfirmHoldersOf != "" {
		prior, err := readRemoval(receipts, in.ConfirmHoldersOf)
		previous := prior.Request
		previous.ConfirmHoldersOf = in.ConfirmHoldersOf
		if err != nil || previous != in || prior.Receipt.State != "refused" ||
			(prior.Receipt.Reason != "checkout_in_use" && prior.Receipt.Reason != "holders_changed") || len(prior.Witnesses) == 0 {
			return store("refused", "holder_confirmation_invalid", nil)
		}
		for _, holder := range prior.Witnesses {
			approved[holder] = true
		}
	}
	checkHolders := func() (bool, error) {
		current, err := manager.worktreeHolders(ctx, profile.Provider, in)
		if err != nil {
			_, err = store("refused", "writer_unconfirmed", nil)
			return false, err
		}
		for _, holder := range current {
			if approved[holder] {
				continue
			}
			reason := "checkout_in_use"
			if in.ConfirmHoldersOf != "" {
				reason = "holders_changed"
			}
			_, err := store("refused", reason, current)
			return false, err
		}
		return true, nil
	}
	if first {
		match, err := manager.selectedWorktree(ctx, in)
		if err != nil {
			return store("refused", "inventory_unavailable", nil)
		}
		if !match {
			return store("refused", "selection_changed", nil)
		}
		// Keep one exclusive open description through host inspection, provider
		// dispatch and Git. An interrupted parent cannot release a child's lease.
		if err := os.MkdirAll(filepath.Dir(lockPath), 0700); err != nil {
			return store("refused", "writer_unconfirmed", nil)
		}
		lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return store("refused", "writer_unconfirmed", nil)
		}
		defer lock.Close()
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return store("refused", "checkout_allocation_pending", nil)
			}
			return store("refused", "writer_unconfirmed", nil)
		}
		lease = lock
		if ok, err := checkHolders(); !ok {
			return record.Receipt, err
		}
	}
	args := []string{"--operation", "worktree.remove", "--cwd", in.CWD, "--worktree-root", in.Root, "--registration", in.Registration,
		"--revision", in.Head, "--thread", in.OwnerThread}
	var result struct{ State, Reason string }
	if first {
		args = append(args, "--confirm", "--worktree-lock", lockPath, "--check-holders")
		// The account subprocess has completed its read-only checkout checks
		// before it asks for permission to invoke the checkout manager.
		var storageErr error
		err = manager.confirmWorktreeRemoval(ctx, profile, in.Account, args, &result, lease, func() bool {
			if ok, err := checkHolders(); !ok {
				storageErr = err
				return false
			}
			_, storageErr = store("unknown", "", nil)
			return storageErr == nil
		})
		if storageErr != nil {
			return record.Receipt, storageErr
		}
		if err != nil && record.Receipt.State != "unknown" && record.Receipt.State != "refused" {
			return store("refused", "removal_unavailable", nil)
		}
		if record.Receipt.State == "refused" {
			return record.Receipt, err
		}
	} else {
		args = append(args, "--observe")
		err = manager.retainedCommand(ctx, profile, "worktree.remove", in.Account, args, &result)
	}
	if err != nil {
		return record.Receipt, nil
	}
	switch {
	case first && result.State == "applied", !first && result.State == "observed":
		return store(result.State, "", nil)
	case first && result.State == "retained" && result.Reason == "checkout_retained":
		return store(result.State, result.Reason, nil)
	case first && result.State == "refused":
		switch result.Reason {
		case "selection_changed", "owner_unavailable", "current_checkout", "checkout_allocation_pending", "manager_unavailable", "writer_unconfirmed":
			return store(result.State, result.Reason, nil)
		}
	}
	if first && record.Receipt.State == "" {
		return store("refused", "removal_unavailable", nil)
	}
	return record.Receipt, nil
}

// Confirm the same holders immediately before removing the checkout. EOF, including a host crash, grants no permission.
func (manager *Manager) confirmWorktreeRemoval(ctx context.Context, profile agentruntime.Profile, account string, args []string, result any, lease *os.File, authorize func() bool) error {
	// A concurrent fork must not keep the host end open after host exit.
	syscall.ForkLock.RLock()
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(pair[0])
		syscall.CloseOnExec(pair[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return err
	}
	host, worker := os.NewFile(uintptr(pair[0]), "checkout host"), os.NewFile(uintptr(pair[1]), "checkout worker")
	done := make(chan error, 1)
	go func() {
		err := manager.retainedCommand(ctx, profile, "worktree.remove", account, args, result, lease, worker)
		worker.Close()
		done <- err
	}()
	var request [1]byte
	if _, err := io.ReadFull(host, request[:]); err == nil && request[0] == '?' && authorize() {
		// The durable unknown already covers a lost permission byte. Only the
		// worker can say whether it received permission and dispatched Git.
		_, _ = host.Write([]byte{'Y'})
	}
	host.Close()
	return <-done
}

func (manager *Manager) selectedWorktree(ctx context.Context, in api.AgentWorktreeRemoval) (bool, error) {
	request := api.AgentWorktreesRequest{Profile: in.Profile, Account: in.Account, CWD: in.CWD}
	for {
		page, err := manager.AgentWorktrees(ctx, request)
		if err != nil || page.CWD != in.CWD {
			return false, err
		}
		for _, tree := range page.Worktrees {
			if tree.Root == in.Root {
				return tree.Head == in.Head && tree.Registration == in.Registration &&
					(tree.State == "unowned" && in.OwnerThread == "" || tree.Owner != nil && tree.Owner.Conversation.Thread == in.OwnerThread), nil
			}
			if tree.Root > in.Root {
				return false, nil
			}
		}
		if page.Next == "" {
			return false, nil
		}
		request.After = page.Next
	}
}

// PromptCheckoutLease verifies the selected worker is the only live holder.
// New managed births publish their identity under the checkout's shared restore lock.
func (manager *Manager) PromptCheckoutLease(ctx context.Context, target api.ReviewTarget, root string) (func(), error) {
	if !validWorkspacePath(root) || !api.ValidUUID(target.Thread) {
		return nil, errors.New("the selected checkout changed")
	}
	if err := manager.acquire(ctx); err != nil {
		return nil, err
	}
	in := api.AgentWorktreeRemoval{Root: root, Account: target.Account, OwnerThread: target.Thread}
	holders, err := manager.worktreeHolders(ctx, agentruntime.Provider(target.Foreground.Provider), in)
	want := api.Target{TmuxID: target.Session.TmuxID, IdentityToken: target.Session.IdentityToken, PaneID: target.PaneID}
	if err != nil || len(holders) != 1 || holders[0].Target != want {
		manager.release()
		return nil, errors.New("the checkout is shared or a writer could not be verified")
	}
	return manager.release, nil
}

func (manager *Manager) checkoutPaneHolders(ctx context.Context, root string) (map[api.Target]checkoutHolder, error) {
	unconfirmed := errors.New("checkout holder could not be verified")
	observed, present, err := manager.tmux.InspectServer(ctx)
	if err != nil {
		return nil, err
	}
	byTarget := make(map[api.Target]checkoutHolder)
	if present {
		if observed.Identity.Epoch == "" || manager.requireManaged(ctx, observed, present) != nil {
			return nil, unconfirmed
		}
		panes, err := manager.tmux.ReadPaneProcesses(ctx, observed.Identity)
		if err != nil {
			return nil, err
		}
		for _, pane := range panes {
			cwd, err := filepath.EvalSymlinks(pane.CWD)
			if errors.Is(err, os.ErrNotExist) {
				// tmux can retain the old name after a live checkout is removed.
				// Read this foreground's physical cwd. A missing path outside
				// the selected root is disjoint; an unreadable cwd is unknown.
				fg, e := paneForeground(processinfo.PID(pane.PID))
				if e != nil || fg == nil {
					return nil, unconfirmed
				}
				physical, e := processinfo.ObserveCurrentDirectory(fg.PID, *fg)
				if e != nil || !validWorkspacePath(physical) {
					return nil, unconfirmed
				}
				cwd, err = filepath.EvalSymlinks(physical)
				if errors.Is(err, os.ErrNotExist) && physical != root && !strings.HasPrefix(physical, root+"/") {
					continue
				}
			}
			if err != nil || !validWorkspacePath(cwd) {
				return nil, unconfirmed
			}
			if cwd != root && !strings.HasPrefix(cwd, root+"/") {
				continue
			}
			fg, err := paneForeground(processinfo.PID(pane.PID))
			if err != nil || fg == nil {
				return nil, unconfirmed
			}
			target := api.Target{TmuxID: pane.SessionID, PaneID: pane.PaneID, IdentityToken: observed.Identity.SessionToken(pane.SessionID)}
			byTarget[target] = checkoutHolder{target, fg.PID, fg.StartIdentity, fg.Executable}
		}
		after, err := manager.tmux.ReadPaneProcesses(ctx, observed.Identity)
		if err != nil || !slices.Equal(after, panes) {
			return nil, unconfirmed
		}
	}
	return byTarget, nil
}

func (manager *Manager) worktreeHolders(ctx context.Context, provider agentruntime.Provider, in api.AgentWorktreeRemoval) ([]checkoutHolder, error) {
	unconfirmed := errors.New("checkout holder could not be verified")
	if manager.checkoutLaunchUnsettled(in.Root) {
		return nil, unconfirmed
	}
	byTarget, err := manager.checkoutPaneHolders(ctx, in.Root)
	if err != nil {
		return nil, err
	}
	if in.OwnerThread != "" {
		c := api.AgentConversation{Provider: provider.String(), Account: in.Account, Thread: in.OwnerThread}
		dormant, err := manager.dormantConversation(ctx, c)
		if err != nil {
			return nil, unconfirmed
		}
		if !dormant {
			live, err := manager.liveConversation(ctx, c, nil, "")
			if err != nil || live == nil || live.Target == nil {
				return nil, unconfirmed
			}
			claim, err := manager.readWriter(c)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, unconfirmed
			}
			if claim.Socket != "" && claim.Socket != live.Socket {
				boot, err := processinfo.BootIdentity()
				if err != nil || !manager.previousWriterExited(claim, boot) {
					return nil, unconfirmed
				}
			}
			fg, err := processinfo.Observe(live.PID)
			if err != nil || fg.StartIdentity != live.Start {
				return nil, unconfirmed
			}
			target := *live.Target
			witness := checkoutHolder{target, fg.PID, fg.StartIdentity, fg.Executable}
			if first, ok := byTarget[target]; ok && first != witness {
				return nil, unconfirmed
			}
			byTarget[target] = witness
		}
	}
	holders := make([]checkoutHolder, 0, len(byTarget))
	for _, h := range byTarget {
		holders = append(holders, h)
	}
	slices.SortFunc(holders, func(a, b checkoutHolder) int {
		return cmp.Or(cmp.Compare(a.Target.TmuxID, b.Target.TmuxID), cmp.Compare(a.Target.PaneID, b.Target.PaneID))
	})
	return holders, nil
}

// A foreground worker can die while its native daemon is starting the thread.
// The daemon still owns the launch lease. Its allocated checkout may have no
// owner marker or tmux cwd yet. Before allocation returns, the helper itself
// keeps the shared checkout lock and no thread can have seen the path.
func (manager *Manager) checkoutLaunchUnsettled(root string) bool {
	dir := filepath.Join(managedworker.ResultDirectory(filepath.Dir(manager.recovery.path)), "checkouts")
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	for _, file := range files {
		id, ok := strings.CutSuffix(file.Name(), ".json")
		if !ok || !api.ValidUUID(id) {
			continue
		}
		socket := manager.AgentLaunchSocket(id)
		p, err := readCheckoutProgress(manager.checkoutProgressPath(id), id)
		if p.Socket != filepath.Base(socket) {
			return true
		}
		if p.Root != root || p.State == "removed" {
			continue
		}
		if err != nil || p.State != "bound" {
			// The provider might have opened a conversation before it reported its id.
			return true
		}
		if birth, err := manager.readBirth(id); err == nil && birth.Receipt.State == "created" {
			continue
		}
		if _, err := manager.releasedWorkerGeneration(socket); err == nil {
			continue
		}
		marker, err := privatefile.Read(manager.workerLockPath(socket), 37)
		if err == nil && len(marker) == 37 && marker[36] == '\n' && api.ValidUUID(string(marker[:36])) && string(marker[:36]) != id {
			// A replacement can write its id only after acquiring the same lease.
			continue
		}
		return true
	}
	return false
}
