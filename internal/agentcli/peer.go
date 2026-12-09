package agentcli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/appdir"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func preparePeer(ctx context.Context, request *fleetclient.Request, client *fleetclient.Client) {
	machine := client.Self()
	if request.Text == "" || request.Operation != "send" && request.Operation != "reply" && request.Operation != "start" || request.PeerSource.Foreground != nil {
		return
	}
	if value := os.Getenv("SKID_REPLY_TO"); value != "" {
		// A stale stamped address must never retarget to the current tmux pane.
		source, err := fleetclient.DecodePeerSource(value)
		if err != nil || source.Machine != machine || source.Foreground == nil || !api.ValidPeerForeground(*source.Foreground) {
			return
		}
		if source.ConversationID != "" {
			origin, err := managedCaller(ctx, client)
			if err == nil && source.Reference == origin.Reference && *source.Foreground == *origin.Foreground {
				request.PeerSource = origin
			}
		} else if callerHasAncestor(process.PID(source.Foreground.PID), process.StartIdentity(source.Foreground.StartIdentity)) {
			request.PeerSource = source
		}
		return
	}
	if origin, err := managedCaller(ctx, client); err == nil {
		request.PeerSource = origin
		return
	}
	ref, panePID, err := callerTerminal(ctx, machine, true)
	if err != nil {
		return
	}
	foreground, err := process.ObserveForeground(panePID)
	if err != nil {
		return
	}
	environment, err := process.ObserveForegroundEnvironment(panePID, foreground)
	agent, recognized := agentruntime.ManagedForeground(foreground, environment)
	if err != nil || !recognized {
		return
	}
	// Inherited tmux variables outlive the agent that originally exported
	// them. Require a short kernel ancestry proof of the current foreground.
	if callerHasAncestor(foreground.PID, foreground.StartIdentity) {
		if after, err := process.ObserveForeground(panePID); err == nil && after == foreground {
			request.PeerSource = peerSource(ref, agent.Provider, foreground)
		}
	}
}

// Read the host's current writers. In particular an ACP or Codex tool child
// can live in another OS session with an entirely scrubbed environment.
func managedCaller(ctx context.Context, client *fleetclient.Client) (fleetclient.PeerSource, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	machine := client.Self()
	inventory := client.InventoryMachine(ctx, machine)
	if !inventory.OK {
		return fleetclient.PeerSource{}, inventory.Error
	}
	for _, row := range inventory.Value.(fleetclient.Peer).Sessions {
		a := row.Agent
		if row.Ref.Machine != machine || row.Ref.ConversationID == "" || row.Open.Kind != "managed" || a == nil || row.Connection != nil {
			continue
		}
		foreground := api.PeerForeground{Provider: a.Provider, PID: a.PID, StartIdentity: a.StartIdentity}
		if api.ValidPeerForeground(foreground) && callerHasAncestor(process.PID(a.PID), process.StartIdentity(a.StartIdentity)) {
			return fleetclient.PeerSource{Reference: row.Ref.Reference, Foreground: &foreground}, nil
		}
	}
	return fleetclient.PeerSource{}, errors.New("caller does not belong to a skid session")
}

func callerHasAncestor(want process.PID, start process.StartIdentity) bool {
	for pid := process.PID(os.Getpid()); pid > 1; {
		parent, err := process.Observe(pid)
		if err != nil || parent.ParentPID == pid {
			return false
		}
		if pid == want {
			return parent.StartIdentity == start
		}
		pid = parent.ParentPID
	}
	return false
}

// StampPeer describes the process about to exec the provider. Its caller must
// preserve pid across exec. Issuing a return address still requires the live
// foreground to match this description.
func StampPeer(ctx context.Context, provider string, pid int) (string, error) {
	var native agentruntime.Provider
	switch provider {
	case "codex":
		native = agentruntime.ProviderCodex
	case "claude":
		native = agentruntime.ProviderClaude
	default:
		return "", errors.New("unknown peer provider")
	}
	directory, err := appdir.State()
	if err != nil {
		return "", err
	}
	local, err := fleet.ReadLocal(directory)
	if err != nil {
		return "", err
	}
	ref, _, err := callerTerminal(ctx, local.Machine, true)
	if err != nil {
		return "", err
	}
	observed, err := process.Observe(process.PID(pid))
	if err != nil {
		return "", err
	}
	return peerSource(ref, native, observed).Encode(), nil
}

func peerSource(ref fleetclient.Reference, provider agentruntime.Provider, observed process.Observation) fleetclient.PeerSource {
	return fleetclient.PeerSource{
		Reference: ref,
		Foreground: &api.PeerForeground{
			Provider: provider.String(), PID: int64(observed.PID), StartIdentity: string(observed.StartIdentity),
		},
	}
}

// callerTerminal reads the inherited client socket without starting a
// server. The gateway validates this session lifetime and selected pane again.
func callerTerminal(ctx context.Context, machine string, active bool) (fleetclient.Reference, process.PID, error) {
	unavailable := errors.New("peer terminal unavailable")
	pane := os.Getenv("TMUX_PANE")
	// A socket path can contain commas. Only the last two components
	// are numeric. TMUX stores the session id without its dollar sign.
	environment := os.Getenv("TMUX")
	last := strings.LastIndexByte(environment, ',')
	if last < 0 {
		return fleetclient.Reference{}, 0, unavailable
	}
	prior := strings.LastIndexByte(environment[:last], ',')
	if prior < 1 {
		return fleetclient.Reference{}, 0, unavailable
	}
	socket, pid := environment[:prior], environment[prior+1:last]
	sessionID := "$" + environment[last+1:]
	if !tmux.ValidID(pane, '%') || !tmux.ValidID(sessionID, '$') {
		return fleetclient.Reference{}, 0, unavailable
	}
	child, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	const format = "#{session_id} #{pane_id} #{@skid_server_epoch} #{pid} #{start_time} #{pane_pid}"
	args := []string{"list-panes", "-s", "-t", sessionID, "-F", format}
	if active {
		args = []string{"display-message", "-p", "-t", sessionID, format}
	}
	command := exec.CommandContext(child, "tmux", append([]string{"-N", "-S", socket}, args...)...)
	command.WaitDelay = 100 * time.Millisecond
	output, err := command.Output()
	if err != nil {
		return fleetclient.Reference{}, 0, unavailable
	}
	var fields []string
	for line := range strings.SplitSeq(string(output), "\n") {
		row := strings.Fields(line)
		if len(row) == 6 && row[0] == sessionID && row[1] == pane && row[3] == pid {
			fields = row
			break
		}
	}
	if fields == nil {
		return fleetclient.Reference{}, 0, unavailable
	}
	server, err := tmux.ParseServerIdentity(fields[2], fields[3], fields[4])
	panePID, pidErr := strconv.Atoi(fields[5])
	if err != nil || server.Epoch == "" || pidErr != nil || panePID <= 0 {
		return fleetclient.Reference{}, 0, unavailable
	}
	return fleetclient.Reference{Machine: machine, TmuxID: sessionID, PaneID: pane,
		IdentityToken: server.SessionToken(sessionID)}, process.PID(panePID), nil
}

// A live tmux environment can be inherited by an unrelated process. Confirm
// that the actual caller descends from the pane's process, including shells.
func delegateParent(ctx context.Context, client *fleetclient.Client) (fleetclient.PeerSource, error) {
	source, lookupErr := managedCaller(ctx, client)
	if lookupErr == nil {
		return source, nil
	}
	ref, panePID, err := callerTerminal(ctx, client.Self(), false)
	if err == nil {
		pane, err := process.Observe(panePID)
		if err == nil && callerHasAncestor(panePID, pane.StartIdentity) {
			return fleetclient.PeerSource{Reference: ref}, nil
		}
	}
	return fleetclient.PeerSource{}, lookupErr
}

func liveDelegateParent(ctx context.Context, client *fleetclient.Client, source fleetclient.PeerSource) (api.LiveTarget, error) {
	current := client.CurrentPeer(ctx, source.Machine)
	if !current.OK {
		return api.LiveTarget{}, current.Error
	}
	var selected api.LiveTarget
	for _, session := range current.Value.(fleetclient.Peer).Sessions {
		for _, target := range session.LiveTargets {
			var match bool
			if raw, native := fleetclient.RawTerminalForLive(target); native {
				match = raw.Reference.SessionEqual(source.Reference) && raw.PaneID == source.PaneID
			} else if binding, managed := target.Binding.(api.ManagedBinding); managed && source.Foreground != nil && session.Agent != nil {
				a := session.Agent
				match = binding.Conversation == source.ConversationID && a.Provider == source.Foreground.Provider &&
					a.PID == source.Foreground.PID && a.StartIdentity == source.Foreground.StartIdentity
			}
			if match {
				if selected.Valid() {
					return api.LiveTarget{}, errors.New("ambiguous parent")
				}
				selected = target
			}
		}
	}
	if !selected.Valid() {
		return api.LiveTarget{}, errors.New("parent changed")
	}
	return selected, nil
}
