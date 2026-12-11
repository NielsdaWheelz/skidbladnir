package sessionui

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

type launchReceipt struct {
	Key        api.OperationKey    `json:"key" required:"true"`
	Host       string              `json:"host" required:"true"`
	Enrollment string              `json:"enrollment" required:"true"`
	Request    json.RawMessage     `json:"request" required:"true"`
	Placement  *api.ChildAdmission `json:"placement,omitempty"`
	Echo       launchEcho          `json:"echo" required:"true"`
	command    launchEnvelope
}

type launchEcho struct {
	Name         string `json:"name" required:"true"`
	CWD          string `json:"cwd" required:"true"`
	Group        string `json:"group" required:"true"`
	MachineLabel string `json:"machineLabel,omitempty"`
}

type launchFlight struct {
	receipt       launchReceipt
	recall        *recallLaunch
	foreground    *launchForeground
	pending       string
	busy          bool
	settled       bool
	clearReported bool
	lock          *os.File
	stopLock      func() bool
}

func (f *launchFlight) holdLock(ctx context.Context, file *os.File) {
	f.lock = file
	f.stopLock = context.AfterFunc(ctx, func() { file.Close() })
}

func samePlacement(a, b *api.ChildAdmission) bool {
	return a == b || a != nil && b != nil && *a == *b
}

// Read only the parts of the sealed command that govern placement and opening.
// Option schema changes across upgrades must not prevent replay of the bytes.
type launchEnvelope struct {
	Kind  string
	Value struct {
		Child           *api.ChildAdmission
		Saved, Expected api.SavedAddress
	}
}

func (r *launchReceipt) decodeCommand() error {
	if err := json.Unmarshal(r.Request, &r.command); err != nil {
		return err
	}
	if r.command.Kind == "" || !samePlacement(r.command.Value.Child, r.Placement) {
		return errors.New("sealed launch does not match the receipt")
	}
	return nil
}

func (r launchReceipt) path(c *fleetclient.Client) string {
	return filepath.Join(c.StateDirectory(), "launch-receipts", r.Key.ID+".json")
}

type invalidLaunchReceipt struct{ error }

func readLaunchReceipt(file *os.File, id string) (launchReceipt, error) {
	var r launchReceipt
	const limit = api.PromptWireLimit + api.RequestBodyLimit
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return r, err
	}
	if len(data) > limit {
		return r, errors.New("private state too large")
	}
	if err := strictjson.Decode(data, &r); err != nil {
		return r, invalidLaunchReceipt{err}
	}
	_, hostErr := machine.Parse(r.Host)
	_, groupErr := group.Parse(r.Echo.Group)
	if !r.Key.Valid() || r.Key.ID != id || !api.ValidEnrollment(r.Enrollment) || hostErr != nil || groupErr != nil {
		return r, invalidLaunchReceipt{errors.New("invalid launch identity or echo")}
	}
	if err := r.decodeCommand(); err != nil {
		return r, invalidLaunchReceipt{err}
	}
	if a := r.Placement; a != nil && (a.Launch != r.Key || a.DestinationHost != r.Host || a.DestinationEnrollment != r.Enrollment ||
		!api.ValidUUID(a.ID) || !api.ValidUUID(string(a.ParentIncarnation)) || !a.Parent.Valid()) {
		return r, invalidLaunchReceipt{errors.New("invalid launch placement")}
	}
	return r, nil
}

func claimLaunch(ctx context.Context, path, id string) (flight *launchFlight, err error) {
	file, err := privatefile.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if flight == nil {
			file.Close()
		}
	}()
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, nil
		}
		return nil, err
	}
	// The previous owner may have unlinked the receipt before we acquired its lock.
	held, err := file.Stat()
	if err != nil {
		return nil, err
	}
	current, err := os.Stat(path)
	if err != nil || !os.SameFile(held, current) {
		return nil, err
	}
	r, err := readLaunchReceipt(file, id)
	if err != nil {
		return nil, err
	}
	flight = &launchFlight{receipt: r}
	flight.holdLock(ctx, file)
	return flight, nil
}

type loadedLaunches struct {
	flights []*launchFlight
	reports map[string]bool
	badPath string
	badRead error
	err     error
}

func (m *model) loadLaunches() tea.Cmd {
	c, ctx := m.client, m.launchLocks
	if c == nil || m.readingLaunches {
		return nil
	}
	m.readingLaunches = true
	first := m.launches == nil
	reported := m.launchReadReports
	return func() tea.Msg {
		dir := filepath.Join(c.StateDirectory(), "launch-receipts")
		if first {
			if err := os.MkdirAll(dir, 0700); err != nil {
				return loadedLaunches{err: err}
			}
			if err := privatefile.SyncDirectory(c.StateDirectory()); err != nil {
				return loadedLaunches{err: err}
			}
		}
		// Serialize temp cleanup and publication of locked receipts.
		lock, err := privatefile.Lock(ctx, filepath.Join(dir, "lock"))
		if err != nil {
			return loadedLaunches{err: err}
		}
		defer lock.Close()
		files, err := os.ReadDir(dir)
		if err != nil {
			return loadedLaunches{err: err}
		}
		out := loadedLaunches{flights: []*launchFlight{}, reports: make(map[string]bool)}
		for _, file := range files {
			if strings.HasPrefix(file.Name(), ".skid-") && file.Type().IsRegular() {
				if err := os.Remove(filepath.Join(dir, file.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
					out.err = err
				}
			}
		}
		// A crashed writer may have renamed an entry before syncing the directory.
		if err := privatefile.SyncDirectory(dir); err != nil {
			return loadedLaunches{err: err}
		}
		for _, file := range files {
			name := file.Name()
			id, ok := strings.CutSuffix(name, ".json")
			if !ok {
				continue
			}
			f, err := claimLaunch(ctx, filepath.Join(dir, name), id)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if f != nil {
				out.flights = append(out.flights, f)
				continue
			}
			wasInvalid, seen := reported[name]
			_, invalid := errors.AsType[invalidLaunchReceipt](err)
			if err != nil && out.badRead == nil && (!seen || invalid && !wasInvalid) {
				out.badPath, out.badRead = name, err
				wasInvalid, seen = invalid, true
			}
			if seen {
				out.reports[name] = wasInvalid
			}
		}
		return out
	}
}

type launchForeground struct {
	watch *question
	after launchLanding
}

type launchLanding interface{ launchLanding() }

type createLanding struct{ draft *question }
type drawerLanding struct {
	reader *passageView
	drawer *passageTerminal
}

func (createLanding) launchLanding() {}
func (drawerLanding) launchLanding() {}

func (m *model) submitLaunch(q *question, request fleetclient.Request) tea.Cmd {
	d := q.create
	refuse := func(field formField, reason string) tea.Cmd {
		d.focusField(field)
		d.refusal = reason
		m.ask(q)
		return nil
	}
	if m.launches == nil {
		return refuse(d.focus, "checking saved launches · try again when ready")
	}
	caps := d.reviewedHost(m)
	if caps == nil || caps.Host != request.MachineID.String() {
		return refuse(formMachine, "host state unavailable · select the machine again")
	}
	key := api.OperationKey{Incarnation: caps.StoreIncarnation, ID: request.ID}
	if key.ID == "" {
		key.ID = newUUID()
	}
	if !key.Valid() || caps.Protocol != api.LifecycleProtocol || !api.ValidEnrollment(caps.Enrollment) {
		return refuse(formMachine, "launch scope changed · select the machine again")
	}
	r := launchReceipt{Key: key, Host: caps.Host, Enrollment: caps.Enrollment,
		Echo: launchEcho{Name: request.Name, CWD: request.CWD, Group: request.Group.String(), MachineLabel: d.machine.Label}}
	if request.LiveParent != nil {
		parent := d.parentTarget
		if parent == nil || parent.Target != *request.LiveParent {
			return refuse(formParent, "selected parent changed · choose it again")
		}
		r.Placement = &api.ChildAdmission{ID: api.WorkflowID("attached launch admission", key.String()),
			Parent: parent.Target, ParentIncarnation: parent.Incarnation, DestinationHost: caps.Host, DestinationEnrollment: caps.Enrollment, Launch: key}
	}
	var cmd api.CreateCommand = api.ShellCreate{CWD: request.CWD, Name: request.Name, Group: r.Echo.Group, Placement: r.Placement}
	var err error
	if request.Kind == fleetclient.LaunchAgent {
		in := request.AgentLaunch()
		if request.Interface == api.LaunchManaged && d.profile(m.createWorld()).Provider == "Claude" {
			in.RunAs, in.ExpectedAccount = api.PinSubscriber(request.ExpectedAccount), request.ExpectedAccount
		}
		cmd, err = fleetclient.SelectedCommand(*caps, key, in, r.Placement)
		if err != nil {
			return refuse(d.focus, err.Error())
		}
	}
	f := &launchFlight{receipt: r, recall: d.captureRecall(request)}
	watch := &question{verb: "check", origin: q.origin,
		check: func(*model) barFacts {
			facts := barFacts{subject: "launch on " + r.Echo.MachineLabel, note: f.pending, grant: r.Key.String()}
			if f.busy {
				facts.why, facts.note = "starting on "+r.Echo.MachineLabel, "starting on "+r.Echo.MachineLabel
			}
			return facts
		}}
	watch.perform = func(m *model) tea.Cmd {
		m.ask(watch)
		return m.checkLaunch(f, nil)
	}
	f.foreground = &launchForeground{watch, createLanding{q}}
	send, err := m.submitLaunchReceipt(f, cmd)
	if err != nil {
		return refuse(d.focus, err.Error())
	}
	m.ask(watch)
	m.receipt("starting on " + d.machine.Label)
	return send
}

func (m *model) submitLaunchReceipt(f *launchFlight, command api.CreateCommand) (tea.Cmd, error) {
	r := &f.receipt
	var err error
	r.Request, err = api.EncodeCreateCommand(command)
	if err != nil {
		return nil, err
	}
	if err := r.decodeCommand(); err != nil {
		return nil, err
	}
	// Both encoders use literal HTML so sealing the envelope preserves the command bytes.
	data, err := api.EncodeJSON(r)
	if err != nil || len(r.Request) > api.PromptWireLimit || len(data) > api.PromptWireLimit+api.RequestBodyLimit {
		return nil, errors.New("launch receipt is too large")
	}
	m.launches = append(m.launches, f)
	m.rebuild()
	return m.checkLaunch(f, data), nil
}

type launchStep int

const (
	readLaunch launchStep = iota
	putLaunch
	readRejectedLaunch
	readLaunchWithoutParent
	checkLaunchHost
	reserveLaunchParent
	finishLaunchParent
)

type launchAction int

const (
	launchUnknown launchAction = iota
	launchSend
	launchRead
	launchRecheckWithoutParent
	launchAdopt
	launchRefuse
	launchAbandon
)

type launchDecision struct {
	action     launchAction
	reason     string
	target     *api.LiveTarget
	field      formField
	keepDraft  bool
	freshBirth bool
}

func decideLaunch(step launchStep, rotated bool, row api.LifecycleLaunchReceipt, err error) launchDecision {
	var code string
	failure, ok := errors.AsType[*fleetclient.Failure](err)
	if ok {
		code = failure.Code
	}
	switch step {
	case finishLaunchParent:
		if err != nil {
			switch code {
			case "LifecycleConflict", "InvalidRequest", "OperationUnobserved", "OperationNotOwned", "machine_enrollment_changed", "machine_unknown":
			case "LifecyclePending":
				// Only a placed open proves a birth the child host can reconcile.
				if failure.HTTPStatus != http.StatusServiceUnavailable || row.Phase != api.LaunchOpened || row.Target == nil {
					return launchDecision{action: launchUnknown, reason: "parent registration unconfirmed"}
				}
			default:
				return launchDecision{action: launchUnknown, reason: "parent registration unconfirmed"}
			}
		}
		err = nil
	case reserveLaunchParent:
		switch code {
		case "BranchChanged":
			return launchDecision{action: launchRefuse, reason: "parent reservation ended", field: formParent}
		case "OperationUnobserved", "LifecycleConflict", "InvalidRequest":
			return launchDecision{action: launchRead}
		case "machine_enrollment_changed", "machine_unknown":
			return launchDecision{action: launchRecheckWithoutParent}
		}
		return launchDecision{action: launchUnknown, reason: "parent reservation unconfirmed"}
	case checkLaunchHost, readLaunch, putLaunch, readRejectedLaunch, readLaunchWithoutParent:
		switch code {
		case "OperationNotOwned", "machine_enrollment_changed", "machine_unknown":
			return launchDecision{action: launchAbandon, reason: "outcome unknown"}
		case "OperationUnobserved":
			if step == readLaunchWithoutParent {
				return launchDecision{action: launchAbandon, reason: "outcome unknown"}
			}
			if step != readLaunch && step != readRejectedLaunch {
				break
			}
			switch {
			case rotated:
				return launchDecision{action: launchRefuse, reason: "host was restored", field: formFieldCount}
			case step == readRejectedLaunch:
				return launchDecision{action: launchRefuse, reason: "launch rejected", field: formFieldCount}
			default:
				return launchDecision{action: launchSend}
			}
		case "LifecycleConflict", "InvalidRequest":
			if step == putLaunch {
				return launchDecision{action: launchRead}
			}
		}
	}
	if err == nil {
		switch row.Phase {
		case api.LaunchReserved:
			if step == readLaunch {
				return launchDecision{action: launchSend}
			}
		case api.LaunchOpened:
			if row.Target != nil {
				return launchDecision{action: launchAdopt, target: row.Target, freshBirth: true}
			}
		case api.LaunchRefused, api.LaunchEnded, api.LaunchCanceled:
			if row.Phase == api.LaunchRefused && row.Reason == api.LaunchWriterInUse && row.Target != nil {
				return launchDecision{action: launchAdopt, target: row.Target}
			}
			reason := cmp.Or(api.ProfileUnavailableText(row.Reason), row.Reason, string(row.Phase))
			if row.Effects != nil {
				reason = cmp.Or(row.Effects.Message, reason)
			}
			if row.Reason == layoutUnapprovedCode {
				reason = layoutUnapproved
			}
			return launchDecision{action: launchRefuse, reason: reason, field: launchRefusalField(row.Reason)}
		}
	}
	if step == readLaunchWithoutParent && err == nil {
		return launchDecision{action: launchAbandon, reason: "outcome unknown"}
	}
	if step == checkLaunchHost {
		return launchDecision{action: launchUnknown, reason: "could not check launch host"}
	}
	return launchDecision{action: launchUnknown, reason: cmp.Or(row.Reason, "outcome unknown · check launch")}
}

func (r launchReceipt) acceptsTarget(row api.LifecycleLaunchReceipt) bool {
	cmd := r.command
	_, native := row.Target.BindingTarget()
	switch cmd.Kind {
	case "shell":
		return native
	case "shell_from":
		_, owned := row.Target.Binding.(api.OwnedBinding)
		return native && owned
	case "resume", "resume_exact":
		provider := cmp.Or(cmd.Value.Saved.Conversation.Provider, cmd.Value.Expected.Conversation.Provider)
		if strings.EqualFold(provider, "Codex") && (native || row.Effects != nil && row.Effects.Interface == api.LaunchNative) {
			return row.ConfirmsNativeOpen()
		}
	}
	return true
}

func resolveLaunch(ctx context.Context, c *fleetclient.Client, r launchReceipt, first bool) launchDecision {
	caps := api.HostIdentity{Host: r.Host, Enrollment: r.Enrollment, StoreIncarnation: r.Key.Incarnation}
	present := func(step launchStep, row api.LifecycleLaunchReceipt, err error) launchDecision {
		if err == nil && !samePlacement(row.Placement, r.Placement) {
			return launchDecision{action: launchUnknown, reason: "launch placement changed"}
		}
		rotated := caps.StoreIncarnation != r.Key.Incarnation
		d := decideLaunch(step, rotated, row, err)
		if d.action == launchAdopt && !r.acceptsTarget(row) {
			return launchDecision{action: launchUnknown, reason: "launch target unconfirmed"}
		}
		if err == nil && r.Placement != nil && !rotated && (d.action == launchAdopt || d.action == launchRefuse) {
			_, err := c.FinishChild(ctx, *r.Placement)
			return decideLaunch(finishLaunchParent, rotated, row, err)
		}
		return d
	}
	read := func(step launchStep) launchDecision {
		row, err := c.GetLifecycleLaunch(ctx, caps, r.Key)
		if first && step == readLaunchWithoutParent {
			if failure, ok := errors.AsType[*fleetclient.Failure](err); ok && failure.Code == "OperationUnobserved" {
				return launchDecision{action: launchRefuse, reason: "parent left the fleet · choose it again", field: formParent, keepDraft: true}
			}
		}
		return present(step, row, err)
	}
	readCaps := func() error {
		current, err := c.HostAdvertisement(ctx, r.Host, r.Enrollment)
		caps.StoreIncarnation = current.StoreIncarnation
		return err
	}
	recheck := func(step launchStep) launchDecision {
		if err := readCaps(); err != nil {
			if step != readLaunchWithoutParent {
				step = checkLaunchHost
			}
			return decideLaunch(step, false, api.LifecycleLaunchReceipt{}, err)
		}
		return read(step)
	}
	// Check a placed launch's destination before reserving on a separate host.
	if !first || r.Placement != nil {
		if err := readCaps(); err != nil {
			return decideLaunch(checkLaunchHost, false, api.LifecycleLaunchReceipt{}, err)
		}
	}
	if !first || caps.StoreIncarnation != r.Key.Incarnation {
		if d := read(readLaunch); d.action != launchSend {
			return d
		}
	}
	if a := r.Placement; a != nil {
		if err := c.ReserveLaunchChild(ctx, *a); err != nil {
			d := decideLaunch(reserveLaunchParent, false, api.LifecycleLaunchReceipt{}, err)
			switch d.action {
			case launchRead:
				return recheck(readRejectedLaunch)
			case launchRecheckWithoutParent:
				return recheck(readLaunchWithoutParent)
			}
			return d
		}
	}
	row, err := c.PutLaunchBytes(ctx, caps, r.Key, r.Request)
	d := present(putLaunch, row, err)
	if d.action == launchRead {
		return recheck(readRejectedLaunch)
	}
	return d
}

type launchSettled struct {
	flight *launchFlight
	launchDecision
	saveErr error
}

func (f *launchFlight) save(ctx context.Context, path string, data []byte) error {
	dirLock, err := privatefile.Lock(ctx, filepath.Join(filepath.Dir(path), "lock"))
	if err != nil {
		return err
	}
	defer dirLock.Close()
	saveErr := privatefile.WriteFile(path, data)
	// A failed directory sync can leave the final file visible.
	file, err := privatefile.Open(path)
	if err == nil {
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			f.holdLock(ctx, file)
			return saveErr
		}
		file.Close()
	}
	if !errors.Is(err, syscall.EWOULDBLOCK) {
		if removeErr := privatefile.Remove(path); removeErr != nil {
			return errors.Join(cmp.Or(saveErr, err), fmt.Errorf("could not remove unsaved launch receipt: %w", removeErr))
		}
	}
	return cmp.Or(saveErr, err)
}

func (m *model) checkLaunch(f *launchFlight, data []byte) tea.Cmd {
	if f.busy || f.settled {
		return nil
	}
	f.busy = true
	parent, c, r := m.launchLocks, m.client, f.receipt
	return func() tea.Msg {
		if data != nil {
			if err := f.save(parent, r.path(c), data); err != nil {
				return launchSettled{flight: f, saveErr: err}
			}
		}
		ctx, cancel := context.WithTimeout(parent, fleetclient.Timeout)
		defer cancel()
		return launchSettled{flight: f, launchDecision: resolveLaunch(ctx, c, r, data != nil)}
	}
}

func (m *model) updateLaunch(msg tea.Msg) (tea.Cmd, bool) {
	switch v := msg.(type) {
	case loadedLaunches:
		m.readingLaunches = false
		if v.err != nil {
			m.fail(v.err.Error())
		}
		if v.reports != nil {
			m.launchReadReports = v.reports
		}
		if v.badRead != nil {
			path := filepath.Join(m.client.StateDirectory(), "launch-receipts", v.badPath)
			notice, remedy := "could not read launch receipt", "restore a valid copy or repair access"
			if v.reports[v.badPath] {
				notice, remedy = "invalid launch receipt", "restore a valid copy"
			}
			m.fail(fmt.Sprintf("%s %s · %v · %s, or reconcile the original launch before removing it", notice, path, v.badRead, remedy))
		}
		if m.launches == nil {
			m.launches = v.flights
		} else {
			m.launches = append(m.launches, v.flights...)
		}
		var cmds []tea.Cmd
		for _, f := range m.launches {
			cmds = append(cmds, m.checkLaunch(f, nil))
		}
		m.launches = slices.DeleteFunc(m.launches, m.clearSettledLaunch)
		if len(v.flights) > 0 {
			m.rebuild()
		}
		return tea.Batch(cmds...), true
	case launchSettled:
		return m.settleLaunch(v), true
	}
	return nil, false
}

func (m *model) settleLaunch(v launchSettled) tea.Cmd {
	f := v.flight
	f.busy = false
	if v.saveErr != nil {
		v.launchDecision = launchDecision{action: launchRefuse, reason: "could not save launch receipt · " + v.saveErr.Error(), field: formFieldCount}
	}
	foreground := f.foreground != nil && m.bar == f.foreground.watch && m.outerFocused() && !m.rail.moving &&
		(f.foreground.watch.origin == nil || m.closeOriginCurrent(f.foreground.watch.origin))
	if foreground {
		if drawer, ok := f.foreground.after.(drawerLanding); ok {
			w := f.foreground.watch
			foreground = drawer.reader.terminalDrawer == drawer.drawer && w.place.current(m) && w.check(m).ended == nil
		}
	}
	if f.foreground != nil && m.bar == f.foreground.watch && !foreground {
		m.bar = nil
	}
	r := f.receipt
	index := m.peerIndex(r.Host)
	label := r.Echo.MachineLabel
	if index >= 0 {
		label = cmp.Or(m.peers[index].Label, label)
	}
	subject := displaytext.SingleLine(cmp.Or(r.Echo.Name, "session") + " on " + cmp.Or(label, "launch host"))
	if v.action == launchAdopt && index < 0 && !(foreground && m.standalone) {
		v.action, v.reason = launchUnknown, "session opened · waiting for host inventory"
	}
	if v.action == launchUnknown {
		reason := displaytext.SingleLine(v.reason)
		if f.pending != reason {
			if !foreground {
				m.receipt(subject + " · " + reason)
			}
			f.pending = reason
			m.rebuild()
		}
		return nil
	}
	var command tea.Cmd
	if foreground {
		m.bar = nil
	}
	if v.action == launchAdopt {
		if v.freshBirth {
			m.rememberSession(f.recall)
		}
		value := fleetclient.ObservedLifecycleLaunch(*v.target, r.Echo.Name, r.Echo.CWD, r.Echo.Group)
		value.Label = label
		if foreground {
			switch landing := f.foreground.after.(type) {
			case createLanding:
				command = m.openCreatedSession(index, f.foreground.watch.origin, value)
			case drawerLanding:
				m.recordCreated(index, value.Session)
				target, _ := fleetclient.RawTerminalForLive(*v.target) // accepted shell_from is an owned pane
				command = landing.reader.visitShell(shellChoice{r.Echo.Name + " · " + target.PaneID, target})
			}
		} else {
			m.recordCreated(index, value.Session)
			m.receipt(subject + " · created · open it from sessions")
		}
	} else {
		reason := displaytext.SingleLine(v.reason)
		var draft *question
		if foreground {
			if landing, ok := f.foreground.after.(createLanding); ok {
				draft = landing.draft
			}
		}
		if q := draft; q != nil && v.action == launchRefuse && (v.saveErr != nil || v.keepDraft || v.field != formFieldCount) {
			d := q.create
			if v.field != formFieldCount {
				d.focusField(v.field)
			}
			d.refusal = reason
			m.openDraft(d, q.origin)
		} else {
			m.fail(subject + " · " + reason)
			if foreground && f.foreground.watch.origin != nil {
				m.home = homePending{f.foreground.watch.origin}
			}
		}
	}
	f.foreground = nil
	f.settled = true
	if m.clearSettledLaunch(f) {
		m.launches = slices.DeleteFunc(m.launches, func(other *launchFlight) bool { return other == f })
	}
	m.rebuild()
	return command
}

func (m *model) clearSettledLaunch(f *launchFlight) bool {
	if !f.settled {
		return false
	}
	if f.lock != nil {
		if err := privatefile.Remove(f.receipt.path(m.client)); err != nil {
			if !f.clearReported {
				f.clearReported = true
				m.fail("could not clear launch receipt · " + err.Error())
			}
			return false
		}
		f.stopLock()
		f.lock.Close()
	}
	return true
}
