package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentcontrol"
	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/appdir"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/fcmpush"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/gateway"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/logging"
	"github.com/NielsdaWheelz/skidbladnir/internal/notifier"
	"github.com/NielsdaWheelz/skidbladnir/internal/pressure"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

// serveStandalone runs one gateway process. Machine identity and hub role are
// constants of the process: when fleet commits a trust change or fails a write,
// serve returns its error and the supervisor restarts it.
func serveStandalone(stdout io.Writer) (result error) {
	directories, err := appdir.All()
	if err != nil {
		return err
	}
	home, config, state := directories.Home, directories.Config, directories.State
	name, err := os.Hostname()
	if err != nil {
		return err
	}
	name = strings.TrimSuffix(name, ".local")
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	// systemd journals serve's stdout; launchd discards it, so the mac keeps a bounded file.
	logOutput := stdout
	if runtime.GOOS == "darwin" {
		logOutput = logging.BoundedFile(filepath.Join(state, "serve.log"))
	}
	logger := logging.New(logOutput)
	networkCtx, stopNetwork := context.WithTimeout(ctx, 2*time.Second)
	origin, _, _, networkErr := networkOrigin(networkCtx)
	stopNetwork()
	if networkErr != nil {
		origin = "" // local access needs no tailnet login
	}
	observerPath := filepath.Join(state, "notification-observer-v2.json")
	var lifecycleStore *lifecycle.Store
	defer func() {
		if lifecycleStore != nil {
			result = errors.Join(result, lifecycleStore.Close())
		}
	}()
	control, err := fleet.Open(fleet.Options{
		SurveyRestore: func(ctx context.Context, enrollment string, r api.RestoreSweep) (api.RestoreSurvey, error) {
			return lifecycleStore.SurveyRestore(ctx, enrollment, r)
		},
		FrozenFamily: func(ctx context.Context) (api.PredecessorPublication, error) {
			p, _, err := lifecycleStore.PredecessorPublication(ctx)
			return p, err
		},
		PrepareLifecycle: func(local fleet.Local) error {
			store, err := lifecycle.Bootstrap(ctx, state, local.Machine, local.DeviceID, local.LifecycleGeneration)
			if err != nil {
				return err
			}
			lifecycleStore = store
			if err := store.Verify(ctx); err != nil {
				return err
			}
			if err := store.SetGate(ctx, false); err != nil {
				return err
			}
			return store.Seal(ctx, state)
		},
		Directory: state, ConfigPath: filepath.Join(config, "config.yaml"), HandlePath: filepath.Join(config, "machine-handle"), ObserverPath: observerPath,
		Name: name, Origin: origin, Home: home, LoginShell: loginShell(ctx, home), Version: releaseVersion,
	})
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, control.Close()) }()
	local, changed := control.Watch()
	if lifecycleStore == nil {
		lifecycleStore, err = lifecycle.Open(ctx, state, local.Machine, local.DeviceID, local.LifecycleGeneration)
		if err != nil {
			return fmt.Errorf("open published session lifecycle store: %w", err)
		}
	}
	lifecycleStore.ConfigureBackupWitness(filepath.Join(config, "lifecycle-backup-witness"))
	handle := control.Machine()
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		return errors.New("tmux unavailable; run skid install")
	}
	zoxide, lookupErr := exec.LookPath("zoxide")
	if lookupErr != nil {
		zoxide = "" // directory search works without zoxide
	}
	git, lookupErr := exec.LookPath("git")
	if lookupErr != nil {
		git = "" // a checkout read then answers that git was not found
	}
	profiles := agentruntime.ResolveProfiles(local.Settings, home)
	workingDirectories, err := workdir.New(home, zoxide)
	if err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return err
	}
	release := filepath.Dir(executable)
	manager, err := sessions.New(sessions.Config{
		WorkerExecutable:       filepath.Join(release, "managed", "bin", "skid-managed-worker"),
		LaunchRouter:           filepath.Join(release, "providers", "skid-agent-launch"),
		NewThreadMaxPermission: local.Settings.NewThreadMaxPermission, Machine: handle, CheckpointPath: filepath.Join(state, "workspace.json"), TmuxPath: tmux, ShellPath: local.Settings.Shell, Workdir: workingDirectories, Profiles: profiles})
	if err != nil {
		return err
	}
	manager.SetLifecycleRecovery(lifecycleStore)
	agents := agentcontrol.New(manager)
	client := fleetclient.New(state, local)
	credentials := filepath.Join(config, "android-push-credentials.json")
	var observer *notifier.Observer
	var sender *fcmpush.Client
	if local.Hub == local.Machine {
		sender = fcmpush.Load(credentials, local.Push, nil)
		observer = notifier.New(notifier.Config{FleetID: local.FleetID, Client: client, StatePath: observerPath, Push: local.Push, Sender: sender, Members: local.Members, Logger: logger})
	}
	monitor := pressure.NewMonitor()
	cutoverCtx, stopCutover := context.WithCancel(ctx)
	cutoverDone := make(chan struct{})
	go func() { defer close(cutoverDone); runPredecessorCutover(cutoverCtx, lifecycleStore, control, logger) }()
	defer func() { stopCutover(); <-cutoverDone }()
	gatewayHandler := gateway.New(ctx, gateway.Config{Lifecycle: lifecycleStore, Agents: agents, Sessions: manager, Workdir: workingDirectories, Checkout: checkout.New(home, git), Pressure: monitor, Fleet: control, Peers: client, Notifications: observer, Logger: logger, Machine: handle, StateDir: state})
	// Bind before workers start so their first local fleet request can connect.
	listener, err := net.Listen("tcp", fleet.LocalAddress)
	if err != nil {
		return fmt.Errorf("listen on gateway loopback: %w", err)
	}
	var workers sync.WaitGroup
	workers.Go(func() { monitor.Run(ctx) })
	workers.Go(func() { control.Run(ctx) })
	if observer != nil {
		workers.Go(func() { observer.Run(ctx) })
	}
	// Every committed fleet change reaches the process here, as one snapshot.
	workers.Go(func() {
		previous := local
		for {
			select {
			case <-ctx.Done():
				return
			case <-control.Done():
				cancel()
				return
			case <-changed:
			}
			var next fleet.Local
			next, changed = control.Watch()
			for _, member := range previous.Members {
				if !slices.ContainsFunc(next.Members, func(m fleet.Member) bool { return m.DeviceID == member.DeviceID }) {
					gatewayHandler.CloseDevice(member.DeviceID)
				}
			}
			profiles := agentruntime.ResolveProfiles(next.Settings, home)
			if !manager.ApplySettings(ctx, profiles, next.Settings.Shell, next.Settings.NewThreadMaxPermission) {
				return
			}
			client.Adopt(next)
			gatewayHandler.AdoptQuotaSettings(next)
			if observer != nil {
				sender = fcmpush.Load(credentials, next.Push, sender)
				observer.Configure(next.Members, next.Push, sender)
			}
			previous = next
		}
	})
	result = gateway.Serve(ctx, listener, gatewayHandler)
	cancel()
	workers.Wait()
	return errors.Join(result, control.Err())
}

// loginShell is the account's shell, or "" when unavailable: config.yaml `shell`
// then supplies it, and resolution reports the gap otherwise.
func loginShell(ctx context.Context, home string) string {
	if shell := os.Getenv("SHELL"); shell != "" {
		return shell
	}
	var command *exec.Cmd
	if runtime.GOOS == "darwin" {
		command = exec.CommandContext(ctx, "/usr/bin/dscl", ".", "-read", "/Users/"+filepath.Base(home), "UserShell")
	} else {
		command = exec.CommandContext(ctx, "getent", "passwd", fmt.Sprint(os.Getuid()))
	}
	data, err := command.Output()
	if err != nil {
		return ""
	}
	value := strings.TrimSpace(string(data))
	if runtime.GOOS == "darwin" {
		_, value, _ = strings.Cut(value, ": ")
	} else {
		fields := strings.Split(value, ":")
		if len(fields) != 7 {
			return ""
		}
		value = fields[6]
	}
	if !filepath.IsAbs(value) {
		return ""
	}
	return value
}
