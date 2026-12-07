package sessions

import (
	"context"
	"encoding/base64"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
	tmuxclient "github.com/NielsdaWheelz/skidbladnir/internal/tmux"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

// ErrCreateDispatchUnknown means a session may exist; callers must not replay.
var ErrCreateDispatchUnknown = errors.New("session creation completion is unknown")

func (manager *Manager) CreateTerminal(ctx context.Context, input TerminalInput) (ObservedSession, error) {
	return manager.create(ctx, createInput{TerminalInput: input}, nil)
}

// CreateShell starts a terminal at the selected-pane directory and in its group.
// The same create queue rechecks the source lifetime before dispatch.
func (manager *Manager) CreateShell(ctx context.Context, source ShellInput) (ObservedSession, error) {
	return manager.create(ctx, createInput{}, &source)
}

func requireLocalShellSource(row tmuxclient.InventoryRow) error {
	unavailable := newSessionError(ErrorWorkingDirectoryUnavailable, "The source directory is unavailable.")
	if row.PanePID <= 0 {
		return unavailable
	}
	foreground, err := processinfo.ObserveForeground(processinfo.PID(row.PanePID))
	if err != nil {
		return unavailable
	}
	if connectionTransport(foreground) != "" {
		return newSessionError(ErrorWorkingDirectoryUnavailable, "The source is a remote connection.")
	}
	if row.CWD == "" {
		return unavailable
	}
	return nil
}

func (manager *Manager) create(ctx context.Context, input createInput, shell *ShellInput) (ObservedSession, error) {
	if err := manager.acquire(ctx); err != nil {
		return ObservedSession{}, err
	}
	var confirmed tmuxclient.ServerIdentity
	defer manager.finishMutation(ctx, &confirmed)
	return manager.createLocked(ctx, input, shell, &confirmed)
}

func (manager *Manager) createLocked(ctx context.Context, input createInput, shell *ShellInput, confirmed *tmuxclient.ServerIdentity) (_ ObservedSession, resultErr error) {
	var sourceServer tmuxclient.ServerIdentity
	var sourceID string
	if shell != nil {
		server, row, err := manager.resolve(ctx, shell.TmuxID, shell.IdentityToken)
		if err != nil {
			return ObservedSession{}, err
		}
		raw, err := manager.tmux.ReadRawPanes(ctx, server)
		if err != nil {
			return ObservedSession{}, err
		}
		row, _ = rawForeground(row, raw[row.ID])
		if err := requireLocalShellSource(row); err != nil {
			return ObservedSession{}, err
		}
		sourceID, sourceServer = shell.TmuxID, server
		input.CWD, input.Group = row.CWD, group.DecodeMetadata(row.LocalSession.Group)
	}
	branches, err := manager.readBranches()
	if err != nil && input.Parent != nil {
		return ObservedSession{}, err
	}
	cwd, profile, err := manager.validateCreate(input)
	if err != nil {
		return ObservedSession{}, err
	}
	if input.Worker != nil && input.Worker.ProfileCommand == "" {
		return ObservedSession{}, errors.New("managed launch setup required: no qualified provider command")
	}
	native := input.assignmentLaunch
	if native == "" && input.NativeProfile != "" {
		native, err = manager.nativeCommand(ctx, profile, input.TerminalInput)
		if err != nil {
			return ObservedSession{}, err
		}
	}
	serverObservation, present, err := manager.tmux.InspectServer(ctx)
	if err != nil {
		return ObservedSession{}, err
	}
	server, err := manager.admitServer(ctx, serverObservation, present)
	if err != nil {
		return ObservedSession{}, err
	}
	if input.Parent != nil && input.Parent.Machine == manager.recovery.machine.String() {
		// A local parent can be guarded in the very queue that creates the child.
		// A remote parent is pinned by the trusted client's durable reservation.
		claims := branches.claims(input.Parent.IdentityToken)
		reservation := claims.Reservations[input.Admission]
		if claims.Unresolved || claims.Fence != nil || reservation.Disposition != api.BranchReserved || reservation.BirthRevision != "" ||
			reservation.Grant != nil || reservation.Machine != input.Parent.Machine || reservation.Parent != *input.Parent {
			return ObservedSession{}, branchChanged()
		}
		sourceID = input.Parent.TmuxID
		sourceServer, err = parseLifetime(sourceID, input.Parent.IdentityToken)
		if err != nil {
			return ObservedSession{}, err
		}
	}
	if sourceID != "" && server != sourceServer {
		return ObservedSession{}, sessionIdentityMismatch()
	}
	current, err := manager.tmux.ReadInventory(ctx, server)
	if err != nil {
		return ObservedSession{}, err
	}
	if input.Parent != nil {
		for _, row := range current.Rows {
			f, err := decodeFamily(row.LocalSession.Family)
			if err != nil {
				return ObservedSession{}, err
			}
			if f.Admission == input.Admission {
				return ObservedSession{}, branchChanged()
			}
		}
	}
	scan := manager.scanCapture(current)
	name := input.OptionalTmuxName
	if name == "" {
		prefix := string(profile.Key)
		if profile.Key == "" {
			prefix = "terminal"
		}
		name = generatedTmuxName(scan.names, prefix)
	} else if _, occupied := scan.names[name]; occupied {
		return ObservedSession{}, newSessionError(ErrorSessionNameConflict, "A tmux session already uses that name.")
	}
	character := selectCharacter(scan.characterUse, server.Epoch+"\x00"+name)
	commandArgs := []string{"-d", "-P", "-F", "#{session_id}", "-s", name}
	client := manager.tmux.WithShell(manager.settings.Load().shellPath)
	var terminal []string
	generation := ""
	if input.Worker == nil {
		generation = input.assignmentGeneration
		if generation == "" {
			generation = api.NewUUID()
		}
		terminal, err = client.RawTerminalCommand(cwd, generation, native, input.assignmentGeneration != "")
	} else {
		terminal, err = manager.agentTerminalCommand(client, cwd, profile.Key, input.Worker)
	}
	if err != nil {
		return ObservedSession{}, err
	}
	commandArgs = append(commandArgs, terminal...)
	exactName := "=" + name + ":"
	if profile.Key != "" {
		commandArgs = append(commandArgs, ";", "set-option", "-t", exactName, "--", "@skid_profile", string(profile.Key))
	}
	if input.OptionalTmuxName == "" {
		commandArgs = append(commandArgs, ";", "set-option", "-t", exactName, "--", tmuxclient.AutoNameOption, encodeAutoName(name))
	}
	commandArgs = append(commandArgs, ";", "set-option", "-t", exactName, "--", "@skid_character", character.Key)
	if input.Objective != "" {
		encodedObjective := base64.RawURLEncoding.EncodeToString([]byte(input.Objective))
		commandArgs = append(commandArgs, ";", "set-option", "-t", exactName, "--", "@skid_objective_b64", encodedObjective)
	}
	if input.Parent != nil {
		commandArgs = append(commandArgs, ";", "set-option", "-t", exactName, "--", tmuxclient.FamilyOption, encodeFamily(sessionFamily{Parent: input.Parent, Admission: input.Admission}))
	}
	if !input.Group.IsUnassigned() {
		encodedGroup := base64.RawURLEncoding.EncodeToString([]byte(input.Group.String()))
		commandArgs = append(commandArgs, ";", "set-option", "-t", exactName, "--", tmuxclient.GroupOption, encodedGroup)
	}
	commandArgs = append(commandArgs,
		";", "display-message", "-p", "-t", exactName,
		"#{"+tmuxclient.ServerEpochOption+"}|#{pid}|#{start_time}|#{session_id}")
	// A directory that vanished since validation fails the tmux client's chdir,
	// which maps to the same answer.
	output, accepted, err := manager.tmux.CreateSession(ctx, cwd, sourceID, server, commandArgs)
	if !accepted {
		if err != nil {
			var pathError *os.PathError
			if errors.As(err, &pathError) && pathError.Op == "chdir" {
				return ObservedSession{}, newSessionError(ErrorWorkingDirectoryUnavailable, "That directory is unavailable.")
			}
			return ObservedSession{}, err
		}
		return ObservedSession{}, sessionIdentityMismatch()
	}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(ErrCreateDispatchUnknown, resultErr)
		}
	}()
	if err != nil {
		return ObservedSession{}, err
	}
	firstLine, identityLine, separated := strings.Cut(output, "\n")
	if !separated || strings.ContainsRune(identityLine, '\n') {
		return ObservedSession{}, errors.New("tmux create returned an invalid identity transcript")
	}
	id := firstLine
	if !tmuxclient.ValidID(id, '$') {
		return ObservedSession{}, errors.New("tmux create returned an invalid session id")
	}
	identityFields := strings.Split(identityLine, "|")
	if len(identityFields) != 4 || identityFields[3] != id {
		return ObservedSession{}, errors.New("tmux create returned an invalid server identity")
	}
	createdServer, err := tmuxclient.ParseServerIdentity(identityFields[0], identityFields[1], identityFields[2])
	if err != nil || createdServer != server {
		return ObservedSession{}, errors.New("tmux create returned an invalid server identity")
	}
	created, err := manager.tmux.ReadSession(ctx, id)
	if err != nil {
		return ObservedSession{}, err
	}
	if len(created.Rows) == 0 {
		return ObservedSession{}, errors.New("created tmux session is absent from inventory")
	}
	if created.Server != server {
		return ObservedSession{}, tmuxclient.WorkspaceSourceChanged
	}
	// Under the mutation lock, this is the snapshot validateCreate admitted
	// the profile from.
	session := enrichSession(server, created.Rows[0], manager.settings.Load())
	if generation != "" {
		owners, err := manager.waitRawOwner(ctx, server, id, generation)
		if err != nil {
			return ObservedSession{ObservedAt: time.Now().UTC(), Session: session}, err
		}
		session = enrichOwnedSession(server, created.Rows[0], manager.settings.Load(), owners)
	}
	projectMembership(&session, created.Rows[0], branches)
	observed := ObservedSession{ObservedAt: time.Now().UTC(), Session: session}
	// The target is captured; a later failure retains it for the caller.
	if err := manager.RequireServer(ctx, server); err != nil {
		return observed, err
	}
	*confirmed = server
	return observed, nil
}

// agent-exec decodes the command in the initialized shell. The launch stays
// opaque to tmux and to the shell used to start the pane.
func (manager *Manager) agentTerminalCommand(client tmuxclient.Client, cwd string, profile agentruntime.ProfileKey, worker *workerLaunch) ([]string, error) {
	command, err := worker.command(filepath.Dir(manager.recovery.path), manager.recovery.machine.String(), profile, worker.ProfileCommand)
	if err != nil {
		return nil, err
	}
	command = "SKID_PROJECT_TERMINAL=" + quoteLaunchArgument(manager.projectTerminalHost()) + " " + command
	return client.TerminalCommand(cwd, base64.RawURLEncoding.EncodeToString([]byte(command)))
}

func mapWorkingDirectoryError(err error) error {
	switch code, _ := errors.AsType[workdir.Error](err); code {
	case workdir.Invalid:
		return newSessionError(ErrorWorkingDirectoryInvalid, "Use an absolute directory path or ~/… without terminal controls.")
	case workdir.Unavailable:
		return newSessionError(ErrorWorkingDirectoryUnavailable, "That directory is unavailable.")
	default:
		return err
	}
}

func generatedTmuxName(names map[string]struct{}, profile string) string {
	prefix := "skidbladnir-" + profile + "-"
	for suffix := 1; suffix < math.MaxInt; suffix++ {
		name := prefix + strconv.Itoa(suffix)
		if _, occupied := names[name]; !occupied {
			return name
		}
	}
	panic("unreachable generated session namespace exhaustion")
}

func (launch *workerLaunch) command(stateDir, environment string, profile agentruntime.ProfileKey, profileCommand string) (string, error) {
	if !api.ValidUUID(launch.LaunchID) || len(launch.Key) != 16 || profile == "" {
		return "", errors.New("invalid managed worker birth")
	}
	socket := managedworker.SocketPath(stateDir, launch.Key)
	if len(socket) > 103 {
		return "", managedworker.ErrSocketUnavailable
	}
	if err := os.MkdirAll(filepath.Dir(socket), 0700); err != nil {
		return "", errors.Join(managedworker.ErrSocketUnavailable, err)
	}
	results := managedworker.ResultDirectory(stateDir)
	if err := os.MkdirAll(results, 0700); err != nil {
		return "", err
	}
	inputKey, err := managedworker.PrepareInputKey(stateDir, socket)
	if err != nil {
		return "", err
	}
	assignments := []string{
		"SKID_MANAGED_EXECUTION=" + quoteLaunchArgument(managedworker.ExecutionBackend),
		"SKID_LAUNCH_ID=" + quoteLaunchArgument(launch.LaunchID),
		"SKID_MANAGED_INPUT_KEY_FILE=" + quoteLaunchArgument(inputKey),
		"SKID_MANAGED_SOCKET=" + quoteLaunchArgument(socket),
		"SKID_MANAGED_PROFILE=" + quoteLaunchArgument(string(profile)),
		"SKID_MANAGED_RESULTS=" + quoteLaunchArgument(results),
		"SKID_RESUME_THREAD=" + quoteLaunchArgument(launch.ResumeThread),
		"SKID_RETAINED_ACCOUNT=" + quoteLaunchArgument(launch.RetainedAccount),
		"SKID_RESTORE_ARCHIVE=''",
	}
	if launch.RestoreArchive != "" {
		assignments[len(assignments)-1] = "SKID_RESTORE_ARCHIVE=" + quoteLaunchArgument(launch.RestoreArchive)
	}
	var parent, mode string
	if from := launch.SideChatFrom; from != nil {
		parent, mode = from.Target.Thread, "side"
		if from.ThroughTurn != "" {
			mode = "fork"
		}
	}
	assignments = append(assignments,
		"SKID_MANAGED_ENVIRONMENT="+quoteLaunchArgument(environment),
		"SKID_SWITCH_APP="+quoteLaunchArgument(launch.SwitchThread),
		"SKID_MANAGED_NEW_THREAD_PERMISSION="+quoteLaunchArgument(launch.NewThreadPermission),
		"SKID_FORK_PARENT="+quoteLaunchArgument(parent),
		"SKID_FORK_MODE="+quoteLaunchArgument(mode),
		"SKID_FORK_TURN="+quoteLaunchArgument(launch.ForkTurn),
		"SKID_FORK_NATIVE="+quoteLaunchArgument(launch.ForkNative))
	assignments = append(assignments, "SKID_CHECKPOINT_RESTORE="+strconv.FormatBool(launch.CheckpointRestore))
	return strings.Join(append(assignments, profileCommand), " "), nil
}

func (manager *Manager) waitRawOwner(parent context.Context, server tmuxclient.ServerIdentity, id, generation string) ([]tmuxclient.RawOwner, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	// The native attached client registers asynchronously after tmux creates its outer pane.
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		raw, err := manager.tmux.ReadRawPanes(ctx, server)
		if err != nil {
			return nil, err
		}
		for _, owner := range raw[id] {
			if owner.Generation == generation {
				return raw[id], nil
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}
