package sessions

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
	tmuxclient "github.com/NielsdaWheelz/skidbladnir/internal/tmux"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

// ErrCreateDispatchUnknown means a session may exist; callers must not replay.
var ErrCreateDispatchUnknown = errors.New("session creation completion is unknown")

func (manager *Manager) Create(ctx context.Context, input CreateInput) (ObservedSession, error) {
	return manager.create(ctx, input, nil)
}

// CreateShell starts a terminal at the selected-pane directory and in its group.
// The same create queue rechecks the source lifetime before dispatch.
func (manager *Manager) CreateShell(ctx context.Context, source ShellInput) (ObservedSession, error) {
	return manager.create(ctx, CreateInput{Kind: LaunchTerminal}, &source)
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

func (manager *Manager) create(ctx context.Context, input CreateInput, shell *ShellInput) (_ ObservedSession, resultErr error) {
	if err := manager.acquire(ctx); err != nil {
		return ObservedSession{}, err
	}
	var confirmed, sourceServer tmuxclient.ServerIdentity
	defer manager.finishMutation(ctx, &confirmed)
	var sourceID string
	if shell != nil {
		server, row, err := manager.resolve(ctx, shell.TmuxID, shell.IdentityToken)
		if err != nil {
			return ObservedSession{}, err
		}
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
	if input.Worker == nil && (input.Interface == api.InterfaceManaged || input.Interface == api.InterfaceAuto && profile.Managed) {
		input.Worker = &WorkerLaunch{}
	}
	if input.Worker != nil && manager.InstalledPassageProtocol(ctx) != api.PassageProtocol {
		return ObservedSession{}, managedworker.ErrPassageProtocol
	}
	command, err := launchCommand(profile, input.Model, input.Effort)
	if err != nil {
		return ObservedSession{}, err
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
		if input.Kind == LaunchTerminal {
			prefix = "terminal"
		}
		name = generatedTmuxName(scan.names, prefix)
	} else if _, occupied := scan.names[name]; occupied {
		return ObservedSession{}, newSessionError(ErrorSessionNameConflict, "A tmux session already uses that name.")
	}
	character := selectCharacter(scan.characterUse, server.Epoch+"\x00"+name)
	commandArgs := []string{"-d", "-P", "-F", "#{session_id}", "-s", name}
	// The launch is command text, opaque to every hop until
	// agent-exec decodes it for the initialized shell (one binary produces and
	// consumes it).
	launch := ""
	if input.Worker != nil {
		command, err = input.Worker.command(filepath.Dir(manager.recovery.path), command)
		if err != nil {
			return ObservedSession{}, err
		}
	}
	if input.Kind == LaunchAgent {
		launch = base64.RawURLEncoding.EncodeToString([]byte(command))
	}
	terminal, err := manager.tmux.WithShell(manager.settings.Load().shellPath).TerminalCommand(cwd, launch)
	if err != nil {
		return ObservedSession{}, err
	}
	commandArgs = append(commandArgs, terminal...)
	exactName := "=" + name + ":"
	if input.Kind == LaunchAgent {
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
	projectMembership(&session, created.Rows[0], branches)
	observed := ObservedSession{ObservedAt: time.Now().UTC(), Session: session}
	// The target is captured; a later failure retains it for the caller.
	if err := manager.RequireServer(ctx, server); err != nil {
		return observed, err
	}
	confirmed = server
	return observed, nil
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

// Run the configured command after shell initialization so aliases, account
// selection and tool configuration remain the profile's responsibility.
func (launch *WorkerLaunch) command(stateDir, profileCommand string) (string, error) {
	key := launch.Key
	if key == nil {
		key = make([]byte, 16)
		rand.Read(key)
	}
	socket := managedworker.SocketPath(stateDir, key)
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
		"SKID_MANAGED_INPUT_KEY_FILE=" + quoteLaunchArgument(inputKey),
		"SKID_MANAGED_SOCKET=" + quoteLaunchArgument(socket),
		"SKID_MANAGED_RESULTS=" + quoteLaunchArgument(results),
	}
	if f := launch.Fork; f != nil {
		assignments = append(assignments,
			"SKID_REVIEW_THREAD="+quoteLaunchArgument(f.Thread),
			"SKID_REVIEW_CUTOFF="+quoteLaunchArgument(f.Cutoff),
			"SKID_REVIEW_EVIDENCE="+quoteLaunchArgument(f.Evidence),
			"SKID_REVIEW_SETTINGS="+quoteLaunchArgument(f.Settings))
	}
	return strings.Join(append(assignments, profileCommand), " "), nil
}
