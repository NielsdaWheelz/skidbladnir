// Package notifier is the hub's attention owner. It observes every machine's
// inventory, keeps one record per session lifetime with the owner's
// acknowledgement, projects the records into notice verdicts and hints clients
// when that projection changes.
package notifier

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"reflect"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/attention"
	"github.com/NielsdaWheelz/skidbladnir/internal/fcmpush"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/hostconfig"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

type Config struct {
	FleetID   string
	Client    *fleetclient.Client
	StatePath string
	Sender    *fcmpush.Client
	Push      *hostconfig.AndroidPush
	Members   []fleet.Member
	Logger    *slog.Logger
}

const observerFormat = 3

// observerFile is the hub's notification state. Format records its completed branch cutover.
type observerFile struct {
	Format        int        `json:"format"`
	FleetID       string     `json:"fleetId"`
	Configuration string     `json:"configuration,omitempty"` // push options id; "" = push off
	Revision      int64      `json:"revision"`                // allocation counter, never served
	Records       []record   `json:"records"`
	Receivers     []receiver `json:"receivers"`
}

type Observer struct {
	mutex         sync.Mutex
	client        *fleetclient.Client
	fleetID       string
	path          string
	logger        *slog.Logger
	file          observerFile    // the committed file
	hosts         []*host         // roster order
	served        attention.State // the last published projection
	failure       *storeFailure
	members       []fleet.Member
	configuration string          // desired push options id
	sender        *fcmpush.Client // desired sender; nil: push off or no credential
	urgent        bool            // an episode was allocated since the last fcm send
	send          chan struct{}   // wakes the fcm sender
	streams       map[chan struct{}]struct{}
}

type storeFailure struct {
	phase, operation string
	errno            syscall.Errno
}

type host struct {
	machine, route string
	cancel         context.CancelFunc  // non-nil while this roster entry owns its watcher
	revision       api.CurrentRevision // last applied snapshot, retained across a gap
	sessions       []seen              // nil during a gap, otherwise the fresh inventory in order
}

func (current *host) stop() {
	if current.cancel != nil {
		current.cancel()
		current.cancel = nil
	}
}

type seen struct {
	slot, ref, name, host string
	status                api.TerminalStatus
	qualified             bool
}

// New resumes this fleet's file, or starts a new one when it is missing or
// another fleet's: fleet deletes it before a new fleet commits, but the exiting
// process can write it once more. Run retries failed admission.
func New(config Config) *Observer {
	observer := &Observer{
		client: config.Client, fleetID: config.FleetID,
		path: config.StatePath, logger: config.Logger, members: slices.Clone(config.Members),
		send:    make(chan struct{}, 1),
		streams: map[chan struct{}]struct{}{},
	}
	if config.Push != nil {
		observer.configuration, observer.sender = config.Push.ID(), config.Sender
	}
	observer.mutex.Lock()
	observer.recoverStore(config.Client.Machines())
	observer.mutex.Unlock()
	return observer
}

// Format 2 recorded native request ids in a cause. Keep acknowledgements,
// but let the next current observation supply a new cause.
func decodeObserverFile(data []byte, file *observerFile) error {
	var header struct{ Format int }
	if err := json.Unmarshal(data, &header); err != nil {
		return err
	}
	if header.Format == 2 {
		var document map[string]json.RawMessage
		if err := strictjson.Decode(data, &document); err != nil {
			return err
		}
		var records []map[string]json.RawMessage
		if raw, ok := document["records"]; ok {
			if err := strictjson.Decode(raw, &records); err != nil {
				return err
			}
			for _, record := range records {
				delete(record, "cause")
			}
			encoded, err := json.Marshal(records)
			if err != nil {
				return err
			}
			document["records"] = encoded
		}
		document["format"] = json.RawMessage("3")
		var err error
		data, err = json.Marshal(document)
		if err != nil {
			return err
		}
	}
	return strictjson.Decode(data, file)
}

// recoverStore rereads durable state because a failed save may have renamed it.
// The caller holds the mutex; only this path clears a storage failure.
func (observer *Observer) recoverStore(machines []fleetclient.Machine) {
	var file observerFile
	data, err := privatefile.ReadAll(observer.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		observer.fail("read", err)
		return
	}
	if err == nil {
		if err := decodeObserverFile(data, &file); err != nil {
			observer.fail("decode", err)
			return
		}
		if file.Format != observerFormat || !fleet.ValidID(file.FleetID) {
			observer.fail("decode", errors.New("invalid observer format or fleet identity"))
			return
		}
		slots := make(map[api.SessionRef]bool, len(file.Records))
		for index := range file.Records {
			stored := &file.Records[index]
			slot := stored.Key.SessionRef()
			if !stored.valid() || slots[slot] {
				observer.fail("admit", errors.New("invalid or duplicate notification record"))
				return
			}
			slots[slot] = true
		}
	}
	if file.FleetID != observer.fleetID {
		file = observerFile{FleetID: observer.fleetID}
	}
	file.Format = observerFormat
	file, _ = observer.reconcileConfiguration(file)
	if observer.save(file) != nil {
		return
	}
	observer.hosts = nil
	observer.membership(machines)
	if observer.failure != nil {
		observer.failure = nil
		observer.logger.Info("Notifications.Recovered")
	}
	wake(observer.send)
}

// reconcileConfiguration applies current desired settings to admitted state.
// The caller holds the mutex; phones clones before any destination is cleared.
func (observer *Observer) reconcileConfiguration(file observerFile) (observerFile, bool) {
	receivers := phones(file.Receivers, observer.members)
	changed := len(receivers) != len(file.Receivers) || file.Configuration != observer.configuration
	if file.Configuration != observer.configuration {
		file.Configuration = observer.configuration
		for index := range receivers {
			receivers[index].FID, receivers[index].Failed = "", false
		}
	}
	file.Receivers = receivers
	return file, changed
}

// fail withdraws availability and records content-free evidence. The caller
// holds the mutex; repeated classified failures stay silent.
func (observer *Observer) fail(phase string, err error) {
	failure := storeFailure{phase: phase}
	// privatefile joins the primary error before close and cleanup failures.
	for {
		joined, ok := err.(interface{ Unwrap() []error })
		if !ok {
			break
		}
		err = joined.Unwrap()[0]
	}
	var pathError *os.PathError
	var linkError *os.LinkError
	switch {
	case errors.As(err, &pathError):
		failure.operation, err = pathError.Op, pathError.Err
	case errors.As(err, &linkError):
		failure.operation, err = linkError.Op, linkError.Err
	}
	errors.As(err, &failure.errno)
	previous := observer.failure
	observer.failure = &failure
	observer.urgent = false
	for stream := range observer.streams {
		close(stream)
		delete(observer.streams, stream)
	}
	for _, current := range observer.hosts {
		current.stop()
	}
	if previous == nil || *previous != failure {
		attributes := []any{"skidbladnir.notifications.phase", failure.phase}
		if failure.operation != "" {
			attributes = append(attributes, "skidbladnir.notifications.operation", failure.operation)
		}
		if failure.errno != 0 {
			attributes = append(attributes, "skidbladnir.notifications.errno", int(failure.errno))
		}
		observer.logger.Info("Notifications.Unavailable", attributes...)
	}
}

// save commits file, or withdraws availability. The caller holds the mutex.
func (observer *Observer) save(file observerFile) error {
	data, _ := json.Marshal(file) // plain fields always encode
	if err := privatefile.WriteFile(observer.path, data); err != nil {
		observer.fail("write", err)
		return err
	}
	observer.file = file
	return nil
}

// commit applies one machine's inventory read. A failed read is a gap: its
// records and notices stay as they are. The caller holds the mutex and admits
// only the current lane of a healthy observer.
func (observer *Observer) commit(current *host, result fleetclient.Result) {
	if !result.OK {
		if current.sessions == nil {
			return
		}
		current.sessions = nil
		observer.publish(false)
		return
	}
	peer := result.Value.(fleetclient.Peer)
	if version := peer.Current; version != nil {
		if version.Epoch == current.revision.Epoch && version.Revision < current.revision.Revision {
			return
		}
		current.revision = *version
	}
	file := observer.file
	file.Revision++
	before := map[api.SessionRef]record{}
	records := make([]record, 0, len(file.Records)+len(peer.Sessions))
	for _, stored := range file.Records {
		if stored.Key.Machine == current.machine {
			before[stored.Key.SessionRef()] = stored
		} else {
			records = append(records, stored)
		}
	}
	changed := len(before) != len(peer.Sessions)
	allocated := false
	observed := make([]seen, 0, len(peer.Sessions))
	for _, session := range peer.Sessions {
		ref := session.Ref.Reference
		slot := slotID(ref)
		previous, present := before[ref.SessionRef()]
		next, qualified := observe(previous, present, ref, session, file.Revision)
		changed = changed || !present || !reflect.DeepEqual(previous, next)
		allocated = allocated || next.Cause != nil && next.AttentionEpisode == file.Revision
		records = append(records, next)
		observed = append(observed, seen{slot: slot, ref: session.Ref.Encode(), name: session.Name, host: peer.Label, status: session.TerminalStatus, qualified: qualified})
	}
	file.Records = records
	// An unchanged inventory needs no write: every value a record or client
	// holds was saved with a revision at least as high, so a restart still
	// allocates above all of them.
	if !changed {
		observer.file = file
		if !allocated && current.sessions != nil && slices.Equal(current.sessions, observed) {
			return
		}
	} else if err := observer.save(file); err != nil {
		return
	}
	current.sessions = observed
	observer.publish(allocated)
}

// membership follows the roster. Records of removed machines stay, so a
// re-enrolled computer resumes its acknowledgements. The caller holds the mutex.
func (observer *Observer) membership(machines []fleetclient.Machine) {
	// A label change does not change notification membership or its order.
	// Match repeated routes in occurrence order. A new enrollment starts with a gap.
	remaining := make(map[string][]*host, len(observer.hosts))
	for _, current := range observer.hosts {
		key := current.machine + "\x00" + current.route
		remaining[key] = append(remaining[key], current)
	}
	hosts := make([]*host, 0, len(machines))
	for _, machine := range machines {
		route := observer.client.CurrentRoute(machine.Handle)
		key := machine.Handle + "\x00" + route
		var current *host
		if prior := remaining[key]; len(prior) > 0 {
			current, remaining[key] = prior[0], prior[1:]
		} else {
			current = &host{machine: machine.Handle, route: route}
		}
		hosts = append(hosts, current)
	}
	if observer.hosts != nil && slices.Equal(hosts, observer.hosts) {
		return
	}
	for _, retired := range remaining {
		for _, current := range retired {
			current.stop()
		}
	}
	observer.hosts = hosts
	observer.publish(false)
}

// publish recomputes the projection and wakes the fcm sender and every stream
// when it changed. The caller holds the mutex.
func (observer *Observer) publish(allocated bool) {
	observer.urgent = observer.urgent || allocated
	records := make(map[string]record, len(observer.file.Records))
	for _, stored := range observer.file.Records {
		records[slotID(stored.Key)] = stored
	}
	next := attention.State{Machines: []attention.Machine{}}
	for _, current := range observer.hosts {
		if current.sessions == nil {
			next.Machines = append(next.Machines, attention.Machine{Machine: current.machine, Availability: attention.Gap})
			continue
		}
		machine := attention.Machine{Machine: current.machine, Availability: attention.Fresh, Sessions: []attention.Session{}}
		for _, session := range current.sessions {
			machine.Sessions = append(machine.Sessions, project(records[session.slot], session))
		}
		next.Machines = append(next.Machines, machine)
	}
	if reflect.DeepEqual(next, observer.served) {
		return
	}
	observer.served = next
	wake(observer.send)
	for stream := range observer.streams {
		wake(stream)
	}
}

func wake(channel chan struct{}) {
	select {
	case channel <- struct{}{}:
	default:
	}
}

// Run reads on current watch hints and every five seconds, one lane per machine
// so a slow machine never delays another, reconciles the roster on the same
// cadence, and owns the fcm sender. Storage failure pauses inventory until a
// later tick recovers the file. Cancellation stops and joins every worker.
func (observer *Observer) Run(ctx context.Context) {
	var workers sync.WaitGroup
	workers.Go(func() { observer.sendHints(ctx) })
	defer workers.Wait()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	retry := false
	for {
		observer.mutex.Lock()
		if ctx.Err() != nil {
			for _, current := range observer.hosts {
				current.stop()
			}
			observer.mutex.Unlock()
			return
		}
		machines := observer.client.Machines()
		if observer.failure == nil {
			observer.membership(machines)
		} else if retry {
			observer.recoverStore(machines)
		}
		if observer.failure == nil {
			for _, current := range observer.hosts {
				if current.cancel != nil {
					continue
				}
				watch, cancel := context.WithCancel(ctx)
				current.cancel = cancel
				workers.Go(func() { observer.watch(watch, current) })
			}
		}
		observer.mutex.Unlock()
		select {
		case <-ticker.C:
			retry = true
		case <-ctx.Done():
		}
	}
}

// Each admitted roster entry owns one watcher. Removal and storage failure
// cancel it under the same lock that admits a result.
func (observer *Observer) watch(ctx context.Context, current *host) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	hints := make(chan struct{}, 1)
	// The subscription and its latest revision share the publication lock. A
	// response from before a disconnect cannot resurrect that subscription.
	var subscription uint64
	var seen api.CurrentRevision
	var worker sync.WaitGroup
	worker.Go(func() {
		delay := time.Second
		for ctx.Err() == nil {
			stream, err := observer.client.OpenCurrentWatch(ctx, current.machine)
			if err == nil {
				observer.mutex.Lock()
				subscription++
				observer.mutex.Unlock()
				for ctx.Err() == nil {
					revision, err := stream.Next()
					if err != nil {
						break
					}
					observer.mutex.Lock()
					seen = revision
					observer.mutex.Unlock()
					wake(hints)
					delay = time.Second
				}
				_ = stream.Close()
				observer.mutex.Lock()
				subscription++
				seen = api.CurrentRevision{}
				if ctx.Err() == nil && observer.client.CurrentRoute(current.machine) == current.route {
					observer.commit(current, fleetclient.Failed("unavailable", "not_sent"))
				}
				observer.mutex.Unlock()
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			delay = min(2*delay, 30*time.Second)
		}
	})
	defer worker.Wait()
	for ctx.Err() == nil {
		observer.mutex.Lock()
		started, revision := subscription, seen
		observer.mutex.Unlock()
		request, cancel := context.WithTimeout(ctx, 5*time.Second)
		result := observer.client.InventoryMachine(request, current.machine)
		cancel()
		observer.mutex.Lock()
		currentRead := revision.Epoch == seen.Epoch
		if currentRead && result.OK && seen.Epoch != "" {
			// A newer same-epoch hint owes the next read. This page still
			// observes a real transition if it covers the hint that started it.
			page := result.Value.(fleetclient.Peer).Current
			currentRead = page != nil && page.Epoch == seen.Epoch && page.Revision >= revision.Revision
		}
		if currentRead && started == subscription && ctx.Err() == nil && observer.client.CurrentRoute(current.machine) == current.route {
			observer.commit(current, result)
		}
		observer.mutex.Unlock()
		select {
		case <-hints:
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}
