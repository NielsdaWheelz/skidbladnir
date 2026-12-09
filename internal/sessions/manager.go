package sessions

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/catalog"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
	tmuxclient "github.com/NielsdaWheelz/skidbladnir/internal/tmux"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

type Manager struct {
	codexImages        codexImageCache
	codexReceiverImage string
	titleHost          string
	workerExecutable   string
	launchRouter       string
	tmux               tmuxclient.Client
	workdir            *workdir.Service
	settings           atomic.Pointer[runtimeSettings]
	mutations          chan struct{}
	appHistoryCustody  func(context.Context, string) error
	// admitted is the last managed lifetime; effects can read it outside
	// mutations. Fresh observations and guarded commands confirm its lifetime
	// at every use; only that exact lifetime can skip native admission.
	admitted     atomic.Pointer[tmuxclient.ServerIdentity]
	recovery     workspaceRecovery
	branchDirty  bool               // an uncertain replacement must sync before it supplies evidence
	branchDigest *[sha256.Size]byte // last branch document admitted under mutations
}

func New(config Config) (*Manager, error) {
	tmux, err := tmuxclient.New(config.TmuxPath, config.SocketName)
	if err != nil {
		return nil, err
	}
	if config.Workdir == nil {
		return nil, errors.New("working directory service is not configured")
	}
	if config.Machine.String() == "" || !filepath.IsAbs(config.CheckpointPath) || filepath.Clean(config.CheckpointPath) != config.CheckpointPath {
		return nil, errors.New("workspace checkpoint configuration is invalid")
	}
	manager := &Manager{
		titleHost:          api.NewUUID(),
		workerExecutable:   config.WorkerExecutable,
		launchRouter:       config.LaunchRouter,
		codexReceiverImage: CodexReceiverPin(config.LaunchRouter),
		tmux:               tmux,
		workdir:            config.Workdir,
		mutations:          make(chan struct{}, 1),
		recovery:           workspaceRecovery{path: config.CheckpointPath, machine: config.Machine, fact: api.Recovery{State: api.RecoveryTracking}},
	}
	profiles, byKey := manager.qualifyProfiles(context.Background(), config.Profiles)
	manager.settings.Store(&runtimeSettings{profiles: profiles, byKey: byKey, shellPath: config.ShellPath, newThreadMaxPermission: config.NewThreadMaxPermission, revision: 1})
	return manager, nil
}

// runtimeSettings is the immutable launch snapshot shared with callers.
type runtimeSettings struct {
	profiles               []agentruntime.Profile
	byKey                  map[agentruntime.ProfileKey]agentruntime.Profile
	shellPath              string
	newThreadMaxPermission string
	revision               uint64
}

// The router verifies the installed Antigravity executable before offering ACP.
// Launch repeats the check and enforces the selected account policy.
func (manager *Manager) qualifyProfiles(ctx context.Context, configured []agentruntime.Profile) ([]agentruntime.Profile, map[agentruntime.ProfileKey]agentruntime.Profile) {
	profiles := slices.Clone(configured)
	byKey := make(map[agentruntime.ProfileKey]agentruntime.Profile, len(profiles))
	for i := range profiles {
		p := &profiles[i]
		if p.Provider == agentruntime.ProviderAntigravity {
			if reason := p.AntigravityEnrollment(); reason != "" {
				p.NativeAntigravity, p.ManagedAntigravity = false, false
				p.NativeUnavailable, p.ManagedUnavailable = reason, reason
			} else {
				if p.NativeAntigravity {
					if _, _, err := manager.checkNative(ctx, *p, nil); err != nil {
						p.NativeAntigravity, p.NativeUnavailable = false, err.Error()
					}
				} else if p.NativeUnavailable == "" {
					p.NativeUnavailable = "observer_unavailable"
				}
				p.NativeAssignment = p.NativeAntigravity && nativeResearchAvailable()
				_, err := manager.qualifiedProfile(ctx, *p, false, []string{"--agy-active"})
				p.ManagedAntigravity = err == nil
				if err != nil {
					p.ManagedUnavailable = err.Error()
				}
			}
		}
		byKey[p.Key] = *p
	}
	return profiles, byKey
}

// ApplySettings returns true if the requested settings are current, including when already applied.
// It returns false if cancellation prevented admission.
func (manager *Manager) ApplySettings(ctx context.Context, profiles []agentruntime.Profile, shellPath, newThreadMaxPermission string) bool {
	if err := manager.acquire(ctx); err != nil {
		return false
	}
	defer manager.release()
	profiles, byKey := manager.qualifyProfiles(ctx, profiles)
	current := manager.settings.Load()
	if current.shellPath == shellPath && current.newThreadMaxPermission == newThreadMaxPermission && slices.Equal(current.profiles, profiles) {
		return true
	}
	manager.settings.Store(&runtimeSettings{profiles: profiles, byKey: byKey, shellPath: shellPath, newThreadMaxPermission: newThreadMaxPermission, revision: manager.SettingsRevision() + 1})
	return true
}

func (manager *Manager) SettingsRevision() uint64 { return manager.settings.Load().revision }

// Profiles is the current snapshot's profiles; callers must not mutate it.
func (manager *Manager) Profiles() []agentruntime.Profile { return manager.settings.Load().profiles }

func (manager *Manager) acquire(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case manager.mutations <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		manager.release()
		return err
	}
	return nil
}
func (manager *Manager) release() { <-manager.mutations }

// List returns one admitted lifetime's sessions and
// the one settings snapshot their launch profiles and agents name. The
// inventory's B and E records prove that lifetime for every row and token
// through normalization. Epoch admission runs only for a lifetime List has
// not admitted, including an empty server. Native ownership precedes all writes.
func (manager *Manager) List(ctx context.Context) (Inventory, error) {
	inventory, terminalErr := manager.listTerminals(ctx)
	if terminalErr != nil {
		if ctx.Err() != nil {
			return Inventory{}, ctx.Err()
		}
		inventory.ObservedAt = time.Now().UTC()
		inventory.Profiles = manager.Profiles()
		inventory.TerminalUnavailable = true
		inventory.Recovery = api.Recovery{State: api.RecoveryTracking}
	}
	branches, err := manager.managedBranchSnapshot(ctx)
	if err != nil {
		return Inventory{}, err
	}
	writers, err := manager.savedWriters()
	if err != nil {
		return Inventory{}, err
	}
	for _, writer := range writers {
		if writer.awaitingRecoveryWriter() {
			writer, err = manager.confirmRecoveryWriter(ctx, writer)
			if err != nil {
				continue
			}
		}
		if writer.Target == nil || writer.Target.ConversationID == "" || writer.NotStarted {
			continue
		}
		session, err := manager.ResolveManaged(ctx, writer.Target.ConversationID)
		if err != nil || session.Agent.WorkerSocket != writer.Socket {
			continue
		}
		relation, _, err := branches.project(session.ConversationID, encodeFamily(session.family))
		if err == nil {
			session.Parent, session.ParentRevision = relation.Parent, relation.Revision
		} else {
			session.ParentUnresolved = true
		}
		inventory.Sessions = append(inventory.Sessions, session)
	}
	return inventory, ctx.Err()
}

// ObserveCurrentNative samples the local terminal service for the background
// projection. It never reads saved conversations or mutates terminal metadata.
func (manager *Manager) ObserveCurrentNative(ctx context.Context) (Inventory, error) {
	capture, err := manager.tmux.ReadCurrentInventory(ctx, manager.admittedServer())
	if err != nil {
		return Inventory{}, err
	}
	if capture.Server == (tmuxclient.ServerIdentity{}) || capture.Server.Epoch == "" {
		return Inventory{}, terminalServiceUnavailable(false)
	}
	if err := manager.requireManaged(ctx, tmuxclient.ServerObservation{Identity: capture.Server, SessionCount: len(capture.Rows)}, true); err != nil {
		return Inventory{}, err
	}
	owners, err := manager.tmux.ReadRawPanes(ctx, capture.Server)
	if err != nil {
		return Inventory{}, err
	}
	settings := manager.settings.Load()
	rows := make([]Session, 0, len(capture.Rows))
	for _, row := range capture.Rows {
		if ctx.Err() != nil {
			return Inventory{}, ctx.Err()
		}
		session := enrichOwnedSession(capture.Server, row, settings, owners[row.ID])
		session.TerminalStatus = api.UnknownStatus(api.ReasonNativeUnobserved)
		rows = append(rows, session)
	}
	return Inventory{ObservedAt: time.Now().UTC(), Sessions: rows, Server: capture.Server}, nil
}

func (manager *Manager) managedBranchSnapshot(ctx context.Context) (branchStore, error) {
	if err := manager.acquire(ctx); err != nil {
		return branchStore{}, err
	}
	defer manager.release()
	store, _ := manager.readBranches() // An unavailable branch is shown as unproven.
	return store, nil
}

func (manager *Manager) listTerminals(ctx context.Context) (Inventory, error) {
	settings := manager.settings.Load()
	if err := manager.acquire(ctx); err != nil {
		return Inventory{}, err
	}
	locked := true
	defer func() {
		if locked {
			manager.release()
		}
	}()
	capture, err := manager.tmux.ReadCurrentInventory(ctx, manager.admittedServer())
	if err != nil {
		return Inventory{}, err
	}
	if capture.Server == (tmuxclient.ServerIdentity{}) || capture.Server != manager.admittedServer() {
		observed, present, err := manager.tmux.InspectServer(ctx)
		if err != nil {
			return Inventory{}, err
		}
		if capture.Server != (tmuxclient.ServerIdentity{}) && (!present || observed.Identity != capture.Server) {
			return Inventory{}, terminalServiceUnavailable(false)
		}
		server, err := manager.admitServer(ctx, observed, present)
		if err != nil {
			return Inventory{}, err
		}
		capture, err = manager.tmux.ReadInventory(ctx, server)
		if err != nil {
			return Inventory{}, err
		}
	}
	var branches branchStore
	if len(capture.Rows) != 0 || manager.branchDirty {
		branches, _ = manager.readBranches() // nil Nodes means the sample cannot prove membership.
	}
	scan := manager.scanCapture(capture)
	// Raw inspection supplies both the title of the active application and its open target.
	raw, _ := manager.tmux.ReadRawPanes(ctx, capture.Server)
	rows, err := manager.normalizeCharacters(ctx, scan, capture.Server)
	if err == nil {
		rows, err = manager.normalizeNames(ctx, rows, scan.names, capture.Server, raw)
	}
	if err != nil {
		return Inventory{}, err
	}
	observedAt := time.Now().UTC()
	recovery := manager.recovery.fact
	manager.release()
	locked = false
	sessions := make([]Session, 0, len(rows))
	for _, row := range rows {
		if err = ctx.Err(); err != nil {
			break
		}
		session := enrichOwnedSession(capture.Server, row, settings, raw[row.ID])
		projectMembership(&session, row, branches)
		sessions = append(sessions, session)
	}
	if err != nil {
		return Inventory{}, err
	}
	return Inventory{ObservedAt: observedAt, Sessions: sessions, Profiles: settings.profiles, Recovery: recovery, Server: capture.Server}, nil
}

// Kill deletes only the captured session lifetime. Pane/process changes and
// display names do not participate in authority. The tmux queue owns the guard;
// one read classifies its refusal.
func (manager *Manager) Kill(ctx context.Context, input KillInput) error {
	if err := manager.acquire(ctx); err != nil {
		return err
	}
	var confirmed tmuxclient.ServerIdentity
	defer manager.finishMutation(ctx, &confirmed)

	server, err := parseLifetime(input.TmuxID, input.IdentityToken)
	if err != nil {
		return err
	}
	if err := manager.requireManagedLifetime(ctx, server); err != nil {
		return err
	}
	b, err := manager.readBranches()
	if err != nil {
		return err
	}
	c := b.claims(input.IdentityToken)
	if c.Unresolved || c.Fence == nil || !c.Fence.Dispatching || c.Fence.PreCut || c.Fence.ID != input.CloseID || len(c.Children) != 0 || c.pending() {
		return branchChanged()
	}
	if input.Managed == nil {
		surface, err := manager.closeSurface(ctx, input.TmuxID, input.IdentityToken)
		if err != nil {
			return err
		}
		if c.Fence.Root != surface.directRoot {
			return ErrTerminalTargetChanged
		}
	}
	var held agentWriter
	if (input.Managed != nil) != (c.Fence.Mode == "managed") {
		return branchChanged()
	}
	if input.Managed != nil {
		held, err = manager.stopClosingWriter(ctx, input, c.Fence.PaneID)
		if err != nil {
			return err
		}
	}
	killed, err := manager.tmux.KillSessionIfIdentity(ctx, input.TmuxID, server, c.Fence.PaneID, c.Fence.PanePID)
	if errors.Is(err, tmuxclient.ErrDispatchUnknown) {
		return ErrSessionDeleteUnknown
	}
	if err != nil {
		return err
	}
	if !killed {
		return manager.refused(ctx, input.TmuxID)
	}
	confirmed = server

	if err := manager.recordClosedWriters(input); err != nil {
		manager.failRecovery(osFailure(api.RecoveryPhaseCapture, "closed_conversation", err, api.RecoveryCauseIO), api.RecoveryDelayed)
	}
	if held.Socket != "" && !manager.waitForWriterExit(ctx, held, held.Boot) {
		return ErrManagedWriterExitUnconfirmed
	}
	if err := manager.sweepPaneWindows(ctx, server); err != nil {
		manager.failRecovery(osFailure(api.RecoveryPhaseCapture, "retained_window_cleanup", err, api.RecoveryCauseIO), api.RecoveryDelayed)
	}
	return nil
}

// A workspace pane runs the anchor client. Read foreground and cwd from the
// actual shell only while that exact anchor still occupies the sampled pane.
func rawForeground(row tmuxclient.InventoryRow, owners []tmuxclient.RawOwner) (tmuxclient.InventoryRow, *tmuxclient.RawOwner) {
	for i := range owners {
		owner := &owners[i]
		if owner.PaneID == row.PaneID && owner.OuterPID == row.PanePID {
			row.PanePID, row.CWD, row.Command = owner.ShellPID, owner.CWD, owner.Command
			return row, owner
		}
	}
	return row, nil
}

func enrichOwnedSession(server tmuxclient.ServerIdentity, row tmuxclient.InventoryRow, settings *runtimeSettings, owners []tmuxclient.RawOwner) Session {
	row, active := rawForeground(row, owners)
	session := enrichSession(server, row, settings)
	session.activeRawOwner = active
	if len(owners) == 0 && (session.Agent == nil || session.Agent.WorkerSocket == "" && session.Agent.Provider != agentruntime.ProviderAntigravity) && session.Connection == nil && session.foreground != nil {
		root, err := processinfo.Observe(processinfo.PID(row.PanePID))
		foreground := *session.foreground
		if err == nil && foreground.SessionID == root.SessionID && foreground.TerminalDevice == root.TerminalDevice {
			native, recognized := agentruntime.Classify(foreground)
			if (recognized && (native.Provider == agentruntime.ProviderCodex || native.Provider == agentruntime.ProviderClaude)) ||
				processinfo.InteractiveShellProcess(root, settings.shellPath) {
				session.directPID = row.PanePID
				session.directRoot = strconv.Itoa(row.PanePID) + "." + string(root.StartIdentity)
			}
		}
	}
	for _, owner := range owners {
		session.RawPanes = append(session.RawPanes, owner.RawPane)
		session.AttachedClients += owner.Viewers
	}
	return session
}

// enrichSession projects one inventory row of server and one foreground sample
// under one settings snapshot. server must be validated (admitted, or create's
// validated identity) and the row id came from tmux ingress, so the token needs
// no validation. A failed sample is recorded by ForegroundFailed; the session
// remains a terminal.
func enrichSession(server tmuxclient.ServerIdentity, row tmuxclient.InventoryRow, settings *runtimeSettings) Session {
	character, _ := catalog.Character(row.LocalSession.Character)
	panePID := processinfo.PID(row.PanePID)
	session := Session{
		TmuxID: row.ID, TmuxName: row.Name, NameMode: effectiveNameMode(row.Name, row.LocalSession.AutoName),
		IdentityToken: server.SessionToken(row.ID), Character: character,
		ActivePaneID: row.PaneID, AttachedClients: row.AttachedClients,
		CWD: row.CWD, ActiveCommand: row.Command, Group: group.DecodeMetadata(row.LocalSession.Group),
	}
	key := agentruntime.ProfileKey(row.LocalSession.Profile)
	launchProfile, valid := settings.byKey[key]
	if valid {
		session.LaunchProfile = key
	}
	if encoded := row.LocalSession.Objective; encoded != "" {
		objective, decodeErr := base64.RawURLEncoding.Strict().DecodeString(encoded)
		if decodeErr == nil && base64.RawURLEncoding.EncodeToString(objective) == encoded && validateObjective(string(objective)) == nil {
			session.Objective = string(objective)
		}
	}
	var foregroundErr error
	session.Agent, session.foreground, foregroundErr = observeAgent(panePID, settings.profiles, launchProfile.Provider != "")
	session.foregroundFailed = foregroundErr != nil
	if session.foreground != nil {
		foreground := *session.foreground
		if transport := connectionTransport(foreground); transport != "" {
			environment, err := processinfo.ObserveForegroundEnvironment(panePID, foreground)
			if errors.Is(err, processinfo.ErrForegroundMismatch) {
				session.Agent, session.foreground, session.foregroundFailed = nil, nil, true
				return session
			}
			session.Connection = &api.Connection{Transport: transport, ID: connectionID(environment)}
			session.Agent = nil
			session.CWD = ""
		}
	}
	if session.Agent != nil {
		session.AgentLabel = settings.byKey[session.Agent.Profile].Label
	}
	return session
}

func projectMembership(session *Session, row tmuxclient.InventoryRow, branches branchStore) {
	relation, birth, err := branches.project(session.IdentityToken, row.LocalSession.Family)
	session.Previous = birth.Previous
	if branches.Nodes == nil || err != nil {
		session.ParentUnresolved = true
		return
	}
	session.Parent, session.ParentRevision = relation.Parent, relation.Revision
}

// sessionScan is one inventory's rows with their name set and catalogue key
// use. recovery reads only names.
type sessionScan struct {
	names        map[string]struct{}
	rows         []tmuxclient.InventoryRow
	characterUse map[string]int
}

func (manager *Manager) scanCapture(capture tmuxclient.InventoryCapture) sessionScan {
	scan := sessionScan{names: make(map[string]struct{}, len(capture.Rows)), rows: capture.Rows, characterUse: make(map[string]int)}
	for _, row := range capture.Rows {
		scan.names[row.Name] = struct{}{}
		if character, valid := catalog.Character(row.LocalSession.Character); valid {
			scan.characterUse[character.Key]++
		}
	}
	return scan
}

// normalizeCharacters gives each row without a catalogue key the least-used
// one (docs/architecture.md, dwarves), written only while the session's
// format-visible raw value is the sampled one. A lost race re-reads the row
// once: a vanished session is omitted, a now-valid key is accepted, otherwise
// one more guarded attempt runs against the newly observed raw value.
func (manager *Manager) normalizeCharacters(ctx context.Context, scan sessionScan, server tmuxclient.ServerIdentity) ([]tmuxclient.InventoryRow, error) {
	rows := slices.Clone(scan.rows)
	pending := make([]int, 0)
	for i, row := range rows {
		if _, valid := catalog.Character(row.LocalSession.Character); !valid {
			pending = append(pending, i)
		}
	}
	sort.Slice(pending, func(i, j int) bool { return rows[pending[i]].ID < rows[pending[j]].ID })
	removed := make(map[string]bool)
	for _, index := range pending {
		id := rows[index].ID
		key := selectCharacter(scan.characterUse, server.Epoch+"\x00"+id).Key
		expected := rows[index].Format.Character
		for attempt := 0; ; attempt++ {
			applied, err := manager.tmux.AssignCharacterIfUnchanged(ctx, id, expected, key, server)
			if err != nil {
				return nil, err
			}
			if applied {
				// tmux printed the applied marker after the write in the same queue.
				rows[index].LocalSession.Character = key
				scan.characterUse[key]++
				break
			}
			capture, err := manager.tmux.ReadSession(ctx, id)
			if err != nil {
				return nil, err
			}
			if len(capture.Rows) == 0 {
				removed[id] = true
				break
			}
			if capture.Server != server {
				return nil, tmuxclient.WorkspaceSourceChanged
			}
			current := capture.Rows[0]
			if character, valid := catalog.Character(current.LocalSession.Character); valid {
				rows[index] = current
				scan.characterUse[character.Key]++
				break
			}
			if attempt == 1 {
				return nil, tmuxclient.WorkspaceTopologyChanged
			}
			expected = current.Format.Character
		}
	}
	return slices.DeleteFunc(rows, func(row tmuxclient.InventoryRow) bool { return removed[row.ID] }), nil
}

func selectCharacter(characterUse map[string]int, seed string) catalog.Entry {
	characters := catalog.Characters()
	selected := characters[0]
	selectedUse := characterUse[selected.Key]
	selectedScore := sha256.Sum256([]byte(seed + "\x00" + selected.Key))
	for _, character := range characters[1:] {
		use := characterUse[character.Key]
		score := sha256.Sum256([]byte(seed + "\x00" + character.Key))
		comparison := bytes.Compare(score[:], selectedScore[:])
		if use < selectedUse || use == selectedUse &&
			(comparison > 0 || comparison == 0 && character.Key > selected.Key) {
			selected = character
			selectedUse = use
			selectedScore = score
		}
	}
	return selected
}
