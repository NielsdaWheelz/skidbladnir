package tmux

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

// EmptyRetirement retains the outgoing client's path and exact server lifetimes.
type EmptyRetirement struct {
	servers []retirementServer
	version string
}

type retirementServer struct {
	client   Client
	identity ServerIdentity
	process  process.Observation
}

func (client Client) PrepareEmptyRetirement(ctx context.Context, incomingVersion string) (EmptyRetirement, error) {
	version, err := exec.CommandContext(ctx, client.path, "-V").Output()
	if err != nil {
		return EmptyRetirement{}, err
	}
	name, outgoing, valid := strings.Cut(strings.TrimSpace(string(version)), " ")
	if !valid || name != "tmux" || !tmuxCommandTokenPattern.MatchString(outgoing) {
		return EmptyRetirement{}, WorkspaceProtocolInvalid
	}
	retirement := EmptyRetirement{version: outgoing}
	for _, socket := range [...]Client{client.rawServer(), client} {
		before, present, err := socket.InspectServer(ctx)
		if err != nil {
			return EmptyRetirement{}, err
		}
		if !present {
			continue
		}
		running, err := socket.Output(ctx, "identify-retirement-version", "display-message", "-p", "#{version}")
		if err != nil {
			return EmptyRetirement{}, err
		}
		if running == incomingVersion {
			continue
		}
		if running != outgoing {
			return EmptyRetirement{}, WorkspaceSourceChanged
		}
		if before.SessionCount != 0 {
			return EmptyRetirement{}, fmt.Errorf("waiting for existing terminals (%d)", before.SessionCount)
		}
		pid, err := strconv.Atoi(before.Identity.PID)
		if err != nil {
			return EmptyRetirement{}, err
		}
		kernel, err := process.Observe(process.PID(pid))
		if err != nil {
			return EmptyRetirement{}, err
		}
		after, present, err := socket.InspectServer(ctx)
		if err != nil {
			return EmptyRetirement{}, err
		}
		if !present || before != after {
			return EmptyRetirement{}, WorkspaceSourceChanged
		}
		retirement.servers = append(retirement.servers, retirementServer{socket, before.Identity, kernel})
	}
	return retirement, nil
}

// Retire arms ordinary exit on emptiness. The server itself decides when the
// last session is gone, and a racing birth keeps the server alive.
func (retirement EmptyRetirement) Retire(ctx context.Context) error {
	for _, server := range retirement.servers {
		conditions := append(serverLifetimeConditions(server.identity),
			"#{==:#{server_sessions},0}", "#{==:#{exit-unattached},0}",
			"#{==:#{version},"+formatLiteral(retirement.version)+"}")
		marker, err := server.client.Output(ctx, "arm-empty-retirement", "if-shell", "-F",
			andFormatConditions(conditions),
			commandText("set-option", "-s", "exit-empty", "on")+" ; "+commandText("display-message", "-p", "-l", appliedMarker),
			commandText("display-message", "-p", "-l", identityMismatchMarker))
		if err != nil {
			return err
		}
		if marker != appliedMarker {
			return errors.New("tmux changed or has live terminals. wait for drain")
		}
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for _, server := range retirement.servers {
		for {
			current, err := process.Observe(server.process.PID)
			if errors.Is(err, process.ErrProcessAbsent) || err == nil && current.StartIdentity != server.process.StartIdentity {
				break
			}
			if err != nil {
				return err
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("waiting for tmux %d to drain: %w", current.PID, ctx.Err())
			case <-ticker.C:
			}
		}
	}
	return nil
}

// ProbePaneClient uses the same guarded open as an ordinary visit. The fixture
// is a single short-lived process on the running server selected by the caller.
func (client Client) ProbePaneClient(ctx context.Context, server ServerIdentity) (result error) {
	output, ran, err := client.CreateSession(ctx, "", "", server, []string{
		"-d", "-x", "80", "-y", "24", "-P", "-F", "#{session_id}|#{pane_id}|#{pane_pid}", "--", "/bin/sleep", "15",
	})
	if err != nil {
		return err
	}
	if !ran {
		return WorkspaceSourceChanged
	}
	fields := strings.Split(output, "|")
	if len(fields) != 3 || !ValidID(fields[0], '$') || !ValidID(fields[1], '%') {
		return WorkspaceProtocolInvalid
	}
	pid, err := strconv.Atoi(fields[2])
	if err != nil || pid < 1 {
		return WorkspaceProtocolInvalid
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		removed, err := client.KillSessionIfIdentity(cleanup, fields[0], server, fields[1], pid)
		if !removed && err == nil {
			err = errors.New("pane-client probe fixture changed before cleanup")
		}
		result = errors.Join(result, err)
	}()
	visit, err := client.AttachPane(ctx, ctx, PaneTarget{
		Server: server, SessionID: fields[0], PaneID: fields[1], ProcessID: pid,
	}, nil, 80, 24, false)
	if err != nil {
		return err
	}
	return visit.Close()
}
