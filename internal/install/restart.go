package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/hostconfig"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalservice"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

type restartSelection struct {
	observed tmux.ServerObservation
	process  process.Observation
}

type restartSettings struct {
	config        sessions.Config
	path          string
	encoded       []byte
	adoptDetached bool
}

func (i *installer) prepareRuntimeRestart(ctx context.Context, config sessions.Config, before tmux.ServerObservation, present, predecessor bool) (*sessions.RuntimeRestart, error) {
	if predecessor {
		return sessions.PrepareRuntimeRestart(ctx, config, before, present, nil)
	}
	local, err := fleet.ReadLocal(i.dirs.State)
	if err != nil {
		return nil, err
	}
	store, err := lifecycle.Open(ctx, i.dirs.State, local.Machine, local.DeviceID, local.LifecycleGeneration)
	if err != nil {
		return nil, err
	}
	restart, err := sessions.PrepareRuntimeRestart(ctx, config, before, present, store.PlannedWorkerRecovery)
	return restart, errors.Join(err, store.Close())
}

func inspectRestartSelection(ctx context.Context) (restartSelection, error) {
	client, err := terminalClient()
	if err != nil {
		return restartSelection{}, err
	}
	observed, present, err := client.InspectServer(ctx)
	if err != nil || !present {
		return restartSelection{}, err
	}
	source, err := sessions.ObserveRestartProcess(ctx, observed.Identity)
	if err != nil {
		return restartSelection{}, err
	}
	return restartSelection{observed: observed, process: source}, nil
}

func (i *installer) restartConfiguration() (restartSettings, error) {
	local, err := fleet.ReadLocal(i.dirs.State)
	if err != nil {
		old, oldErr := fleet.ReadPredecessorAuthority(i.dirs.State, filepath.Join(i.dirs.Config, "machine-handle"))
		if oldErr != nil {
			return restartSettings{}, fmt.Errorf("installed settings cannot be read for terminal restart: %w", errors.Join(err, oldErr))
		}
		local = old.Local
	}
	handle, err := machine.Parse(local.Machine)
	if err != nil {
		return restartSettings{}, err
	}
	path := filepath.Join(i.dirs.State, "fleet.json")
	if local.Hub == local.Machine {
		path = filepath.Join(i.dirs.Config, "config.yaml")
	}
	encoded, err := os.ReadFile(path)
	if err != nil {
		return restartSettings{}, err
	}
	if local.Hub == local.Machine {
		parsed, err := hostconfig.Parse(encoded)
		if err != nil {
			return restartSettings{}, err
		}
		current, err := hostconfig.Resolve(parsed, local.Name, i.dirs.Home, local.Settings.Shell)
		if err != nil {
			return restartSettings{}, err
		}
		if current.Shell != local.Settings.Shell || !slices.Equal(current.Profiles, local.Settings.Profiles) {
			return restartSettings{}, errors.New("terminal settings differ from the installed gateway's accepted settings; apply them before restarting terminals")
		}
	}
	profiles := agentruntime.ResolveProfiles(local.Settings, i.dirs.Home)
	directory, err := workdir.New(i.dirs.Home, "")
	if err != nil {
		return restartSettings{}, err
	}
	// The path is the same installed dependency selected for the runtime job.
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		return restartSettings{}, err
	}
	return restartSettings{config: sessions.Config{NewThreadMaxPermission: local.Settings.NewThreadMaxPermission, Machine: handle, CheckpointPath: filepath.Join(i.dirs.State, "workspace.json"), TmuxPath: tmuxPath, WorkerExecutable: filepath.Join(i.dirs.Data, "current", "managed", "bin", "skid-managed-worker"), LaunchRouter: filepath.Join(i.dirs.Data, "current", "providers", "skid-agent-launch"), ShellPath: local.Settings.Shell, Workdir: directory, Profiles: profiles}, path: path, encoded: encoded}, nil
}

func (i *installer) preflightWorkers(ctx context.Context, settings restartSettings, retire bool, generation cutoverGeneration, prepareCheckpoint bool) (map[string]bool, error) {
	manager, err := sessions.New(settings.config)
	if err != nil {
		return nil, err
	}
	predecessor, orchestrationCutover := generation.predecessor(), generation.orchestration()
	var stoppedJournals map[string]string
	if generation == cutoverStoppedManagedThree {
		if err := checkPredecessorWorkerSockets(ctx, i.dirs.State, nil); err != nil {
			return nil, &ActionRequired{err}
		}
		if err := checkPredecessorDelegations(i.dirs.State); err != nil {
			return nil, err
		}
		if _, err := review.New(i.dirs.State, "", "").CheckStoppedManagedThreeWork(); err != nil {
			return nil, &ActionRequired{err}
		}
		manifest, err := sessions.ReadLegacyLaunchManifest(settings.config.CheckpointPath)
		if err != nil {
			return nil, &ActionRequired{err}
		}
		writers, err := qualifyPredecessor(ctx, manager, manifest, generation)
		if err != nil {
			return nil, &ActionRequired{err}
		}
		stoppedJournals = stoppedJournalThreads(writers)
	} else if generation != cutoverCurrent {
		if err := checkManagedOrchestrationCutover(i.dirs.State); err != nil {
			return nil, err
		}
	}
	if predecessor {
		if err := fleet.CheckPredecessorAdmissions(i.dirs.State); err != nil {
			return nil, &ActionRequired{err}
		}
		if generation != cutoverStoppedManagedThree {
			passage := review.New(i.dirs.State, settings.config.Machine.String(), "")
			check := passage.CheckPredecessorAdmissions
			if generation.managedThree() {
				check = passage.CheckManagedThreeAdmissions
			}
			if err := check(); err != nil {
				return nil, &ActionRequired{err}
			}
		}
	}
	inventory := manager.RetirementInventory
	if predecessor && !retire {
		inventory = manager.PredecessorRetirementInventory
	}
	rows, err := inventory(ctx)
	if err != nil {
		return nil, err
	}
	preservedSockets := map[string]bool{}
	if settings.adoptDetached && !retire && !orchestrationCutover {
		for _, row := range rows {
			if row.Managed && row.Detached && row.Compatible && row.DetachedSocket != "" {
				preservedSockets[row.DetachedSocket] = true
			}
		}
	}
	if predecessor {
		if _, err := checkPredecessorWorkers(ctx, i.dirs.State, preservedSockets, generation, stoppedJournals); err != nil {
			return nil, &ActionRequired{err}
		}
		retainedNative := rows
		if retire {
			retainedNative = nil
		}
		if err := manager.CheckPredecessorAdmissions(retainedNative); err != nil {
			return nil, &ActionRequired{err}
		}
	} else if orchestrationCutover {
		if err := checkPredecessorWorkerSockets(ctx, i.dirs.State, nil); err != nil {
			return nil, &ActionRequired{err}
		}
	}
	if predecessor || orchestrationCutover {
		if err := checkPredecessorStarts(ctx, rows); err != nil {
			return nil, &ActionRequired{err}
		}
	}
	var blockers []error
	retained := make(map[string]bool)
	for _, row := range rows {
		if predecessor && (row.Managed && !preservedSockets[row.DetachedSocket] || row.Native && (retire || row.NativeProcess.PID == 0) || row.ForegroundUnknown) {
			where := "detached writer"
			if row.PaneID != "" {
				where = "pane " + row.PaneID
			}
			blockers = append(blockers, fmt.Errorf("verify predecessor writer exit for %s before updating (%s)", where, row.Reason))
			continue
		}
		if !retire && !row.Managed {
			continue
		}
		if (!retire || row.Detached) && row.Compatible {
			// The worker imports code by its resolved interpreter path after the gateway exits.
			dir := filepath.Dir(filepath.Dir(filepath.Dir(row.Executable)))
			if filepath.Dir(dir) != filepath.Join(i.dirs.Data, "releases") || filepath.Join(dir, "managed", "bin", "python3.12") != row.Executable {
				dir = "" // An external or translated interpreter cannot identify its release.
			}
			retained[dir] = true
			continue
		}
		target := "detached worker"
		if row.PaneID != "" {
			target = "pane " + row.PaneID
		}
		if row.Profile != "" {
			target += " (" + row.Profile + ")"
		}
		if row.Thread != "" {
			target += fmt.Sprintf(" %s account %s thread %s", row.Provider, row.Account, row.Thread)
		}
		fmt.Fprintln(i.stdout, target, row.State, row.Reason)
		if row.State != "ready" || !retire {
			blockers = append(blockers, fmt.Errorf("%s: %s", target, row.Reason))
		}
	}
	if predecessor && len(blockers) != 0 {
		return nil, &ActionRequired{errors.Join(blockers...)}
	}
	if prepareCheckpoint {
		if err := manager.CheckPredecessorCheckpoint(rows); err != nil {
			return nil, &ActionRequired{err}
		}
	}
	return retained, errors.Join(blockers...)
}

func (i *installer) stopRestartSelection(ctx context.Context, terminal service, selected restartSelection, checkpoint *sessions.RuntimeRestart, settings restartSettings, reopenGateway *bool) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	current, err := os.ReadFile(settings.path)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, settings.encoded) {
		return errors.New("terminal configuration changed during restart preparation")
	}
	if err := checkpoint.Recheck(ctx); err != nil {
		return err
	}
	observed, err := terminalservice.Inspect(ctx, selected.observed, selected.process.PID != 0)
	if err != nil {
		return err
	}
	if observed.Server.PID != 0 &&
		(observed.Server.PID != selected.process.PID || observed.Server.StartIdentity != selected.process.StartIdentity) {
		return errors.New("the selected terminal source changed")
	}
	if err := checkpoint.Retire(ctx); err != nil {
		return err
	}
	switch observed.State {
	case terminalservice.Managed:
		*reopenGateway = false
		return i.stopObservedTerminal(ctx, terminal, observed)
	case terminalservice.Absent:
		*reopenGateway = false
		return i.stopService(ctx, terminal)
	case terminalservice.Unmanaged:
		if observed.Job.PID != 0 {
			return errors.New("the selected server conflicts with a running terminal service; repair the service before restarting terminals")
		}
	default:
		return errors.New("the selected terminal runtime cannot be inspected for shutdown")
	}
	client, err := terminalClient()
	if err != nil {
		return err
	}
	server := selected.observed.Identity
	// These are parsed epoch/digit values. The tmux queue guards the exact
	// lifetime; kill-server's deferred signal still requires the quiet interval.
	condition := fmt.Sprintf("#{&&:#{==:#{%s},%s},#{&&:#{==:#{pid},%s},#{==:#{start_time},%s}}}", tmux.ServerEpochOption, server.Epoch, server.PID, server.StartTime)
	*reopenGateway = false
	output, err := client.Output(ctx, "checkpointed-terminal-restart", "if-shell", "-F", condition, "kill-server", "display-message -p -l 'SKID_RESTART_SOURCE_CHANGED'")
	if err != nil {
		return fmt.Errorf("terminal shutdown completion is uncertain; the checkpoint is retained: %w", err)
	}
	if output == "SKID_RESTART_SOURCE_CHANGED" {
		return errors.New("the selected terminal source changed before shutdown")
	}
	return waitStopped(ctx, checkpoint.Process)
}
