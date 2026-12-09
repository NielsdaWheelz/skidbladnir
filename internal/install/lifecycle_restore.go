package install

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/appdir"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

type backupAuthority struct {
	CustodyHold                         string `json:",omitempty"`
	Format                              int
	Fleet, Host, Enrollment, Generation string
	Incarnation                         api.StoreIncarnation
	LocalFamily                         string
	Database, FleetDocument             string
	Peers                               map[string]api.RestoreSurvey
}

func offlineFile(from, to string) (digest string, err error) {
	f, err := privatefile.Open(from)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if to != "" {
		err = privatefile.WriteStream(to, func(w io.Writer) error { _, e := io.Copy(io.MultiWriter(w, h), f); return e })
		if err == nil {
			err = privatefile.SealAuthority(to)
		}
	} else {
		_, err = io.Copy(h, f)
	}
	return fmt.Sprintf("%x", h.Sum(nil)), err
}

// LifecycleStore holds the same stable locks as the installer and normal
// service. The gateway must be stopped before this operation is requested.
func LifecycleStore(ctx context.Context, args []string, out io.Writer) (result error) {
	const usage = "usage: skid lifecycle-store backup|restore|reconcile DIRECTORY (stop the gateway first)"
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		_, e := fmt.Fprintln(out, usage)
		return e
	}
	if len(args) != 2 || (args[0] != "backup" && args[0] != "restore" && args[0] != "reconcile") {
		return errors.New(usage)
	}
	d, err := appdir.All()
	if err != nil {
		return err
	}
	if _, err = os.Stat(d.State); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err = gatewayAddressFree(); err != nil {
		return err
	}
	for _, name := range []string{"install.lock", "authority.lock", "workspace.lock"} {
		f, e := privatefile.Lock(ctx, filepath.Join(d.State, name))
		if e != nil {
			return fmt.Errorf("acquire stopped host %s: %w", name, e)
		}
		defer func() { result = errors.Join(result, f.Close()) }()
	}
	if err = gatewayAddressFree(); err != nil {
		return err
	}
	dir, err := filepath.Abs(args[1])
	if err != nil {
		return err
	}
	local, err := fleet.ReadLocal(d.State)
	if errors.Is(err, os.ErrNotExist) && args[0] == "restore" {
		// PublishRestore checks the independently retained membership proof
		// under these same locks before installing any backed-up credential.
		local, err = fleet.ReadLocal(dir)
	}
	if err != nil {
		return fmt.Errorf("current enrollment and revocations cannot be established: %w", err)
	}
	if args[0] == "backup" {
		return backupLifecycle(ctx, d, local, dir, out)
	}
	return restoreLifecycle(ctx, d, local, dir, args[0], out)
}

func backupLifecycle(ctx context.Context, d appdir.Directories, local fleet.Local, dir string, out io.Writer) error {
	s, e := lifecycle.Open(ctx, d.State, local.Machine, local.DeviceID, local.LifecycleGeneration)
	if e != nil {
		return e
	}
	defer s.Close()
	cut := s.CheckBackupCut(ctx)
	if cut != nil && !errors.Is(cut, lifecycle.ErrFamilyPending) && !errors.Is(cut, lifecycle.ErrGated) {
		return cut
	}
	if e = s.Verify(ctx); e != nil {
		return e
	}
	if _, pending, e := s.RestoreOrigin(ctx); e != nil || pending {
		return errors.Join(e, errors.New("cannot back up a pending restoration"))
	}
	manifest := backupAuthority{Format: 1, Fleet: local.FleetID, Host: local.Machine, Enrollment: local.DeviceID, Generation: local.LifecycleGeneration, Incarnation: s.Incarnation(), Peers: map[string]api.RestoreSurvey{}}
	localWitness, e := s.SurveyRestore(ctx, local.DeviceID, api.RestoreSweep{Action: "observe"})
	if e != nil {
		return e
	}
	manifest.LocalFamily = localWitness.Family
	if cut != nil {
		manifest.CustodyHold = cut.Error()
	}
	roster := local.ComputerRoster()
	for h := range roster {
		if h == local.Machine {
			continue
		}
		p, e := fleet.FetchRestoreSurvey(ctx, local, h, api.RestoreSweep{Action: "observe"})
		if e != nil {
			return fmt.Errorf("backup peer %s: %w", h, e)
		}
		if p.Blocker != "" {
			manifest.CustodyHold = fmt.Sprintf("peer %s: %s", h, p.Blocker)
		}
		if !maps.Equal(roster, p.Roster) || !api.ValidSHA256(p.Family) {
			return fmt.Errorf("backup peer %s roster or family history changed", h)
		}
		manifest.Peers[h] = p
	}
	if e = s.Seal(ctx, d.State); e != nil {
		return e
	}
	if e = os.Mkdir(dir, 0700); e != nil {
		return e
	}
	manifest.Database, e = offlineFile(filepath.Join(d.State, "lifecycle-"+local.LifecycleGeneration+".sqlite"), filepath.Join(dir, "lifecycle.sqlite"))
	if e != nil {
		return e
	}
	manifest.FleetDocument, e = offlineFile(filepath.Join(d.State, "fleet.json"), filepath.Join(dir, "fleet.json"))
	if e != nil {
		return e
	}
	raw, e := api.EncodeJSON(manifest)
	if e != nil {
		return e
	}
	if e = privatefile.WriteAuthority(filepath.Join(dir, "manifest.json"), raw); e != nil {
		return e
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	if manifest.CustodyHold != "" {
		_, e = fmt.Fprintf(out, "saved an inspection copy with unsettled custody (%s); it cannot authorize an automatic restore\n", manifest.CustodyHold)
		return e
	}
	for _, name := range []string{"fleet-backup-witness", "lifecycle-backup-witness"} {
		if e = privatefile.WriteAuthority(filepath.Join(d.Config, name), []byte(digest)); e != nil {
			return e
		}
	}
	_, e = fmt.Fprintf(out, "verified backup of %s generation %s\n", local.Machine, local.LifecycleGeneration)
	return e
}

func restoreLifecycle(ctx context.Context, d appdir.Directories, local fleet.Local, dir, action string, out io.Writer) (result error) {
	open := func() (*lifecycle.Store, error) {
		return lifecycle.Open(ctx, d.State, local.Machine, local.DeviceID, local.LifecycleGeneration)
	}

	raw, err := privatefile.Read(filepath.Join(dir, "manifest.json"), 1<<20)
	if err != nil {
		return err
	}
	var m backupAuthority
	if err = json.Unmarshal(raw, &m); err != nil {
		return err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	if m.Format != 1 || m.Host != local.Machine || m.Enrollment != local.DeviceID || m.Fleet != local.FleetID || !api.ValidUUID(m.Generation) || !api.ValidUUID(string(m.Incarnation)) || !api.ValidSHA256(m.LocalFamily) || !api.ValidSHA256(m.Database) || !api.ValidSHA256(m.FleetDocument) {
		return errors.New("backup enrollment or format differs from installed authority")
	}
	for name, expected := range map[string]string{"lifecycle.sqlite": m.Database, "fleet.json": m.FleetDocument} {
		hash, e := offlineFile(filepath.Join(dir, name), "")
		if e != nil || hash != expected {
			return errors.Join(e, fmt.Errorf("backup digest changed for %s", name))
		}
	}
	original, e := fleet.ReadLocal(dir)
	if e != nil {
		return e
	}
	roster := local.ComputerRoster()
	if original.FleetID != m.Fleet || original.Machine != m.Host || original.DeviceID != m.Enrollment || original.LifecycleGeneration != m.Generation || !maps.Equal(roster, original.ComputerRoster()) || len(m.Peers) != len(roster)-1 {
		return errors.New("backup pair or current roster changed")
	}
	for h, enroll := range roster {
		if h != m.Host && (m.Peers[h].Capabilities.Enrollment != enroll || m.Peers[h].Capabilities.Host != h) {
			return fmt.Errorf("missing matching backup witness for %s", h)
		}
	}
	s, e := open()
	var origin string
	var pending bool
	if e == nil {
		origin, pending, e = s.RestoreOrigin(ctx)
		if e != nil {
			s.Close()
			return e
		}
	} else if action == "reconcile" || (!errors.Is(e, os.ErrNotExist) && !lifecycle.CorruptBackupSource(e)) {
		return e
	}
	defer func() {
		if s != nil {
			result = errors.Join(result, s.Close())
		}
	}()
	if origin != digest {
		if action != "restore" || pending {
			return errors.New("restore does not match the pending authority")
		}
		witness, e := privatefile.Read(filepath.Join(d.Config, "lifecycle-backup-witness"), 128)
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return e
		}
		localFamilyChecked := string(witness) == digest
		hadCurrent := s != nil
		if m.CustodyHold != "" {
			return fmt.Errorf("inspection copy has unsettled custody (%s); use the original authority or a verified recovery backup", m.CustodyHold)
		}
		for h, w := range m.Peers {
			p, e := fleet.FetchRestoreSurvey(ctx, local, h, api.RestoreSweep{Action: "observe"})
			if e != nil {
				return fmt.Errorf("restore peer %s unavailable before publication: %w", h, e)
			}
			if p.Capabilities != w.Capabilities || p.Family != w.Family || p.Blocker != "" || !maps.Equal(p.Roster, roster) {
				return fmt.Errorf("restore peer %s changed since backup (%s); publication held", h, p.Blocker)
			}
		}
		if s != nil {
			w, e := s.SurveyRestore(ctx, local.DeviceID, api.RestoreSweep{Action: "observe"})
			if e != nil {
				return e
			}
			if w.Family != m.LocalFamily || w.Blocker != "" {
				return fmt.Errorf("current family history changed or is unsettled (%s); surviving store retained", w.Blocker)
			}
			if s.Incarnation() != m.Incarnation {
				return errors.New("current source and backup have different incarnations; restore lineage requires reconciliation")
			}
		}
		if s != nil {
			if e = s.Close(); e != nil {
				return e
			}
			s = nil
		}
		var preflight func(*lifecycle.Store) error
		if hadCurrent {
			config, e := (&installer{dirs: d}).restartConfiguration()
			if e != nil {
				return e
			}
			manager, e := sessions.New(config.config)
			if e != nil {
				return e
			}
			sample, e := sampleRestoreRuntime(ctx, manager, config.config.CheckpointPath, false)
			if e != nil {
				return e
			}
			preflight = func(clone *lifecycle.Store) error {
				if err := clone.CheckRestoredRuntime(ctx, sample, manager.ObserveNativeExit); err != nil {
					return fmt.Errorf("staged restore held; existing authority retained: %w", err)
				}
				return nil
			}
		}
		g, e := lifecycle.StageRestoredCopy(ctx, d.State, filepath.Join(dir, "lifecycle.sqlite"), m.Host, m.Enrollment, m.Generation, m.Incarnation, digest, localFamilyChecked, preflight)
		if e != nil {
			return e
		}
		if e = fleet.PublishRestore(d.State, filepath.Join(d.Config, "machine-handle"), local, g, dir, digest); e != nil {
			return e
		}
		local.LifecycleGeneration = g
		s, e = open()
		if e != nil {
			return e
		}
		origin, pending, e = s.RestoreOrigin(ctx)
		if e != nil || origin != digest || !pending {
			return errors.Join(e, errors.New("restored generation did not reopen gated"))
		}
	}
	epochs := map[string]int64{}
	request := func(reqCtx context.Context, h, action string) (api.RestoreSurvey, error) {
		return fleet.FetchRestoreSurvey(reqCtx, local, h, api.RestoreSweep{Action: action, Epoch: epochs[h], Family: m.Peers[h].Family, Peer: m.Peers[h].Capabilities.StoreIncarnation, Recovery: s.Incarnation()})
	}
	// Record each intended hold before transmission. Release-before-hold
	// writes a tombstone, so a delayed packet cannot reacquire the guard.
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		for h := range epochs {
			if _, e := request(cleanup, h, "release"); e != nil {
				result = errors.Join(result, fmt.Errorf("retry reconcile to release %s: %w", h, e))
			}
		}
		if result == nil {
			_, result = fmt.Fprintf(out, "reconciled %s incarnation %s\n", local.Machine, s.Incarnation())
		}
	}()

	if pending {
		config, e := (&installer{dirs: d}).restartConfiguration()
		if e != nil {
			return e
		}
		manager, e := sessions.New(config.config)
		if e != nil {
			return e
		}
		if e = manager.FenceLifecycleTerminalEffects(ctx, string(s.Incarnation())); e != nil {
			return e
		}

		a, e := sampleRestoreRuntime(ctx, manager, config.config.CheckpointPath, true)
		if e != nil {
			return e
		}
		proposed := map[string]int64{}
		for h, w := range m.Peers {
			p, e := request(ctx, h, "observe")
			if e != nil {
				return e
			}
			if p.Capabilities != w.Capabilities || !maps.Equal(p.Roster, roster) || p.Family != w.Family || p.Blocker != "" {
				return fmt.Errorf("restore peer %s changed or has unsatisfied custody: %s", h, p.Blocker)
			}
			// Even a surviving hold from this incarnation belongs to an older
			// attempt. Its delayed release must not clear the new hold.
			proposed[h] = p.Epoch + 1
			if p.Held && p.Recovery == s.Incarnation() {
				epochs[h] = p.Epoch
			}
		}
		var peers []api.RestoreSurvey
		for h, w := range m.Peers {
			epochs[h] = proposed[h]
			p, e := request(ctx, h, "hold")
			if e != nil {
				return fmt.Errorf("restore held at %s: %w", h, e)
			}
			if p.Blocker != "" || !maps.Equal(p.Roster, roster) || p.Family != w.Family || p.Capabilities != w.Capabilities {
				return fmt.Errorf("restore held at %s: changed family history, live edge, or unfinished decision (%s)", h, p.Blocker)
			}
			peers = append(peers, p)
		}
		b, e := sampleRestoreRuntime(ctx, manager, config.config.CheckpointPath, true)
		if e != nil {
			return e
		}
		if !reflect.DeepEqual(a, b) {
			return errors.New("runtime custody changed during restore census")
		}
		if e = s.ResolveRestored(ctx, a, peers, manager.ObserveNativeExit); e != nil {
			return e
		}
		if e = s.Seal(ctx, d.State); e != nil {
			return e
		}
	}
	if !pending {
		for h := range m.Peers {
			p, e := request(ctx, h, "observe")
			if e != nil {
				return e
			}
			if p.Recovery == s.Incarnation() && p.Held {
				epochs[h] = p.Epoch
			}
		}
	}

	return nil
}

func sampleRestoreRuntime(ctx context.Context, manager *sessions.Manager, checkpoint string, revoke bool) (lifecycle.Adoption, error) {
	manifest, e := sessions.ReadLegacyLaunchManifest(checkpoint)
	if e != nil {
		return lifecycle.Adoption{}, e
	}
	// The agent owner persists a birth record before starting a managed
	// executor. Seal every recovered key before probing its current custody.
	for _, birth := range manifest.Births {
		if revoke && birth.Receipt.Interface == api.LaunchManaged {
			if _, e = manager.RevokeLifecycleLaunch(ctx, sessions.LifecycleLaunchPermit{Generation: birth.ID}); e != nil {
				return lifecycle.Adoption{}, e
			}
		}
	}
	writers, e := manager.QualifyLegacyWriters(ctx, manifest)
	if e != nil {
		return lifecycle.Adoption{}, e
	}
	for _, birth := range manifest.Births {
		if (birth.NativeAssignment || birth.Receipt.NativeInput != nil) && birth.Receipt.Interface == api.LaunchNative {
			phase := writers.Births[birth.ID].Phase
			if phase != "ended" && phase != "refused" {
				return lifecycle.Adoption{}, fmt.Errorf("native assignment %s requires terminal input and retirement quiescence", birth.ID)
			}
		}
	}
	if e = manager.CheckPredecessorHandoffs(); e != nil {
		return lifecycle.Adoption{}, e
	}
	if e = manager.CheckRestoreRetirements(writers); e != nil {
		return lifecycle.Adoption{}, e
	}
	for id, b := range writers.Births {
		if b.Phase == "unresolved" {
			return lifecycle.Adoption{}, fmt.Errorf("managed or native birth %s: %s", id, b.Evidence)
		}
	}
	panes, e := manager.QualifyLegacyPanes(ctx, writers)
	if e != nil {
		return lifecycle.Adoption{}, e
	}
	return runtimeAdoption(manifest, writers, panes.Panes)
}
