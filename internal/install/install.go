package install

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/appdir"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/hostconfig"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalservice"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

type installer struct {
	dirs           appdir.Directories
	stdout, stderr io.Writer
}

// release.json is signed, same-release data, so it is decoded tolerantly.
type releaseManifest struct {
	Platform  string `json:"platform"`
	SourceSHA string `json:"sourceSha"`
	Version   string `json:"version"`
}

// v0.37.0 was the last release with the native launch and delegated job routes.
func (m releaseManifest) predecessor() bool {
	return m.Version != "" && !versionBefore("v0.37.0", m.Version)
}

func (m releaseManifest) retainedBasePane() bool {
	return m.Version == "v0.40.2" && m.SourceSHA == "75380f8092dba3994246003528853e1487107aaf"
}

func readManifest(path string) (releaseManifest, error) {
	var manifest releaseManifest
	data, err := os.ReadFile(path)
	if err != nil {
		return manifest, err
	}
	err = json.Unmarshal(data, &manifest)
	if err == nil && !versionPattern.MatchString(manifest.Version) {
		return releaseManifest{}, errors.New("installed release version is invalid")
	}
	return manifest, err
}

// NewerBrowser identifies the installed executable and version from one release directory.
func NewerBrowser(running string) (version, executable string) {
	if !versionPattern.MatchString(running) {
		return "", ""
	}
	dirs, err := appdir.All()
	if err != nil {
		return "", ""
	}
	dir, err := filepath.EvalSymlinks(filepath.Join(dirs.Data, "current"))
	if err != nil {
		return "", ""
	}
	manifest, err := readManifest(filepath.Join(dir, "release.json"))
	if err != nil || !versionBefore(running, manifest.Version) {
		return "", ""
	}
	executable = filepath.Join(dir, "skidbladnir")
	if info, err := os.Stat(executable); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", ""
	}
	return manifest.Version, executable
}

var help = map[string]string{
	"install": `usage: skid install [--version vX.Y.Z] [--source-sha SHA] [--archive PATH --signature PATH] [--restart-terminals]
       skid install --check-terminals

install a signed skid release on this computer: the latest stable release, the
--version given, or a local --archive with its detached --signature. --source-sha
requires an exact source commit in the signed release. activate the fleet-pinned
tmux first. the installer can install missing tailscale. skid links ~/.local/bin/skid, adds its marked
blocks to your shell startup files, which put ~/.local/bin on PATH, and starts
its services. settings and private state are kept; a release older than the
installed one is refused. terminal runtime replacement requires closed tmux
sessions, unless --restart-terminals explicitly selects the default server for
checkpointed restart. finish terminal work and pause session creation first.
the restart requires a fresh complete checkpoint and a confirmed resume target
for every recognized agent. shells are rebuilt; running processes are stopped.
--check-terminals reports both tmux servers, retirement blockers and outstanding predecessor admissions.
`,
	"update": `usage: skid update [--version vX.Y.Z] [--source-sha SHA] [--archive PATH --signature PATH] [--restart-terminals]
       skid update --check-terminals
       skid update --retire-empty-tmux /absolute/path/to/outgoing-client

replace the installed release with the latest stable release or the one given,
as skid install does. --source-sha requires an exact source commit in the signed
release. gateway-only updates leave terminals running. terminal
runtime replacement requires closed sessions or explicit --restart-terminals,
which checkpoints and stops the selected default server before recovery.
finish work and pause session creation; provider resume requests do not prove
successful resume, and shell process state is not preserved.
--check-terminals reports both tmux servers, retirement blockers and outstanding predecessor admissions.
--retire-empty-tmux belongs to the fleet quiet window. publish the pinned tmux first,
then retire empty old servers using the retained outgoing client.
`,
	"uninstall": `usage: skid uninstall

require closed tmux sessions and an empty checkpoint, turn off tailscale serve
on https port 8443, stop skid's services, and remove
~/.local/bin/skid, the installed releases, the service files and skid's shell
blocks. settings, private state, provider data and shared packages remain.
`,
}

// A cleanup failure is a failure even if the operation also requires action.
func cleanupError(result, cleanup error, operation string) error {
	if cleanup == nil {
		return result
	}
	if result != nil {
		return fmt.Errorf("%v; %s: %w", result, operation, cleanup)
	}
	return fmt.Errorf("%s: %w", operation, cleanup)
}

// Run installs, updates or uninstalls skid. Every path it writes is fixed and
// skid's by name: releases/*, current, bin/skid, the service files and two marked
// shell blocks. Install overwrites them, uninstall deletes them, and nothing else
// is recorded.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) (result error) {
	action := args[0]
	flags := flag.NewFlagSet(action, flag.ContinueOnError)
	// The caller reports parse errors; -h and --help print help below.
	flags.SetOutput(io.Discard)
	version, sourceSHA, archive, signature := new(string), new(string), new(string), new(string)
	restartTerminals, checkTerminals := new(bool), new(bool)
	retireTmux := new(string)
	if action != "uninstall" {
		version = flags.String("version", "", "")
		sourceSHA = flags.String("source-sha", "", "")
		archive = flags.String("archive", "", "")
		signature = flags.String("signature", "", "")
		restartTerminals = flags.Bool("restart-terminals", false, "")
		checkTerminals = flags.Bool("check-terminals", false, "")
	}
	if action == "update" {
		retireTmux = flags.String("retire-empty-tmux", "", "")
	}
	err := flags.Parse(args[1:])
	if errors.Is(err, flag.ErrHelp) {
		_, err = io.WriteString(stdout, help[action])
		return err
	}
	if err != nil {
		return fmt.Errorf("%w; see skid %s --help", err, action)
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected installation argument")
	}
	if (*archive == "") != (*signature == "") {
		return errors.New("--archive and --signature must be supplied together")
	}
	if *version != "" && !versionPattern.MatchString(*version) {
		return errors.New("version must be vMAJOR.MINOR.PATCH")
	}
	if *sourceSHA != "" && !sourceSHAPattern.MatchString(*sourceSHA) {
		return errors.New("source-sha must be 40 lowercase hexadecimal characters")
	}
	dirs, err := appdir.All()
	if err != nil {
		return err
	}
	i := installer{dirs: dirs, stdout: stdout, stderr: stderr}
	current := filepath.Join(dirs.Data, "current")
	if *checkTerminals {
		if flags.NFlag() != 1 {
			return errors.New("--check-terminals must run alone")
		}
		client, err := terminalClient()
		if err != nil {
			return err
		}
		if err := i.reportCodexServers(ctx, client, false); err != nil {
			return err
		}
		settings, err := i.restartConfiguration()
		if err != nil {
			return err
		}
		installed, err := readManifest(filepath.Join(current, "release.json"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		predecessor, err := i.needsPredecessorCheck(installed)
		if err != nil {
			return err
		}
		generation, err := i.crossesManagedOrchestration(ctx, installed)
		if err != nil {
			return err
		}
		if predecessor {
			generation = generation.withPredecessor()
		}
		// This predecessor must be upgraded without retiring its terminals.
		_, err = i.preflightWorkers(ctx, settings, generation != cutoverStoppedManagedThree, generation, false)
		return err
	}
	if err = os.MkdirAll(dirs.State, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dirs.State, "install.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer func() { result = cleanupError(result, lock.Close(), "installation lock close failed") }()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("another skid installation operation is running")
	}
	if *retireTmux != "" {
		if flags.NFlag() != 1 {
			return errors.New("--retire-empty-tmux must run alone")
		}
		return i.retireEmptyTerminals(ctx, *retireTmux)
	}
	if err := i.checkGatewayBinding(ctx); err != nil {
		return err
	}
	if action == "uninstall" {
		return i.uninstall(ctx)
	}
	if err = platform(ctx); err != nil {
		return err
	}
	installed, err := readManifest(filepath.Join(current, "release.json"))
	if errors.Is(err, os.ErrNotExist) {
		if action == "update" {
			return errors.New("skid is not installed; run skid install")
		}
	} else if err != nil {
		return fmt.Errorf("installed release unreadable: %w", err)
	}
	// The ordinary path refuses foreign servers; the explicit restart selects
	// one exact default lifetime and never silently retargets during installation.
	var selection *restartSelection
	if _, lookupErr := exec.LookPath("tmux"); lookupErr == nil {
		if *restartTerminals {
			chosen, selectionErr := inspectRestartSelection(ctx)
			if selectionErr != nil {
				return selectionErr
			}
			selection = &chosen
		} else {
			if _, _, err = i.inspectTerminal(ctx, false); err != nil {
				return err
			}
		}
	}
	releases := filepath.Join(dirs.Data, "releases")
	if err = os.MkdirAll(releases, 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(releases, ".stage-")
	if err != nil {
		return err
	}
	var retainStage bool
	defer func() {
		if !retainStage {
			result = cleanupError(result, os.RemoveAll(stage), "installation staging cleanup failed")
		}
	}()
	if *archive == "" {
		if *version == "" {
			if *version, err = latest(ctx); err != nil {
				return err
			}
		}
		name := "skidbladnir-" + runtime.GOOS + "-" + runtime.GOARCH + ".tar.gz"
		*archive = filepath.Join(stage, "archive.tar.gz")
		*signature = filepath.Join(stage, "archive.sig")
		base := "https://github.com/NielsdaWheelz/skidbladnir/releases/download/" + *version + "/"
		if err = download(ctx, base+name, *archive); err != nil {
			return err
		}
		if err = download(ctx, base+name+".sig", *signature); err != nil {
			return err
		}
	}
	if err = verify(*archive, *signature); err != nil {
		return err
	}
	payload := filepath.Join(stage, "payload")
	if err = os.Mkdir(payload, 0700); err != nil {
		return err
	}
	if err = extract(*archive, payload); err != nil {
		return err
	}
	manifest, err := validate(ctx, payload, *version, *sourceSHA)
	if err != nil {
		return err
	}
	// Installed metadata keeps its stable path for diagnosis and recovery.
	if err = os.Rename(filepath.Join(payload, "release-v4.json"), filepath.Join(payload, "release.json")); err != nil {
		return err
	}
	// An empty installed version (nothing installed) is never newer.
	if versionBefore(manifest.Version, installed.Version) {
		return errors.New("release downgrade refused; recover matching private state deliberately before reinstalling")
	}
	zdir, err := zshDirectory(ctx, i.dirs.Home)
	if err != nil {
		return err
	}
	if err = i.dependencies(ctx); err != nil {
		return err
	}
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		return err
	}
	terminal := i.terminalService(tmuxPath)
	runtimeChange, err := i.runtimeChanged(ctx, payload, terminal)
	if err != nil {
		return err
	}
	// A directory exchange leaves the old tree at the staged source. Keep the
	// runtime outside the gateway payload before either tree can be published.
	runtimeSource := filepath.Join(payload, "terminal-runtime")
	stagedRuntime := filepath.Join(stage, "terminal-runtime")
	if !runtimeChange {
		if err = os.RemoveAll(runtimeSource); err != nil {
			return err
		}
	} else if runtime.GOOS == "darwin" {
		if err = os.Rename(runtimeSource, stagedRuntime); err != nil {
			return fmt.Errorf("terminal runtime staging failed: %w", err)
		}
	}
	var before tmux.ServerObservation
	var present bool
	var terminalSource terminalservice.Source
	var restartConfig restartSettings
	predecessor, err := i.needsPredecessorCheck(installed)
	if err != nil {
		return err
	}
	if *restartTerminals {
		chosen, selectionErr := inspectRestartSelection(ctx)
		if selectionErr != nil {
			return selectionErr
		}
		if selection != nil && (chosen.observed.Identity != selection.observed.Identity || chosen.process.StartIdentity != selection.process.StartIdentity) {
			return errors.New("the selected terminal server changed during release preparation")
		}
		selection = &chosen
		before, present = chosen.observed, chosen.process.PID != 0
	} else {
		before, terminalSource, err = i.inspectTerminal(ctx, runtimeChange)
		if err != nil {
			return err
		}
		present = terminalSource.Present()
	}
	lifecycleMigration := false
	var recoveryUpgrade, recoveryFenced, stoppedCutoverPublished bool
	handlePath := filepath.Join(i.dirs.Config, "machine-handle")
	if _, statErr := os.Stat(filepath.Join(i.dirs.State, "fleet.json")); statErr == nil {
		state, readErr := fleet.ReadLocal(i.dirs.State)
		if readErr != nil || state.LifecycleGeneration == "" {
			if _, err := fleet.ReadPredecessorAuthority(i.dirs.State, filepath.Join(i.dirs.Config, "machine-handle")); err != nil {
				return &ActionRequired{errors.Join(readErr, err)}
			}
			lifecycleMigration = true
			if runtimeChange || *restartTerminals {
				return &ActionRequired{errors.New("this upgrade must preserve the running terminal service; install without replacing the terminal runtime")}
			}
		} else {
			authority, err := fleet.ReadRecoveryAuthority(i.dirs.State, handlePath)
			if err != nil {
				return &ActionRequired{err}
			}
			recoveryUpgrade, recoveryFenced = authority.Upgrade, authority.Fenced
			if !recoveryUpgrade && terminalSource.Present() && !runtimeChange && !*restartTerminals {
				// An already published conversion can still have its original
				// terminal lifetime. A gateway-only update must keep it too.
				backup := filepath.Join(i.dirs.State, "lifecycle-before-"+authority.Local.LifecycleGeneration)
				if _, err := os.Stat(filepath.Join(backup, stoppedWorkArchive, "manifest.json")); err == nil {
					if err := verifyStoppedManagedArchive(i.dirs.State, backup); err != nil {
						return &ActionRequired{err}
					}
					stoppedCutoverPublished = true
				} else if !errors.Is(err, os.ErrNotExist) {
					return &ActionRequired{err}
				}
			}
			if (recoveryUpgrade || recoveryFenced) && *restartTerminals {
				return &ActionRequired{errors.New("convert session recovery with the existing terminal service before requesting a terminal restart")}
			}
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	} else if err := fleet.CheckMissingFleet(handlePath); err != nil {
		return &ActionRequired{err}
	}
	predecessor = predecessor || lifecycleMigration
	generation, err := i.crossesManagedOrchestration(ctx, installed)
	if err != nil {
		return err
	}
	if predecessor {
		generation = generation.withPredecessor()
	}
	predecessor = generation.predecessor()
	orchestrationCutover := generation.orchestration()
	if *restartTerminals || installed.Version != "" || predecessor || orchestrationCutover || recoveryUpgrade || recoveryFenced {
		restartConfig, err = i.restartConfiguration()
		if err != nil {
			return err
		}
		restartConfig.adoptDetached = lifecycleMigration
		// A native daemon can hold its conversation after the terminal server exits.
		if _, err = i.preflightWorkers(ctx, restartConfig, *restartTerminals, generation, false); err != nil {
			return err
		}
	}
	var retainedBasePane bool
	if !runtimeChange && !*restartTerminals {
		var retained *retainedTerminal
		if terminalSource.Present() {
			switch {
			case lifecycleMigration && installed.retainedBasePane() || stoppedCutoverPublished:
				retained = &retainedTerminal{source: terminalSource, version: tmux.RetainedBasePaneVersion}
			case recoveryUpgrade || recoveryFenced:
				retained = &retainedTerminal{source: terminalSource, version: "3.8-skid3"}
			}
		}
		if retained != nil {
			// The installed launch path is unchanged. Verify what it will
			// execute next without retiring the exact server holding work now.
			if err := requirePinnedTerminalClient(ctx, tmuxPath); err != nil {
				return err
			}
		}
		ready, err := i.waitTerminal(ctx, retained, false)
		if err != nil {
			return err
		}
		if (lifecycleMigration || recoveryUpgrade) && ready.source != terminalSource {
			return tmux.WorkspaceSourceChanged
		}
		retainedBasePane = ready.version == tmux.RetainedBasePaneVersion
	}
	completed := ""
	retry := fmt.Sprintf("bash install %s --source-sha %s", manifest.Version, manifest.SourceSHA)
	defer func() {
		if result != nil && completed != "" {
			result = fmt.Errorf("%s; installation incomplete: %w", completed, result)
		}
	}()
	if err = i.stopGateway(ctx); err != nil {
		if predecessor || orchestrationCutover {
			return fmt.Errorf("gateway shutdown incomplete: %w; keep callers paused, repair the shutdown error and rerun the verified bootstrap: %s", err, retry)
		}
		return fmt.Errorf("gateway shutdown failed: %w", err)
	}
	completed = "gateway stopped"
	var restartCheckpoint *sessions.RuntimeRestart
	reopenGateway := installed.Version != "" && !recoveryFenced
	defer func() {
		if restartCheckpoint != nil {
			result = cleanupError(result, restartCheckpoint.Close(), "checkpoint writer release failed")
		}
		if result == nil {
			return
		}
		if predecessor || orchestrationCutover {
			switch {
			case reopenGateway:
				result = fmt.Errorf("%w; previous gateway remains stopped with its release and service definitions in place. keep callers paused. to recover, run %s, verify the original version with skid status --json, settle any reported ids and retry", result, i.reopenCommands())
			default:
				selected, readErr := readManifest(filepath.Join(current, "release.json"))
				if installed.Version == "" && errors.Is(readErr, os.ErrNotExist) {
					result = fmt.Errorf("%w; preserve the retained state from the previous uninstall. recover any unresolved work with its verified original release; after settlement retry %s", result, retry)
				} else if readErr != nil {
					result = fmt.Errorf("%w; cannot identify current/release.json: %v. keep callers paused and restore the installed metadata before retrying %s", result, readErr, retry)
				} else {
					result = fmt.Errorf("%w; current selects %s at %s. keep callers paused, preserve the checkpoint, repair the reported error and rerun the verified bootstrap: %s", result, selected.Version, selected.SourceSHA, retry)
				}
			}
		} else if reopenGateway {
			reopen, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
			defer cancel()
			if err := i.startGateway(reopen, installed.Version); err != nil {
				result = cleanupError(result, err, "previous gateway restart failed")
			} else {
				completed = "previous gateway reopened; terminal service preserved"
			}
		}
	}()
	final := filepath.Join(releases, manifest.Version+"-"+manifest.SourceSHA)
	var retained map[string]bool
	if predecessor || orchestrationCutover {
		// The old gateway could have admitted work after the online inventory.
		// Keep it stopped on refusal. Only the operator can reopen old intake.
		if err = gatewayAddressFree(); err != nil {
			return err
		}
	}
	if reopenGateway || predecessor || orchestrationCutover || recoveryUpgrade || recoveryFenced || *restartTerminals {
		// Check again with intake stopped, including when only tmux will restart.
		prepareCheckpoint := predecessor && !runtimeChange && !*restartTerminals
		if retained, err = i.preflightWorkers(ctx, restartConfig, *restartTerminals, generation, prepareCheckpoint); err != nil {
			return err
		}
	}
	if !*restartTerminals && (reopenGateway || predecessor || orchestrationCutover || recoveryUpgrade || recoveryFenced) {
		// An admitted shell can still need its original router even across
		// several updates before a worker becomes visible.
		after, currentSource, err := i.inspectTerminal(ctx, false)
		if err != nil {
			return err
		}
		if (lifecycleMigration || recoveryUpgrade) && currentSource != terminalSource {
			return tmux.WorkspaceSourceChanged
		}
		if after.SessionCount != 0 {
			client, err := terminalClient()
			if err != nil {
				return err
			}
			starts, err := client.AgentStartPanes(ctx, after.Identity)
			if err != nil {
				return err
			}
			for _, start := range starts {
				if start.Release == "current" {
					retained[""] = true
				} else if start.Release != "" {
					retained[filepath.Join(releases, start.Release)] = true
				}
			}
		}
	}
	if retained[final] || retained[""] {
		if _, err := os.Lstat(final); err == nil {
			return &ActionRequired{errors.New("close the managed sessions and launch panes using this release before reinstalling its files")}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	// A child OOM policy is reloadable. Keep it out of the unit definition
	// whose replacement requires draining tmux. Both startup paths reload the
	// user manager, including ordinary updates which start only the gateway.
	if runtime.GOOS == "linux" {
		if err = writeTerminalOOMPolicy(terminal); err != nil {
			return fmt.Errorf("terminal oom policy installation failed: %w", err)
		}
	}
	if runtimeChange || *restartTerminals {
		if *restartTerminals {
			capture, cancel := context.WithTimeout(ctx, 10*time.Second)
			restartCheckpoint, err = i.prepareRuntimeRestart(capture, restartConfig.config, before, present, predecessor)
			cancel()
			if err != nil {
				return err
			}
			fmt.Fprintf(stdout, "validated terminal restart: %d sessions, %d panes, %d agent resume targets\n", restartCheckpoint.Sessions, restartCheckpoint.Panes, restartCheckpoint.AgentPanes)
			if predecessor {
				reopenGateway = false // Retirement can already change checkpoint and terminal state.
			}
			if err = i.stopRestartSelection(ctx, terminal, *selection, restartCheckpoint, restartConfig, &reopenGateway); err != nil {
				return err
			}
			completed = "gateway and checkpointed terminal source stopped"
		} else {
			// The stopped gateway cannot repopulate the checkpoint after this read.
			after, drained, inspectErr := i.inspectTerminal(ctx, true)
			if inspectErr != nil {
				return inspectErr
			}
			if drained != terminalSource {
				return errors.New("the drained tmux server lifetime changed; " + drainInstructions)
			}
			reopenGateway = false
			if err = i.stopTerminal(ctx, terminal, after, drained.Present()); err != nil {
				return fmt.Errorf("terminal service shutdown failed: %w", err)
			}
			completed = "gateway and drained terminal service stopped"
		}
		if runtimeChange && runtime.GOOS == "darwin" {
			retainStage, err = replaceDirectory(stagedRuntime, filepath.Join(dirs.Data, "terminal-runtime"), filepath.Join(stage, "previous-runtime"))
			if err != nil {
				return fmt.Errorf("terminal runtime replacement failed: %w", err)
			}
		}
		if runtimeChange {
			if err = writeServiceFile(terminal.path, terminal.text); err != nil {
				return fmt.Errorf("terminal service definition failed: %w", err)
			}
		}
		if err = i.startService(ctx, terminal); err != nil {
			return fmt.Errorf("terminal service startup failed: %w", err)
		}
		ready, readyErr := i.waitTerminal(ctx, nil, false)
		if readyErr != nil {
			return fmt.Errorf("terminal service readiness failed: %w", readyErr)
		}
		terminalSource = ready.source
		completed = "terminal service replaced and ready; gateway stopped"
	}

	releaseRouter := filepath.Join(payload, "providers", "skid-agent-launch")
	if lifecycleMigration {
		// A stopped predecessor has no protocol for invalidating delayed
		// admissions. Keep it offline on any uncertain conversion result.
		reopenGateway = false
		config := restartConfig.config
		config.LaunchRouter = releaseRouter
		publishing, convertErr := i.convertSessionLifecycle(ctx, config, terminalSource, generation)
		if publishing {
			completed = "session lifecycle authority publication started"
		}
		if convertErr != nil {
			return &ActionRequired{fmt.Errorf("session lifecycle conversion needs attention: %w", convertErr)}
		}
		completed = "session lifecycle authority published · existing runtimes preserved"
	}
	if recoveryUpgrade || recoveryFenced {
		publishing, convertErr := i.convertRecoverySessions(ctx, releaseRouter, terminalSource)
		if publishing {
			reopenGateway = false
			completed = "session recovery authority publication started"
		}
		if convertErr != nil {
			return &ActionRequired{fmt.Errorf("session recovery conversion needs attention: %w", convertErr)}
		}
		completed = "session recovery authority published"
	}
	if err = os.MkdirAll(dirs.Config, 0700); err != nil {
		return err
	}
	config, err := os.OpenFile(filepath.Join(dirs.Config, "config.yaml"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		_, err = config.WriteString(hostconfig.DefaultYAML)
		if err = errors.Join(err, config.Close()); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return err
	}
	if err = os.MkdirAll(dirs.Bin, 0755); err != nil {
		return err
	}
	if err = replaceLink(filepath.Join(dirs.Bin, "skid"), filepath.Join(current, "skidbladnir")); err != nil {
		return err
	}
	if err = i.addShellBlocks(zdir); err != nil {
		return err
	}
	// Each service file is replaced atomically. The previous gateway still
	// has its original definition until the first replacement succeeds.
	for _, s := range i.gatewayServices() {
		if err = writeServiceFile(s.path, s.text); err != nil {
			return err
		}
		reopenGateway = false
	}
	if installed.Version != "" && !lifecycleMigration && !predecessor {
		// Keep the old intake stopped once close receipt conversion is possible.
		// Reopening it after a later installation error would admit old keys.
		if err = i.migrateCloseReceipts(ctx, restartConfig.config); err != nil {
			return &ActionRequired{err}
		}
	}
	retainStage, err = replaceDirectory(payload, final, filepath.Join(stage, "replaced"))
	if err != nil {
		return err
	}
	if err = replaceLink(current, final); err != nil {
		return err
	}
	completed = "gateway release installed; terminal service ready"
	if restartCheckpoint != nil {
		if err = restartCheckpoint.Close(); err != nil {
			return fmt.Errorf("checkpoint writer release failed: %w", err)
		}
		restartCheckpoint = nil
	}
	if err = i.startGateway(ctx, manifest.Version); err != nil {
		return fmt.Errorf("release installed; service startup failed: %w", err)
	}
	if err := i.clearRetainedHost(); err != nil {
		return fmt.Errorf("release installed; retained installation metadata cleanup failed: %w", err)
	}
	// Only a ready gateway supersedes unoccupied releases. An unidentified live
	// worker can still need any of them. A later update collects them after exit.
	entries, err := os.ReadDir(releases)
	if err != nil {
		return fmt.Errorf("release installed; pruning failed: %w", err)
	}
	for _, entry := range entries {
		path := filepath.Join(releases, entry.Name())
		if path == final || path == stage || retained[path] || retained[""] {
			continue
		}
		if err = os.RemoveAll(path); err != nil {
			return fmt.Errorf("release installed; pruning failed: %w", err)
		}
	}
	if *restartTerminals {
		fmt.Fprintf(stdout, "installed %s; terminal service ready; gateway ready; checkpoint recovery requested\n", manifest.Version)
	} else if runtimeChange {
		fmt.Fprintf(stdout, "installed %s; terminal service replaced and ready; gateway ready\n", manifest.Version)
	} else {
		fmt.Fprintf(stdout, "updated gateway to %s; terminal service unchanged; gateway ready\n", manifest.Version)
	}
	if retainedBasePane {
		fmt.Fprintln(stdout, "desktop clipboard forwarding is unavailable on the retained terminal server; it returns with the next terminal service start")
	}
	fmt.Fprintln(stdout, "local shells need no provider or tailscale login")
	// The installer's PATH is the invoking shell's.
	if !slices.Contains(filepath.SplitList(os.Getenv("PATH")), dirs.Bin) {
		fmt.Fprintln(stdout, `new login and interactive shells find skid; in this one, run: export PATH="$HOME/.local/bin:$PATH"`)
	}
	return nil
}

// validate admits a verified payload for this host. The signature already
// proves the contents; this proves the host can run them.
func validate(ctx context.Context, payload, version, sourceSHA string) (releaseManifest, error) {
	// Predecessor installers require one of these manifests before they stop services.
	for _, predecessor := range []string{"release.json", "release-v2.json", "release-v3.json"} {
		if _, err := os.Lstat(filepath.Join(payload, predecessor)); !errors.Is(err, os.ErrNotExist) {
			return releaseManifest{}, errors.Join(errors.New("unexpected predecessor archive manifest"), err)
		}
	}
	manifest, err := readManifest(filepath.Join(payload, "release-v4.json"))
	if err != nil {
		return manifest, err
	}
	if manifest.Platform != runtime.GOOS+"-"+runtime.GOARCH {
		return manifest, errors.New("release is for another platform")
	}
	if version != "" && manifest.Version != version {
		return manifest, errors.New("archive version differs from requested release")
	}
	if sourceSHA != "" && manifest.SourceSHA != sourceSHA {
		return manifest, errors.New("signed release differs from the reviewed source SHA")
	}
	if runtime.GOOS == "darwin" {
		for _, artifact := range []struct{ path, id string }{
			{filepath.Join(payload, "skidbladnir"), "dev.niels.skidbladnir.gateway"},
			{filepath.Join(payload, "Skid.app"), "dev.niels.skidbladnir"},
			{filepath.Join(payload, "terminal-runtime", "SkidTerminals.app"), "dev.niels.skidbladnir.terminals"},
		} {
			if err = verifyMacSignature(ctx, artifact.path, artifact.id); err != nil {
				return manifest, err
			}
		}
	}
	output, err := exec.CommandContext(ctx, filepath.Join(payload, "skidbladnir"), "version").Output()
	if err != nil || string(output) != manifest.Version+" "+manifest.SourceSHA+"\n" {
		return manifest, errors.New("release executable identity check failed")
	}
	router := filepath.Join(payload, "providers", "skid-agent-launch")
	info, err := os.Stat(router)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0755 {
		return manifest, errors.New("release provider launcher is missing or not executable")
	}
	worker := filepath.Join(payload, "managed", "bin", "skid-managed-worker")
	if err := runtimeIdentity(ctx, worker, managedworker.ExecutionBackend, "--managed-execution"); err != nil {
		return manifest, fmt.Errorf("release managed worker identity check failed: %w", err)
	}
	// The protocol probes are deliberately inert. Load both native adapters
	// and their extension modules before changing any installed service.
	imports, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	libexec := filepath.Join(payload, "managed", "libexec")
	probe := exec.CommandContext(imports, filepath.Join(payload, "managed", "bin", "python3.12"), "-I", "-B", filepath.Join(libexec, "check-imports.py"))
	probe.Env = []string{"PATH=/usr/bin:/bin"}
	if err = probe.Run(); err != nil {
		return manifest, fmt.Errorf("release managed worker dependencies could not load: %w", err)
	}
	if err := runtimeIdentity(ctx, filepath.Join(libexec, "skid-workflow-node"), "skid-workflows/1", filepath.Join(libexec, "skid-workflow.mjs"), "--version"); err != nil {
		return manifest, fmt.Errorf("release workflow engine identity check failed: %w", err)
	}
	return manifest, nil
}

func runtimeIdentity(ctx context.Context, executable, expected string, args ...string) error {
	output, err := runtimeProtocol(ctx, executable, args...)
	if err != nil {
		return err
	}
	if output != expected+"\n" {
		return errors.New("unexpected execution protocol")
	}
	return nil
}

func runtimeProtocol(ctx context.Context, executable string, args ...string) (string, error) {
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	command := exec.CommandContext(check, executable, args...)
	command.Env = []string{"PATH=/usr/bin:/bin"}
	output, err := command.Output()
	if check.Err() != nil {
		return "", check.Err()
	}
	return string(output), err
}

func (i *installer) uninstall(ctx context.Context) (result error) {
	completed := ""
	defer func() {
		if result != nil && completed != "" {
			result = fmt.Errorf("%s; removal incomplete: %w", completed, result)
		}
	}()
	paths := []string{filepath.Join(i.dirs.Data, "current"), filepath.Join(i.dirs.Data, "terminal-runtime"), filepath.Join(i.dirs.Bin, "skid")}
	releases := filepath.Join(i.dirs.Data, "releases")
	payloads, err := os.ReadDir(releases)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, entry := range payloads {
		if entry.Name() != retainedHost {
			paths = append(paths, filepath.Join(releases, entry.Name()))
		}
	}
	for _, s := range append(i.gatewayServices(), i.terminalService("")) {
		paths = append(paths, s.ownedFiles()...)
	}
	installed := false
	for _, path := range paths {
		if _, err := os.Lstat(path); err == nil {
			installed = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if !installed {
		fmt.Fprintln(i.stdout, "no skid installation files found; nothing removed")
		return nil
	}
	// No route, service or file changes precede the drain and checkpoint proof.
	_, before, err := i.inspectTerminal(ctx, true)
	if err != nil {
		return err
	}
	// zsh runs the user's .zshenv and can fail, so it runs before any side effect.
	zdir, err := zshDirectory(ctx, i.dirs.Home)
	if err != nil {
		return err
	}
	if err = i.stopGateway(ctx); err != nil {
		return fmt.Errorf("gateway shutdown failed; removal incomplete: %w", err)
	}
	completed = "gateway stopped"
	after, drained, err := i.inspectTerminal(ctx, true)
	if err != nil {
		return fmt.Errorf("gateway stopped; removal refused: %w", err)
	}
	if drained != before {
		return errors.New("gateway stopped; the drained tmux server lifetime changed; " + drainInstructions)
	}
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		return err
	}
	terminal := i.terminalService(tmuxPath)
	if err = i.stopTerminal(ctx, terminal, after, drained.Present()); err != nil {
		return fmt.Errorf("gateway stopped; terminal service shutdown failed; removal incomplete: %w", err)
	}
	completed = "gateway and drained terminal service stopped"
	// skid connect points tailscale serve's https:8443 at the gateway. A host that
	// never connected, or whose tailscale is down, warns and continues.
	if tailscale, err := TailscalePath(); err == nil {
		routeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err = command(routeCtx, io.Discard, io.Discard, tailscale, "serve", "--https=8443", "off")
		cancel()
		if err != nil {
			fmt.Fprintf(i.stderr, "tailscale serve --https=8443 off failed (%v); if a route remains, run it by hand\n", err)
		}
	}
	if err = removeShellBlocks(i.dirs.Home, zdir); err != nil {
		return err
	}
	if err := i.recordUninstalledHost(ctx); err != nil {
		return err
	}
	paths = []string{filepath.Join(i.dirs.Bin, "skid"), filepath.Join(i.dirs.Data, "current")}
	services := append(i.gatewayServices(), terminal)
	for _, s := range services {
		if runtime.GOOS == "linux" {
			if _, err = os.Stat(s.path); err == nil {
				if err = command(ctx, i.stdout, i.stderr, "systemctl", "--user", "disable", s.name); err != nil {
					return fmt.Errorf("services stopped; disabling %s failed: %w", s.name, err)
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		paths = append(paths, s.ownedFiles()...)
	}
	for _, path := range paths {
		if err = os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	for _, entry := range payloads {
		if entry.Name() != retainedHost {
			if err := os.RemoveAll(filepath.Join(releases, entry.Name())); err != nil {
				return err
			}
		}
	}
	if err = os.RemoveAll(filepath.Join(i.dirs.Data, "terminal-runtime")); err != nil {
		return err
	}
	if runtime.GOOS == "linux" {
		// Other drop-ins belong to the operator.
		if err = os.Remove(filepath.Dir(terminal.path + terminalOOMDropIn)); err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOTEMPTY) {
			return err
		}
		if err = command(ctx, i.stdout, i.stderr, "systemctl", "--user", "daemon-reload"); err != nil {
			return err
		}
	}
	fmt.Fprintln(i.stdout, "gateway and drained terminal service removed; settings, private state, provider data and shared packages retained")
	return nil
}

// writeAtomic replaces path in one rename, so readers see the old or the new
// bytes, never a truncated file.
func writeAtomic(path string, data []byte, mode os.FileMode) error {
	temporary, err := os.CreateTemp(filepath.Dir(path), ".skid-")
	if err != nil {
		return err
	}
	_, err = temporary.Write(data)
	if err == nil {
		err = temporary.Chmod(mode)
	}
	if err == nil {
		err = temporary.Sync()
	}
	err = errors.Join(err, temporary.Close())
	if err == nil {
		err = os.Rename(temporary.Name(), path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(temporary.Name()))
	}
	return nil
}

// replaceDirectory reports when staging must be kept to recover a displaced tree.
func replaceDirectory(source, target, previous string) (retainStage bool, err error) {
	if _, err = os.Lstat(target); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, os.Rename(source, target)
		}
		return false, err
	}
	err = exchangeDirectory(source, target, filepath.Dir(previous))
	if err == nil {
		return false, nil
	}
	if errno, ok := err.(syscall.Errno); !ok || !errors.Is(errno, errors.ErrUnsupported) {
		return false, &os.LinkError{Op: "exchange", Old: source, New: target, Err: err}
	}
	if err = os.Rename(target, previous); err != nil {
		// This name was absent in our private stage. A server can move the
		// old tree there and lose its acknowledgement.
		if _, inspect := os.Lstat(previous); !errors.Is(inspect, os.ErrNotExist) {
			return true, fmt.Errorf("inspect displaced installation at %s: %w", previous, errors.Join(err, inspect))
		}
		return false, err
	}
	err = os.Rename(source, target)
	if err != nil {
		if restore := os.Rename(previous, target); restore != nil {
			return true, fmt.Errorf("%w; could not restore displaced installation from %s: %w", err, previous, restore)
		}
	}
	return false, err
}

func replaceLink(path, target string) error {
	temporary, e := os.CreateTemp(filepath.Dir(path), ".skid-link-")
	if e != nil {
		return e
	}
	name := temporary.Name()
	if e = errors.Join(temporary.Close(), os.Remove(name)); e != nil {
		return e
	}
	if e = os.Symlink(target, name); e != nil {
		return e
	}
	if e = os.Rename(name, path); e != nil {
		return errors.Join(e, os.Remove(name))
	}
	return nil
}

func command(ctx context.Context, stdout, stderr io.Writer, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}
func shellQuote(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }

func versionBefore(candidate, installed string) bool {
	a, b := strings.Split(strings.TrimPrefix(candidate, "v"), "."), strings.Split(strings.TrimPrefix(installed, "v"), ".")
	if len(a) != 3 || len(b) != 3 {
		return false
	}
	for n := range a {
		if len(a[n]) != len(b[n]) {
			return len(a[n]) < len(b[n])
		}
		if a[n] != b[n] {
			return a[n] < b[n]
		}
	}
	return false
}
