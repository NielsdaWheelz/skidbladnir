package fleet

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/auth"
	"github.com/NielsdaWheelz/skidbladnir/internal/hostconfig"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

var errRestart = errors.New("fleet identity changed; restarting skid")

type Options struct {
	SurveyRestore                                   func(context.Context, string, api.RestoreSweep) (api.RestoreSurvey, error)
	FrozenFamily                                    func(context.Context) (api.PredecessorPublication, error)
	PrepareLifecycle                                func(Local) error
	Directory, ConfigPath, HandlePath, ObserverPath string
	Name                                            string // hostname: bootstrap display name only
	Origin                                          string // tailscale origin discovered at start; "" when unavailable
	Home, LoginShell, Version                       string
}

// Service is the single writer of this installation's fleet.json. Every mutation
// edits a draft decoded from the committed bytes and swaps it in only after the
// write succeeds, so no request observes unpersisted state.
type Service struct {
	observerMu      sync.Mutex // serializes local observer installs without holding the fleet lock
	observerWanted  bool
	observerAttempt struct {
		revision uint64
		enrolled bool
		reason   string
		conflict bool
	}
	mu      sync.Mutex
	options Options
	machine machine.Handle  // process-lifetime constant
	local   auth.Credential // process-lifetime constant
	origin  string          // tailscale origin; skid connect replaces it
	path    string
	doc     document // committed
	data    []byte   // committed bytes
	changed chan struct{}
	wake    chan struct{} // a member's local request reached the hub: follow it now
	stopped context.Context
	stop    context.CancelCauseFunc
	lock    *os.File
}

// Open takes the state directory's single-writer lease for the process lifetime,
// then loads fleet.json or bootstraps a new fleet with this computer as its hub.
func Open(o Options) (_ *Service, err error) {
	if err := os.MkdirAll(o.Directory, 0700); err != nil {
		return nil, err
	}
	if err := os.Chmod(o.Directory, 0700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(o.Directory, "authority.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, errors.Join(errors.New("fleet service already owns this state directory"), lock.Close())
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, lock.Close())
		}
	}()
	fleetPath := filepath.Join(o.Directory, "fleet.json")
	_, stateErr := os.Stat(fleetPath)
	handle, pending, converting, err := loadHandle(o.HandlePath, errors.Is(stateErr, os.ErrNotExist))
	if err != nil {
		return nil, err
	}
	s := &Service{options: o, machine: handle, origin: o.Origin, path: fleetPath, changed: make(chan struct{}), wake: make(chan struct{}, 1), lock: lock}
	s.stopped, s.stop = context.WithCancelCause(context.Background())
	var next document
	data, err := privatefile.ReadAll(s.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if pending == "" {
			return nil, errors.New("installed lifecycle authority is missing; restore a verified pair while the gateway is offline")
		}
		data, err := os.ReadFile(o.ConfigPath)
		if err != nil {
			return nil, err
		}
		c, err := hostconfig.Parse(data)
		if err != nil {
			return nil, err
		}
		if !machine.ValidName(o.Name) {
			return nil, errors.New("hostname is not a valid machine name")
		}
		if err := c.ValidateMachines([]string{o.Name}); err != nil {
			return nil, err
		}
		local, _ := newBearer()
		if next, err = s.newFleet(document{Machine: machineAuthority{ID: handle.String(), Generation: pending}, Name: o.Name, LocalBearer: local}, c); err != nil {
			return nil, err
		}
		if o.PrepareLifecycle != nil {
			if err := o.PrepareLifecycle(next.local()); err != nil {
				return nil, err
			}
		}
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(data, &s.doc); err != nil {
			return nil, err
		}
		s.data = data
		if s.doc.Machine.ID != handle.String() || !api.ValidUUID(s.doc.Machine.Generation) ||
			pending != "" && pending != s.doc.Machine.Generation ||
			converting != "" && converting != s.doc.Machine.Generation {
			return nil, errors.New("stored fleet identity does not match installation")
		}
		next = s.draft()
		if next.Authority != nil {
			// An invalid config.yaml keeps the accepted settings; skid apply reports it.
			_ = s.acceptConfig(&next)
		}
	}
	if err := s.commit(next); err != nil {
		return nil, err
	}
	if pending != "" || converting != "" {
		if err := writeHandle(o.HandlePath, handleEnvelope{ID: handle.String(), Minimum: LifecycleFormat}); err != nil {
			return nil, err
		}
	}
	if err := s.reconcileObserver(true); err != nil {
		return nil, err
	}
	if s.local, err = auth.ParseCredential(s.doc.LocalBearer); err != nil {
		return nil, err
	}
	if s.doc.Applied.ApplyStatus.AppliedConfigRevision == 0 {
		return nil, errors.New("local settings invalid; fix config.yaml and restart skid")
	}
	if err := s.initializeParentJournal(); err != nil {
		return nil, err
	}
	return s, nil
}

type handleEnvelope struct {
	ID         string `json:"id" required:"true"`
	Minimum    int    `json:"minimum_store_format" required:"true"`
	Bootstrap  string `json:"bootstrap_generation,omitempty"`
	Conversion string `json:"conversion_generation,omitempty"`
}

func writeHandle(path string, envelope handleEnvelope) error {
	encoded, err := api.EncodeJSON(envelope)
	if err != nil {
		return err
	}
	return privatefile.WriteAuthority(path, encoded)
}

func loadHandle(path string, freshState bool) (machine.Handle, string, string, error) {
	data, err := privatefile.Read(path, 256)
	if errors.Is(err, os.ErrNotExist) && freshState {
		envelope := handleEnvelope{ID: randomID("mh-"), Minimum: LifecycleFormat, Bootstrap: api.NewUUID()}
		if err := writeHandle(path, envelope); err != nil {
			return machine.Handle{}, "", "", err
		}
		handle, err := machine.Parse(envelope.ID)
		return handle, envelope.Bootstrap, envelope.Conversion, err
	}
	if err != nil {
		return machine.Handle{}, "", "", err
	}
	var envelope handleEnvelope
	if err := strictjson.Decode(data, &envelope); err != nil || envelope.Minimum != LifecycleFormat ||
		envelope.Bootstrap != "" && !api.ValidUUID(envelope.Bootstrap) ||
		envelope.Conversion != "" && !api.ValidUUID(envelope.Conversion) ||
		envelope.Bootstrap != "" && envelope.Conversion != "" {
		return machine.Handle{}, "", "", errors.New("installation authority requires offline lifecycle conversion")
	}
	handle, err := machine.Parse(envelope.ID)
	return handle, envelope.Bootstrap, envelope.Conversion, err
}

// newFleet makes base the hub of a new fleet. The previous fleet's observer state
// is durably deleted first, so the commit that follows never pairs it with the
// new fleet.
func (s *Service) newFleet(base document, c hostconfig.Config) (document, error) {
	id := make([]byte, 32)
	_, _ = rand.Read(id) // crypto/rand cannot fail
	bearer, verifier := newBearer()
	device := randomID("d-")
	base.Fleet = membership{DeviceID: device, Bearer: bearer, State: state{
		FleetID: hex.EncodeToString(id), Hub: base.Machine.ID, StateRevision: 1, ConfigRevision: 1,
		Machines: []Machine{{base.Machine.ID, base.Name, s.origin}},
		Members:  []Member{{device, "computer", base.Machine.ID, verifier}},
		Settings: &c,
	}}
	base.Authority = &authority{Invites: []invite{}, Reports: map[string]SelfReport{}}
	return base, privatefile.Remove(s.options.ObserverPath)
}

// draft decodes the committed bytes into a private copy for one mutation.
func (s *Service) draft() document {
	var d document
	_ = json.Unmarshal(s.data, &d) // committed bytes always decode
	return d
}

// resolve derives this host's applied settings from the fleet's accepted settings.
// It applies the same predicate serve applies, so a persisted snapshot always
// launches. Failure keeps the previous applied settings.
func (s *Service) resolve(d *document) {
	accepted := d.Fleet.State
	d.Applied.ApplyStatus = ApplyStatus{DesiredConfigRevision: accepted.ConfigRevision, AppliedConfigRevision: d.Applied.ApplyStatus.AppliedConfigRevision, Status: "invalid_host", Reason: "settings unavailable on this host; fix its shell or local paths"}
	settings, err := hostconfig.Resolve(*accepted.Settings, d.Name, s.options.Home, s.options.LoginShell)
	if err != nil {
		return
	}
	settings.DefaultMachine = d.defaultMachineName(settings.DefaultMachine)
	status := ApplyStatus{DesiredConfigRevision: accepted.ConfigRevision, AppliedConfigRevision: accepted.ConfigRevision, Status: "applied"}
	s.observerWanted = slices.ContainsFunc(settings.Profiles, func(p hostconfig.Profile) bool {
		return p.Provider == "antigravity" && hostconfig.AntigravityEnrollment(s.options.Home, p.AccountEmail) == ""
	})
	attempt := s.observerAttempt
	if attempt.enrolled == s.observerWanted {
		status.Reason = attempt.reason
	}
	// A native pane needs the status observer. The managed router qualifies
	// ACP using its own setup and can work while the native observer is down.
	settings.NativeAntigravity = s.observerWanted && attempt.revision != 0 && attempt.enrolled && attempt.reason == ""
	if s.observerWanted && !settings.NativeAntigravity {
		settings.AntigravityObserverReason = "observer_unavailable"
		if attempt.enrolled && attempt.conflict {
			settings.AntigravityObserverReason = "observer_conflict"
		}
	}
	if s.observerWanted && !settings.NativeAntigravity && status.Reason == "" {
		status.Reason = "native agy setup pending"
	}
	d.Applied = applied{settings, status}
}

// Reconcile only after startup, explicit apply, or member adoption. A failed
// attempt remains visible until another apply, restart, or changed revision.
func (s *Service) reconcileObserver(explicit bool) error {
	s.observerMu.Lock()
	defer s.observerMu.Unlock()

	s.mu.Lock()
	draft := s.draft()
	s.resolve(&draft) // An explicit local apply also re-reads the enrollment file.
	want, revision, prior := s.observerWanted, draft.Fleet.State.ConfigRevision, s.observerAttempt
	s.mu.Unlock()
	if !explicit && prior.revision != 0 && prior.enrolled == want && (prior.reason == "" || prior.revision == revision) {
		return nil
	}

	dir := filepath.Join(s.options.Home, ".local", "share", "dev-server")
	mode := "remove"
	if want {
		mode = "install"
	}
	_, receiptErr := os.Stat(filepath.Join(dir, "agy-observer.json"))
	reason := ""
	conflict := false
	if want || prior.enrolled || !errors.Is(receiptErr, os.ErrNotExist) {
		ctx, cancel := context.WithTimeout(s.stopped, 5*time.Second)
		cmd := exec.CommandContext(ctx, filepath.Join(dir, "agy-observer"), mode)
		cmd.Env = append(os.Environ(), "HOME="+s.options.Home)
		if err := cmd.Run(); err != nil {
			reason = "agy observer " + mode + " failed; check local agy settings and run skid apply"
			var exit *exec.ExitError
			conflict = errors.As(err, &exit) && exit.ExitCode() == 87
		}
		cancel()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.observerAttempt.enrolled, s.observerAttempt.revision, s.observerAttempt.reason, s.observerAttempt.conflict = want, revision, reason, conflict
	if err := s.commit(s.draft()); err != nil { // Reproject accepted state, including concurrent edits.
		return err
	}
	if explicit {
		s.notify() // Managed settings may have changed even if fleet.json did not.
	}
	return nil
}

// commit persists next with one atomic replace. A failed write stops the service:
// the replace may or may not have happened, and only a restart can tell. The
// caller holds mu.
func (s *Service) commit(next document) error {
	if s.stopped.Err() != nil {
		return context.Cause(s.stopped)
	}
	s.resolve(&next)
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if bytes.Equal(data, s.data) {
		return nil
	}
	// Reporter timestamps can move without changing authority. Any change to
	// membership, accepted settings, invitations, parent grants or local
	// credentials consumes the separately retained backup proof before publish.
	if s.data != nil && (!reflect.DeepEqual(s.doc.Fleet, next.Fleet) || s.doc.LocalBearer != next.LocalBearer || !reflect.DeepEqual(s.doc.Applied.Settings, next.Applied.Settings) || !sameBackupAuthority(s.doc.Authority, next.Authority)) {
		if err := privatefile.SpendBackupWitness(filepath.Join(filepath.Dir(s.options.HandlePath), "fleet-backup-witness")); err != nil {
			s.stop(err)
			return err
		}
	}
	write := privatefile.WriteFile
	if s.data == nil {
		write = privatefile.WriteAuthority
	}
	if err := write(s.path, data); err != nil {
		s.stop(err)
		return err
	}
	s.doc, s.data = next, data
	s.notify()
	return nil
}
func (s *Service) notify() { close(s.changed); s.changed = make(chan struct{}) }

// Machine is this installation's handle, fixed for the process.
func (s *Service) Machine() machine.Handle { return s.machine }

// Watch returns the committed fleet and a channel closed when it is superseded.
func (s *Service) Watch() (Local, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.doc.local(), s.changed
}

// Done is closed when the process must restart: a committed trust change or a
// failed write. Err is then errRestart or the write error; nil before.
func (s *Service) Done() <-chan struct{} { return s.stopped.Done() }
func (s *Service) Err() error            { return context.Cause(s.stopped) }

// Close releases the single-writer lease after HTTP and Run have stopped.
func (s *Service) Close() error { return s.lock.Close() }

// Authenticate admits the installed local bearer as this computer, or a current
// member's bearer. Request source never grants authority: tailscale serve also
// connects over loopback.
func (s *Service) Authenticate(r *http.Request) (Member, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.authenticate(r)
}
func (s *Service) authenticate(r *http.Request) (Member, error) {
	if credential, ok := auth.Presented(r); ok {
		verifier := credential.Verifier()
		if s.local.Equal(credential) {
			return Member{DeviceID: "local-" + verifier, Kind: "computer", Machine: s.machine.String(), Verifier: verifier}, nil
		}
		for _, m := range s.doc.Fleet.State.Members {
			if auth.EqualVerifiers(m.Verifier, verifier) {
				return m, nil
			}
		}
	}
	return Member{}, &Error{Code: "Unauthenticated", Message: "authentication required", Status: 401}
}

// selfReport describes the running service. The caller holds mu.
func (s *Service) selfReport() SelfReport {
	return SelfReport{Origin: s.origin, Version: s.options.Version, ApplyStatus: s.doc.Applied.ApplyStatus}
}

// status uses this installation's observation or the hub's last report for the enrolled device.
func (s *Service) status() Status {
	current := s.doc.Fleet.State
	result := Status{
		Version: s.options.Version, FleetID: current.FleetID, Hub: current.Hub,
		StateRevision: current.StateRevision, ConfigRevision: current.ConfigRevision,
		Members: make([]Member, len(current.Members)), Applications: make([]Application, 0, min(len(current.Members), len(current.Machines))),
		Message: "removed from the fleet; run skid join with a fresh invitation",
	}
	if len(current.Members) == 0 {
		return result
	}
	names := make(map[string]string, len(current.Machines))
	for _, entry := range current.Machines {
		names[entry.Machine] = entry.Name
	}
	for i, m := range current.Members {
		result.Members[i] = Member{DeviceID: m.DeviceID, Kind: m.Kind, Machine: m.Machine}
		if m.DeviceID == s.doc.Fleet.DeviceID {
			result.Message = ""
		}
		if m.Kind != "computer" {
			continue
		}
		report := SelfReport{ApplyStatus: ApplyStatus{DesiredConfigRevision: current.ConfigRevision, Status: "unknown"}}
		if m.DeviceID == s.doc.Fleet.DeviceID && m.Machine == s.doc.Machine.ID {
			report = s.selfReport()
		} else if s.doc.Authority != nil {
			if stored, ok := s.doc.Authority.Reports[m.DeviceID]; ok {
				report = stored
			}
		}
		result.Applications = append(result.Applications, Application{m.DeviceID, names[m.Machine], report})
	}
	return result
}

func sameBackupAuthority(a, b *authority) bool {
	if a == nil || b == nil {
		return a == b
	}
	return reflect.DeepEqual(a.ParentSlot, b.ParentSlot) && reflect.DeepEqual(a.Invites, b.Invites)
}
