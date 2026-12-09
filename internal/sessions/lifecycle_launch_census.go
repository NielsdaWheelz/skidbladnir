package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

type LegacyPaneProof struct {
	Binding                         api.SessionBinding
	Name, Workspace, Profile, Group string
	Foreground                      process.Observation
	Conversation                    *api.AgentConversation
	NativeThread, Blocker           string
}

// LegacyPaneCensus separates outer pane adoption from observation-only private custody.
type LegacyPaneCensus struct {
	Panes    []LegacyPaneProof
	Retained []LegacyRetainedPaneProof
}

type LegacyRetainedPaneProof struct {
	Raw              tmux.UnanchoredRawPane
	Root, Foreground process.Observation
	codexAccount     string
}

// Call twice under cutover and compare. Another client can exec a new command
// in a surviving pane, so this is a census, never a permanent writer grant.
func (m *Manager) QualifyLegacyPanes(ctx context.Context, writers LegacyLaunchQualification) (LegacyPaneCensus, error) {
	// A canonical key and its provider-native alias both name this writer.
	seenThreads := map[api.AgentConversation]api.SessionBinding{}
	claim := func(c api.AgentConversation, alias string, binding api.SessionBinding) error {
		for _, id := range []string{c.Thread, alias} {
			key := c
			key.Thread = id
			if id == "" || binding == nil {
				return errors.New("incomplete live writer identity")
			}
			if other := seenThreads[key]; other != nil && other != binding {
				return fmt.Errorf("multiple live writers for %s thread %s", c.Provider, id)
			}
			seenThreads[key] = binding
		}
		return nil
	}
	known := map[api.SessionBinding]LegacyLaunchProof{}
	released := map[api.AgentConversation]bool{}
	for _, w := range writers.Writers {
		if w.Phase == "active" {
			if err := claim(w.Conversation, w.NativeThread, w.Binding); err != nil {
				return LegacyPaneCensus{}, err
			}
			known[w.Binding] = w
		} else if (w.Phase == "ended" || w.Phase == LegacyLaunchStopped) && w.NativeThread != "" {
			alias := w.Conversation
			alias.Thread = w.NativeThread
			released[alias] = true
			if w.Phase == LegacyLaunchStopped {
				released[w.Conversation] = true
			}
		}
	}
	for alias := range released {
		if seenThreads[alias] != nil {
			return LegacyPaneCensus{}, errors.New("a historical thread still has a live writer")
		}
		seenThreads[alias] = nil // The detached census must check this account and alias too.
	}
	for id, proof := range writers.Births {
		if h := proof.nativeHistory; h != nil && h.lostServer {
			server, err := parseLifetime(h.target.TmuxID, h.target.IdentityToken)
			if err != nil || !legacyServerAbsent(server.PID) {
				return LegacyPaneCensus{}, fmt.Errorf("historical terminal %s source is unverified: %w", id, tmux.WorkspaceSourceChanged)
			}
		}
	}
	server, present, err := m.tmux.InspectServer(ctx)
	if err != nil {
		return LegacyPaneCensus{}, err
	}
	if !present {
		for _, proof := range writers.Births {
			if h := proof.nativeHistory; h != nil && !h.lostServer {
				return LegacyPaneCensus{}, tmux.WorkspaceSourceChanged
			}
		}
		if _, err := m.tmux.ReadRawLaunchCensus(ctx, nil, false); err != nil {
			return LegacyPaneCensus{}, err
		}
		census, err := readPaneProcessCensus(ctx)
		if err != nil {
			return LegacyPaneCensus{}, err
		}
		return LegacyPaneCensus{}, m.checkDetachedClaims(ctx, census, writers, seenThreads)
	}
	if server.Identity.Epoch == "" {
		return LegacyPaneCensus{}, errors.New("terminal server has no verifiable birth")
	}
	if err = m.requireManaged(ctx, server, true); err != nil {
		return LegacyPaneCensus{}, err
	}
	inventory, err := m.tmux.ReadInventory(ctx, server.Identity)
	if err != nil {
		return LegacyPaneCensus{}, err
	}
	names := map[string]tmux.InventoryRow{}
	for _, row := range inventory.Rows {
		names[row.ID] = row
	}
	owners, err := m.tmux.ReadRawPanes(ctx, server.Identity)
	if err != nil {
		return LegacyPaneCensus{}, err
	}
	if err = m.tmux.CheckPendingRawAnchors(ctx, server.Identity, owners); err != nil {
		return LegacyPaneCensus{}, err
	}
	unanchored, err := m.tmux.ReadRawLaunchCensus(ctx, owners, writers.stoppedPredecessor)
	if err != nil {
		return LegacyPaneCensus{}, err
	}
	panes, err := m.tmux.ReadPaneProcesses(ctx, server.Identity)
	if err != nil {
		return LegacyPaneCensus{}, err
	}
	census, err := readPaneProcessCensus(ctx)
	if err != nil {
		return LegacyPaneCensus{}, err
	}
	scopes := map[int]map[process.PID]processLink{}
	observed := map[process.PID]process.Observation{}
	seen := map[string]bool{}
	result := LegacyPaneCensus{Panes: make([]LegacyPaneProof, 0, len(panes))}
	for _, pane := range panes {
		if err := ctx.Err(); err != nil {
			return LegacyPaneCensus{}, err
		}
		meta, ok := names[pane.SessionID]
		if !ok {
			return LegacyPaneCensus{}, tmux.WorkspaceSourceChanged
		}
		if seen[pane.PaneID] {
			return LegacyPaneCensus{}, fmt.Errorf("pane %s belongs to multiple sessions", pane.PaneID)
		}
		seen[pane.PaneID] = true
		scope, err := census.scope(process.PID(pane.PID))
		if err != nil {
			return LegacyPaneCensus{}, err
		}
		scopes[pane.PID] = scope
		p := m.qualifyLegacyPane(ctx, server.Identity, pane, owners[pane.SessionID], scope, observed, known, writers.stoppedPredecessor)
		if p.Conversation != nil && p.Blocker == "" {
			alias := *p.Conversation
			alias.Thread = p.NativeThread
			if released[alias] || released[*p.Conversation] {
				return LegacyPaneCensus{}, errors.New("a historical thread still has a live terminal writer")
			}
			if err := claim(*p.Conversation, p.NativeThread, p.Binding); err != nil {
				return LegacyPaneCensus{}, err
			}
		}
		p.Group = group.DecodeMetadata(meta.LocalSession.Group).String()
		p.Name, p.Workspace, p.Profile = meta.Name, pane.CWD, meta.LocalSession.Profile
		if p.Blocker != "" {
			p.Blocker = pane.SessionID + "/" + pane.PaneID + ": " + p.Blocker
		}
		result.Panes = append(result.Panes, p)
	}
	for _, raw := range unanchored {
		birth, recorded := writers.Births[raw.Generation]
		history := birth.nativeHistory
		_, writer := writers.Writers[raw.Generation]
		_, duplicate := scopes[raw.Pane.PID]
		if seen[raw.OuterPane] || writer || duplicate || recorded && (birth.Phase != "historical" || history == nil || history.lostServer ||
			history.target.PaneID != raw.OuterPane ||
			server.Identity.SessionToken(history.target.TmuxID) != history.target.IdentityToken) {
			return LegacyPaneCensus{}, fmt.Errorf("private pane %s has unresolved original custody", raw.Pane.PaneID)
		}
		scope, err := census.scope(process.PID(raw.Pane.PID))
		if err != nil {
			return LegacyPaneCensus{}, fmt.Errorf("private pane %s: %w", raw.Pane.PaneID, err)
		}
		p, err := m.qualifyUnanchoredRawPane(ctx, raw, scope, observed, seenThreads)
		if err != nil {
			return LegacyPaneCensus{}, fmt.Errorf("private pane %s: %w", raw.Pane.PaneID, err)
		}
		if history != nil && p.codexAccount != "" && (history.provider != agentruntime.ProviderCodex || p.codexAccount != history.account) {
			return LegacyPaneCensus{}, fmt.Errorf("private pane %s does not match its historical codex account", raw.Pane.PaneID)
		}
		scopes[raw.Pane.PID] = scope
		result.Retained = append(result.Retained, p)
	}
	// Do not carry a terminal's history if an independently sampled
	// anchor still owns the generation or the terminal epoch changed.
	for id, proof := range writers.Births {
		if h := proof.nativeHistory; h != nil && !h.lostServer &&
			(server.Identity.SessionToken(h.target.TmuxID) != h.target.IdentityToken || seen[h.target.PaneID]) {
			return LegacyPaneCensus{}, fmt.Errorf("historical terminal %s changed: %w", id, tmux.WorkspaceSourceChanged)
		}
	}
	for _, anchors := range owners {
		for _, owner := range anchors {
			if writers.Births[owner.Generation].nativeHistory != nil {
				return LegacyPaneCensus{}, fmt.Errorf("historical terminal %s still owns a raw pane", owner.Generation)
			}
		}
	}
	after, err := m.tmux.ReadPaneProcesses(ctx, server.Identity)
	if err != nil || !slices.EqualFunc(panes, after, tmux.PaneProcess.SamePlacement) {
		return LegacyPaneCensus{}, fmt.Errorf("terminal census changed: %w", errors.Join(err, tmux.WorkspaceSourceChanged))
	}
	if writers.stoppedPredecessor {
		again, err := m.tmux.ReadRawLaunchCensus(ctx, owners, true)
		if err != nil || !slices.Equal(unanchored, again) {
			return LegacyPaneCensus{}, fmt.Errorf("private pane census changed: %w", errors.Join(err, tmux.WorkspaceSourceChanged))
		}
	}
	last, err := readPaneProcessCensus(ctx)
	if err != nil {
		return LegacyPaneCensus{}, err
	}
	for pid, scope := range scopes {
		again, err := last.scope(process.PID(pid))
		if err != nil || !maps.Equal(again, scope) {
			return LegacyPaneCensus{}, fmt.Errorf("pane process tree changed at pid %d: %w", pid, tmux.WorkspaceSourceChanged)
		}
	}
	for pid, sample := range observed {
		after, err := process.Observe(pid)
		if err != nil || after != sample {
			return LegacyPaneCensus{}, fmt.Errorf("pane process %d changed: %w", pid, tmux.WorkspaceSourceChanged)
		}
	}
	for _, pane := range result.Retained {
		fg, err := process.ObserveForeground(pane.Root.PID)
		if err != nil || fg != pane.Foreground {
			return LegacyPaneCensus{}, fmt.Errorf("private pane %s foreground changed: %w", pane.Raw.Pane.PaneID, tmux.WorkspaceSourceChanged)
		}
	}
	if err := m.checkDetachedClaims(ctx, last, writers, seenThreads); err != nil {
		return LegacyPaneCensus{}, err
	}
	return result, nil
}

func (m *Manager) qualifyUnanchoredRawPane(ctx context.Context, raw tmux.UnanchoredRawPane, scope map[process.PID]processLink, observed map[process.PID]process.Observation, threads map[api.AgentConversation]api.SessionBinding) (p LegacyRetainedPaneProof, err error) {
	root, err := process.Observe(process.PID(raw.Pane.PID))
	if err != nil {
		return p, fmt.Errorf("private root unavailable: %w", err)
	}
	if strconv.Itoa(int(root.ParentPID)) != raw.Server.PID {
		return p, errors.New("private root does not descend from its recorded server")
	}
	tty, err := os.Stat(raw.TTY)
	if err != nil {
		return p, fmt.Errorf("private tty unavailable: %w", err)
	}
	device, ok := tty.Sys().(*syscall.Stat_t)
	if !ok || tty.Mode()&os.ModeCharDevice == 0 || root.TerminalDevice == 0 || process.TerminalDevice(device.Rdev) != root.TerminalDevice {
		return p, errors.New("private root does not own its recorded tty")
	}
	fg, err := process.ObserveForeground(root.PID)
	if err != nil || fg.SessionID != root.SessionID || fg.TerminalDevice != root.TerminalDevice {
		return p, fmt.Errorf("private foreground changed: %w", errors.Join(err, tmux.WorkspaceSourceChanged))
	}
	shell := root.ExecutableBase()
	loginShell := (shell == "bash" || shell == "zsh") && process.InteractiveShellProcess(root, root.Executable)
	agent, stock := agentruntime.Classify(fg)
	var account string
	if !loginShell || fg != root {
		if !stock || agent.Provider != agentruntime.ProviderCodex || root.PID != fg.PID && !loginShell {
			return p, errors.New("private foreground is not a proved shell or stock codex")
		}
		account = m.retainedStockCodexAccount(ctx, fg)
		if account == "" {
			return p, errors.New("private codex account or writer exclusion unproved")
		}
		for claimed, binding := range threads {
			if binding != nil && claimed.MatchesAccount(agent.Provider.String(), account) {
				return p, errors.New("private codex account has a separately claimed live writer")
			}
		}
	}
	for pid, link := range scope {
		child, err := process.Observe(pid)
		if err != nil || child.ParentPID != link.parent || (child.TerminalDevice == root.TerminalDevice) != (link.tty == scope[root.PID].tty) ||
			pid == root.PID && child != root || pid == fg.PID && child != fg {
			return p, fmt.Errorf("private process %d changed: %w", pid, errors.Join(err, tmux.WorkspaceSourceChanged))
		}
		switch child.ExecutableBase() {
		case "tmux", "screen", "zellij", "dtach", "abduco":
			return p, errors.New("nested private terminal custody unproved")
		}
		if other, found := agentruntime.Classify(child); found && child != fg {
			if agent.Provider != agentruntime.ProviderCodex || other.Provider != agent.Provider || !m.retainedCodexChild(ctx, child, fg.PID, scope) {
				return p, fmt.Errorf("private %s provider outside foreground at pid %d", other.Provider, pid)
			}
		}
		env, err := process.ObserveEnvironment(child)
		if err != nil {
			return p, fmt.Errorf("private process %d environment unavailable: %w", pid, err)
		}
		if hasPredecessorCustody(env) {
			return p, fmt.Errorf("private process %d has predecessor launch or input custody", pid)
		}
		observed[pid] = child
	}
	if observed[root.PID] != root || observed[fg.PID] != fg {
		return p, fmt.Errorf("private root or foreground was not sampled: %w", tmux.WorkspaceSourceChanged)
	}
	return LegacyRetainedPaneProof{Raw: raw, Root: root, Foreground: fg, codexAccount: account}, nil
}

func (m *Manager) qualifyLegacyPane(ctx context.Context, server tmux.ServerIdentity, pane tmux.PaneProcess, owners []tmux.RawOwner, scope map[process.PID]processLink, observed map[process.PID]process.Observation, known map[api.SessionBinding]LegacyLaunchProof, stoppedPredecessor bool) (p LegacyPaneProof) {
	root, e := process.Observe(process.PID(pane.PID))
	if e != nil || root.TerminalDevice == 0 {
		p.Blocker = "pane root unavailable"
		return
	}
	fg, e := process.ObserveForeground(root.PID)
	if e != nil || fg.TerminalDevice != root.TerminalDevice || fg.SessionID != root.SessionID {
		p.Blocker = "foreground unavailable"
		return
	}
	p.Foreground = fg
	target := api.Target{TmuxID: pane.SessionID, IdentityToken: server.SessionToken(pane.SessionID), PaneID: pane.PaneID}
	for _, owner := range owners {
		if owner.PaneID == pane.PaneID && owner.ShellPID == pane.PID {
			p.Binding = api.NewOwnedBinding(target, owner.Generation)
			break
		}
	}
	if p.Binding == nil {
		if root.ExecutableBase() == "tmux" {
			p.Blocker = "unregistered private anchor or nested terminal"
			return
		}
		b := api.NewOwnedBinding(target, "")
		p.Binding = api.ImportedBinding{Server: b.Server, Session: b.Session, Pane: b.Pane, Birth: strconv.Itoa(pane.PID) + "." + string(root.StartIdentity)}
	}
	// A reparented background job can keep the pane's tty. A detached
	// descendant can lose it. The census includes both.
	foreground, native := agentruntime.Classify(fg)
	for pid, link := range scope {
		child, e := process.Observe(pid)
		if e != nil || child.ParentPID != link.parent || (child.TerminalDevice == root.TerminalDevice) != (link.tty == scope[root.PID].tty) {
			p.Blocker = "pane process changed during inspection"
			return
		}
		observed[pid] = child
		switch child.ExecutableBase() {
		case "tmux", "screen", "zellij", "dtach", "abduco":
			p.Blocker = "nested terminal custody unproved"
			return
		}
		if pid == fg.PID {
			continue
		}
		if a, ok := agentruntime.Classify(child); ok {
			if stoppedPredecessor && native && foreground.Provider == agentruntime.ProviderCodex &&
				a.Provider == foreground.Provider && known[p.Binding].Binding == nil && m.retainedCodexChild(ctx, child, fg.PID, scope) {
				continue // Retain the exact pane but do not grant either process a writer.
			}
			p.Blocker = fmt.Sprintf("%s provider outside foreground at pid %d", a.Provider, pid)
			return
		}
		env, e := process.AccountEnvironment(pid)
		if e != nil {
			p.Blocker = "cannot verify pane process " + strconv.Itoa(int(pid))
			return
		}
		if env["SKID_MANAGED_SOCKET"] != "" && env["SKID_MANAGED_PROVIDER"] != "" {
			p.Blocker = "unbound managed process " + strconv.Itoa(int(pid))
			return
		}
	}
	actual, agent, env, e := paneWriter(root.PID)
	if e != nil {
		p.Blocker = "foreground account unverified"
		return
	}
	if actual != nil {
		if *actual != fg {
			p.Blocker = "foreground changed"
			return
		}
		if agent.WorkerSocket != "" {
			p.Blocker = "pane-hosted managed worker lacks detached ownership"
			return
		}
		account, native, e := m.observedNativeConversation(ctx, agent.Provider, env, fg, target.IdentityToken, target.PaneID)
		if e != nil || !api.ValidSHA256(account) {
			p.Blocker = "native account not proven"
			return
		}
		proof, adopted := known[p.Binding]
		adopted = adopted && proof.PID == fg.PID && proof.Start == fg.StartIdentity && proof.NativeThread != ""
		if adopted {
			if native != "" && native != proof.NativeThread {
				p.Blocker = "native conversation changed"
				return
			}
			native = proof.NativeThread
		}
		if agent.Provider == agentruntime.ProviderCodex && !adopted {
			// Preserve the pane, not a conversation inferred from its process.
			// Codex's per-thread lock excludes competing writers in this home.
			if m.codexWriterDigest(ctx, fg.Executable, fg.PID, "") == "" {
				p.Blocker = "native codex writer exclusion unproved"
				return
			}
		} else {
			if !api.ValidUUID(native) {
				p.Blocker = "native thread not proven"
				return
			}
			c := api.AgentConversation{Provider: agent.Provider.String(), Account: account, Thread: native}
			app, alias, e := m.nativeConversationIDs(ctx, c, pane.CWD, true)
			if e != nil || alias != native {
				p.Blocker = "native alias unverified"
				return
			}
			c.Thread = app
			p.Conversation, p.NativeThread = &c, native
		}
	}
	last, e := process.ObserveForeground(root.PID)
	rootAfter, rootErr := process.Observe(root.PID)
	if e != nil || rootErr != nil || rootAfter != root || last != fg {
		p.Blocker = "pane or foreground changed during inspection"
	}
	return
}

type processLink struct {
	parent process.PID
	tty    string
}
type paneProcessCensus struct {
	links    map[process.PID]processLink
	detached map[process.PID]string
	children map[process.PID][]process.PID
}

func readPaneProcessCensus(ctx context.Context) (paneProcessCensus, error) {
	c := paneProcessCensus{links: map[process.PID]processLink{}, detached: map[process.PID]string{}, children: map[process.PID][]process.PID{}}
	command := exec.CommandContext(ctx, "/bin/ps", "-ww", "-A", "-o", "pid=,ppid=,tty=,uid=,comm=")
	data, err := command.Output()
	if err != nil {
		return c, err
	}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			return c, errors.New("incomplete process census")
		}
		n, a := strconv.Atoi(f[0])
		parent, b := strconv.Atoi(f[1])
		if a != nil || b != nil || n < 0 || parent < 0 {
			return c, errors.New("invalid process census")
		}
		if n == 0 || n == command.ProcessState.Pid() {
			continue
		}
		pid, ppid := process.PID(n), process.PID(parent)
		if (f[2] == "?" || f[2] == "??") && f[3] == strconv.Itoa(os.Getuid()) && len(f) > 4 {
			path := strings.Join(f[4:], " ")
			base := strings.ToLower(filepath.Base(path))
			// Inspect only detached providers and the installed worker/router.
			if detachedProvider(path) != "" || strings.HasPrefix(base, "skid-agent-") || strings.HasPrefix(base, "python") || base == "bash" {
				c.detached[pid] = path
			}
		}
		c.links[pid] = processLink{ppid, f[2]}
		c.children[ppid] = append(c.children[ppid], pid)
	}
	return c, nil
}

func (c paneProcessCensus) scope(root process.PID) (map[process.PID]processLink, error) {
	r, ok := c.links[root]
	if !ok || r.tty == "?" || r.tty == "??" {
		return nil, errors.New("pane root has no observed tty")
	}
	scope := map[process.PID]processLink{}
	var pending []process.PID
	for pid, l := range c.links {
		if l.tty == r.tty {
			pending = append(pending, pid)
		}
	}
	for len(pending) > 0 {
		i := len(pending) - 1
		pid := pending[i]
		pending = pending[:i]
		if _, done := scope[pid]; done {
			continue
		}
		scope[pid] = c.links[pid]
		pending = append(pending, c.children[pid]...)
	}
	return scope, nil
}

// Linux ps can return only the basename of a Claude versioned executable.
func detachedProvider(path string) agentruntime.Provider {
	switch base := filepath.Base(path); base {
	case "codex":
		return agentruntime.ProviderCodex
	case "agy":
		return agentruntime.ProviderAntigravity
	case "claude":
		return agentruntime.ProviderClaude
	default:
		if strings.Contains(path, "/.local/share/claude/versions/") || len(base) > 0 && base[0] >= '0' && base[0] <= '9' {
			return agentruntime.ProviderClaude
		}
		return ""
	}
}

// Detached execution has no pane ancestry after a parent exits. Match the
// installation's own generation/socket or a provider/account with live claims
// or a newly qualified historical terminal whose provider might still be live.
// An unrelated application cannot become a blocker by its name alone.
func (m *Manager) checkDetachedClaims(ctx context.Context, c paneProcessCensus, q LegacyLaunchQualification, threads map[api.AgentConversation]api.SessionBinding) error {
	state := filepath.Dir(m.recovery.path)
	nativeOwners := map[process.PID]process.StartIdentity{}
	live := map[process.PID]LegacyLaunchProof{}
	for _, w := range q.Writers {
		if w.Phase != "active" || w.Socket == "" {
			continue
		}
		live[w.PID] = w
		if w.Conversation.Provider != "Codex" {
			continue
		}
		path := filepath.Join(managedworker.ResultDirectory(state), "managed-"+filepath.Base(w.Socket)+".native.json")
		b, err := privatefile.Read(path, 4096)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		var n struct {
			LaunchID      string
			PID           process.PID
			StartIdentity process.StartIdentity
		}
		if err != nil || json.Unmarshal(b, &n) != nil || n.LaunchID != w.Generation || n.PID <= 0 || n.StartIdentity == "" {
			return fmt.Errorf("cannot attribute native daemon journal for launch %s", w.Generation)
		}
		nativeOwners[n.PID] = n.StartIdentity
	}
	for pid, path := range c.detached {
		if err := ctx.Err(); err != nil {
			return err
		}
		if w, ok := live[pid]; ok {
			o, err := process.Observe(pid)
			if err != nil || o.StartIdentity != w.Start {
				return fmt.Errorf("detached writer %d changed", pid)
			}
			continue
		}
		env, err := process.AccountEnvironment(pid)
		if errors.Is(err, process.ErrProcessAbsent) {
			continue
		}
		_, localSocket := managedworker.SocketKey(state, env["SKID_MANAGED_SOCKET"])
		gen := env["SKID_LAUNCH_ID"]
		_, birth := q.Births[gen]
		_, writer := q.Writers[gen]
		base := filepath.Base(path)
		// Rule out unrelated accounts before opening the mapped image; an
		// independent process can outlive its now-unlinked executable.
		provider := detachedProvider(path)
		var claims []api.AgentConversation
		historicalAccount := false
		if provider != "" {
			account, e := agentruntime.ObservedAccountScope(provider, env)
			for _, proof := range q.Births {
				if h := proof.nativeHistory; h != nil && h.provider == provider && (err != nil || e != nil || account == h.account) {
					historicalAccount = true
					break
				}
			}
			for key := range threads {
				if key.Provider == provider.String() && (provider == agentruntime.ProviderAntigravity || e != nil || account == key.Account) {
					claims = append(claims, key)
				}
			}
		}
		if len(claims) == 0 && !historicalAccount && localSocket != nil && !birth && !writer && nativeOwners[pid] == "" {
			continue
		}
		ob, e := process.Observe(pid)
		if errors.Is(e, process.ErrProcessAbsent) {
			continue
		}
		if e != nil || err != nil {
			return fmt.Errorf("cannot attribute detached candidate %s pid %d: %w", base, pid, errors.Join(e, err))
		}
		if ob.TerminalDevice != 0 || ob.ParentPID != c.links[pid].parent {
			return fmt.Errorf("detached candidate %s pid %d changed: sampled parent %d, observed parent %d, tty %d", base, pid, c.links[pid].parent, ob.ParentPID, ob.TerminalDevice)
		}
		if start := nativeOwners[pid]; start != "" && start == ob.StartIdentity && ob.ExecutableBase() == "codex" {
			continue
		}
		agent, stock := agentruntime.Classify(ob)
		if !stock && localSocket != nil && !birth && !writer {
			continue
		}
		var owner LegacyLaunchProof
		for parent := ob.ParentPID; parent > 1; parent = c.links[parent].parent {
			if w, ok := live[parent]; ok {
				owner = w
				break
			}
		}
		if owner.Socket != "" && env["SKID_MANAGED_SOCKET"] == owner.Socket && gen == owner.Generation {
			if stock && agent.Provider == agentruntime.ProviderClaude &&
				agentruntime.NativeProcessThread(ctx, agent.Provider, env, pid) == owner.NativeThread {
				continue
			}
			// The Codex owner helper waits for the proven private app-server.
			if provider == "" {
				matched := false
				for _, child := range c.children[pid] {
					if start := nativeOwners[child]; start != "" {
						actual, e := process.Observe(child)
						matched = e == nil && actual.StartIdentity == start && actual.ParentPID == pid
						if matched {
							break
						}
					}
				}
				if matched {
					continue
				}
			}
		}
		if localSocket == nil || birth || writer {
			return fmt.Errorf("detached %s pid %d carries an unattributed skid launch or journal", base, pid)
		}
		if q.stoppedPredecessor && stock && agent.Provider == agentruntime.ProviderCodex &&
			!slices.ContainsFunc(claims, func(key api.AgentConversation) bool { return threads[key] != nil }) &&
			m.retainedStockCodexAccount(ctx, ob) != "" {
			continue
		}
		if historicalAccount && stock && agent.Provider == provider {
			return fmt.Errorf("detached %s pid %d may hold an unqualified historical terminal account", base, pid)
		}
		if stock && agent.Provider == provider && len(claims) > 0 {
			native := agentruntime.NativeProcessThread(ctx, provider, env, pid)
			for _, key := range claims {
				if native == "" || native == key.Thread {
					return fmt.Errorf("detached %s pid %d may hold claimed thread %s", base, pid, key.Thread)
				}
			}
		}
	}
	return nil
}

func hasPredecessorCustody(env map[string]string) bool {
	for key, value := range env {
		if value != "" && (strings.HasPrefix(key, "SKID_MANAGED_") || strings.HasPrefix(key, "SKID_NATIVE_") || key == "SKID_LAUNCH_ID" || key == "SKID_RESUME_THREAD") {
			return true
		}
	}
	return false
}

func (m *Manager) retainedCodexChild(ctx context.Context, ob process.Observation, foreground process.PID, scope map[process.PID]processLink) bool {
	if ob.TerminalDevice != 0 {
		return false
	}
	parent := ob.ParentPID
	for parent > 1 && parent != foreground {
		parent = scope[parent].parent
	}
	if parent != foreground {
		return false
	}
	env, err := process.ObserveEnvironment(ob)
	if err != nil || hasPredecessorCustody(env) {
		return false
	}
	account, err := agentruntime.ObservedAccountScope(agentruntime.ProviderCodex, env)
	if err != nil {
		return false
	}
	for _, p := range m.settings.Load().profiles {
		if p.Provider == agentruntime.ProviderCodex && agentruntime.ConfiguredAccountScope(p) == account {
			return m.retainedStockCodexAccount(ctx, ob) == account
		}
	}
	// An installed child in its own explicit, unconfigured account cannot
	// contend for configured writers. The host census still checks old claims.
	home := env["CODEX_HOME"]
	if !filepath.IsAbs(home) {
		return false
	}
	dir, err := os.Stat(home)
	if err != nil || !dir.IsDir() {
		return false
	}
	image, err := os.Stat(ob.Executable)
	if err != nil || !image.Mode().IsRegular() || image.Mode().Perm()&0111 == 0 ||
		installedCodexImage(ob.Executable, image) != ob.Executable || !process.SameMappedImage(ob.PID, image) {
		return false
	}
	after, err := process.Observe(ob.PID)
	return err == nil && after == ob
}

// An unmarked Codex writer in a known account may retain custody if its image
// enforces the native thread lock. It gains no authority from this migration.
func (m *Manager) retainedStockCodexAccount(ctx context.Context, ob process.Observation) string {
	env, err := process.ObserveEnvironment(ob)
	if err != nil || hasPredecessorCustody(env) {
		return ""
	}
	account, err := agentruntime.ObservedAccountScope(agentruntime.ProviderCodex, env)
	if err != nil {
		return ""
	}
	for _, p := range m.settings.Load().profiles {
		if p.Provider == agentruntime.ProviderCodex && agentruntime.ConfiguredAccountScope(p) == account && m.codexWriterDigest(ctx, ob.Executable, ob.PID, p.Home) != "" {
			after, err := process.Observe(ob.PID)
			if err == nil && after == ob {
				return account
			}
			return ""
		}
	}
	return ""
}
