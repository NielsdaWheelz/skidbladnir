package sessionui

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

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
}

type launchEcho struct {
	Name  string `json:"name" required:"true"`
	CWD   string `json:"cwd" required:"true"`
	Group string `json:"group" required:"true"`
}

type launchFlight struct {
	receipt launchReceipt
	recall  *recallLaunch
	unsaved []byte
	pending string
	busy    bool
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

func (r launchReceipt) path(c *fleetclient.Client) string {
	return filepath.Join(c.StateDirectory(), "launch-receipts", r.Key.ID+".json")
}

func readLaunchReceipt(path, id string) (launchReceipt, error) {
	var r launchReceipt
	data, err := privatefile.Read(path, api.PromptWireLimit+api.RequestBodyLimit)
	if err != nil {
		return r, err
	}
	if err := strictjson.Decode(data, &r); err != nil {
		return r, err
	}
	_, hostErr := machine.Parse(r.Host)
	_, groupErr := group.Parse(r.Echo.Group)
	if !r.Key.Valid() || r.Key.ID != id || !api.ValidEnrollment(r.Enrollment) || hostErr != nil || groupErr != nil {
		return r, errors.New("invalid launch identity or echo")
	}
	var cmd launchEnvelope
	if json.Unmarshal(r.Request, &cmd) != nil || cmd.Kind == "" || !samePlacement(cmd.Value.Child, r.Placement) {
		return r, errors.New("sealed launch does not match the receipt")
	}
	if a := r.Placement; a != nil && (a.Launch != r.Key || a.DestinationHost != r.Host || a.DestinationEnrollment != r.Enrollment ||
		!api.ValidUUID(a.ID) || !api.ValidUUID(string(a.ParentIncarnation)) || !a.Parent.Valid()) {
		return r, errors.New("invalid launch placement")
	}
	return r, nil
}

type loadedLaunches struct {
	flights []*launchFlight
	err     error
}

func (m *model) loadLaunches() tea.Cmd {
	c := m.client
	if c == nil || m.readingLaunches {
		return nil
	}
	m.readingLaunches = true
	first := m.launches == nil
	known := make(map[string]bool, len(m.launches))
	for _, f := range m.launches {
		known[f.receipt.Key.ID] = true
	}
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
		files, err := os.ReadDir(dir)
		if err != nil {
			return loadedLaunches{err: err}
		}
		// A concurrent writer may have renamed an entry but not yet synced the directory.
		if err := privatefile.SyncDirectory(dir); err != nil {
			return loadedLaunches{err: err}
		}
		out := loadedLaunches{flights: []*launchFlight{}}
		for _, file := range files {
			id, ok := strings.CutSuffix(file.Name(), ".json")
			if !ok || known[id] {
				continue
			}
			r, err := readLaunchReceipt(filepath.Join(dir, file.Name()), id)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				out.err = fmt.Errorf("could not read launch receipt %s: %w", file.Name(), err)
				continue
			}
			out.flights = append(out.flights, &launchFlight{receipt: r})
		}
		return out
	}
}

func (m *model) submitLaunch(request fleetclient.Request) tea.Cmd {
	if m.launches == nil {
		return m.refuseForm(m.form.focus, "checking saved launches · try again when ready")
	}
	caps := m.reviewedLaunchHost()
	if caps == nil || caps.Host != request.MachineID.String() {
		return m.refuseForm(formMachine, "host state unavailable · select the machine again")
	}
	key := api.OperationKey{Incarnation: caps.StoreIncarnation, ID: request.ID}
	if key.ID == "" {
		key.ID = newUUID()
	}
	if !key.Valid() || caps.Protocol != api.LifecycleProtocol || !api.ValidEnrollment(caps.Enrollment) {
		return m.refuseForm(formMachine, "launch scope changed · select the machine again")
	}
	r := launchReceipt{Key: key, Host: caps.Host, Enrollment: caps.Enrollment,
		Echo: launchEcho{request.Name, request.CWD, request.Group.String()}}
	if request.LiveParent != nil {
		parent := m.form.parentTarget
		if parent == nil || parent.Target != *request.LiveParent {
			return m.refuseForm(formParent, "selected parent changed · choose it again")
		}
		r.Placement = &api.ChildAdmission{ID: api.WorkflowID("attached launch admission", key.String()),
			Parent: parent.Target, ParentIncarnation: parent.Incarnation, DestinationHost: caps.Host, DestinationEnrollment: caps.Enrollment, Launch: key}
	}
	var cmd api.CreateCommand = api.ShellCreate{CWD: request.CWD, Name: request.Name, Group: r.Echo.Group, Placement: r.Placement}
	var err error
	if request.Kind == fleetclient.LaunchAgent {
		cmd, err = fleetclient.SelectedCommand(*caps, key, request.AgentLaunch(), r.Placement)
		if err != nil {
			return m.refuseForm(m.form.focus, err.Error())
		}
	}
	r.Request, err = api.EncodeCreateCommand(cmd)
	if err != nil {
		return m.refuseForm(m.form.focus, err.Error())
	}
	// Both encoders use compact JSON with literal HTML. Marshaling the
	// RawMessage with json.Marshal would change sealed bytes containing '<' or '&'.
	data, err := api.EncodeJSON(r)
	if err != nil || len(r.Request) > api.PromptWireLimit || len(data) > api.PromptWireLimit+api.RequestBodyLimit {
		return m.refuseForm(m.form.focus, "launch receipt is too large")
	}
	f := &launchFlight{receipt: r, recall: m.captureRecall(request), unsaved: data}
	m.form.submission = f
	m.launches = append(m.launches, f)
	m.receipt("starting on " + m.form.machine.Label)
	return m.checkLaunch(f, true)
}

type launchStep int

const (
	firstLaunch launchStep = iota
	readLaunch
	putLaunch
	readRejectedLaunch
	checkLaunchHost
	reserveLaunchParent
	finishLaunchParent
)

type launchAction int

const (
	launchUnknown launchAction = iota
	launchSend
	launchRead
	launchAdopt
	launchRefuse
	launchAbandon
)

type launchDecision struct {
	action launchAction
	reason string
	target *api.LiveTarget
	field  formField
}

func decideLaunch(step launchStep, rotated bool, row api.LifecycleLaunchReceipt, err error) launchDecision {
	if step == firstLaunch {
		return launchDecision{action: launchSend}
	}
	if failure, ok := errors.AsType[*fleetclient.Failure](err); ok {
		switch failure.Code {
		case "OperationNotOwned", "machine_enrollment_changed":
			return launchDecision{action: launchAbandon, reason: "outcome unknown"}
		case "OperationUnobserved":
			if step == reserveLaunchParent {
				return launchDecision{action: launchRead}
			}
			if step != readLaunch && step != readRejectedLaunch {
				break
			}
			switch {
			case rotated:
				return launchDecision{action: launchRefuse, reason: "host was restored"}
			case step == readRejectedLaunch:
				return launchDecision{action: launchRefuse, reason: "launch rejected", field: formFieldCount}
			default:
				return launchDecision{action: launchSend}
			}
		case "BranchChanged":
			if step == reserveLaunchParent {
				return launchDecision{action: launchRefuse, reason: "parent reservation ended", field: formParent}
			}
		case "LifecycleConflict", "InvalidRequest":
			if step == putLaunch || step == reserveLaunchParent {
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
				return launchDecision{action: launchAdopt, target: row.Target}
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
	switch step {
	case checkLaunchHost:
		return launchDecision{action: launchUnknown, reason: "could not check launch host"}
	case reserveLaunchParent:
		return launchDecision{action: launchUnknown, reason: "parent reservation unconfirmed"}
	case finishLaunchParent:
		return launchDecision{action: launchUnknown, reason: "parent registration unconfirmed"}
	}
	return launchDecision{action: launchUnknown, reason: cmp.Or(row.Reason, "outcome unknown · check launch")}
}

func (r launchReceipt) acceptsTarget(row api.LifecycleLaunchReceipt) bool {
	var cmd launchEnvelope
	if json.Unmarshal(r.Request, &cmd) != nil {
		return false
	}
	_, native := row.Target.BindingTarget()
	switch cmd.Kind {
	case "shell":
		return native
	case "resume", "resume_exact":
		provider := cmp.Or(cmd.Value.Saved.Conversation.Provider, cmd.Value.Expected.Conversation.Provider)
		if strings.EqualFold(provider, "Codex") && (native || row.Effects != nil && row.Effects.Interface == api.LaunchNative) {
			return row.ConfirmsNativeOpen()
		}
	}
	return true
}

func resolveLaunch(ctx context.Context, c *fleetclient.Client, r launchReceipt, first bool) launchDecision {
	caps := api.HostCapabilities{Host: r.Host, Enrollment: r.Enrollment, StoreIncarnation: r.Key.Incarnation}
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
			if _, err := c.FinishChild(ctx, *r.Placement); err != nil {
				return decideLaunch(finishLaunchParent, rotated, api.LifecycleLaunchReceipt{}, err)
			}
		}
		return d
	}
	read := func(step launchStep) launchDecision {
		// Only absence observed after rotation excludes a delayed original PUT.
		if step != firstLaunch || r.Placement != nil {
			inc, err := c.LaunchIncarnation(ctx, r.Host, r.Enrollment)
			if err != nil {
				return decideLaunch(checkLaunchHost, false, api.LifecycleLaunchReceipt{}, err)
			}
			caps.StoreIncarnation = inc
		}
		if step == firstLaunch {
			if caps.StoreIncarnation == r.Key.Incarnation {
				return decideLaunch(firstLaunch, false, api.LifecycleLaunchReceipt{}, nil)
			}
			step = readLaunch
		}
		row, err := c.GetLifecycleLaunch(ctx, caps, r.Key)
		return present(step, row, err)
	}

	step := readLaunch
	if first {
		step = firstLaunch
	}
	if d := read(step); d.action != launchSend {
		return d
	}
	if a := r.Placement; a != nil {
		if err := c.ReserveLaunchChild(ctx, *a); err != nil {
			d := decideLaunch(reserveLaunchParent, false, api.LifecycleLaunchReceipt{}, err)
			if d.action == launchRead {
				return read(readRejectedLaunch)
			}
			return d
		}
	}
	row, err := c.PutLaunchBytes(ctx, caps, r.Key, r.Request)
	d := present(putLaunch, row, err)
	if d.action == launchRead {
		return read(readRejectedLaunch)
	}
	return d
}

type clearLaunchReceipt string

func (m *model) clearLaunch(path clearLaunchReceipt) tea.Cmd {
	if err := privatefile.Remove(string(path)); err != nil {
		m.fail("could not clear launch receipt · " + err.Error())
		return tea.Tick(5*time.Second, func(time.Time) tea.Msg { return path })
	}
	return nil
}

type launchSettled struct {
	flight *launchFlight
	launchDecision
	saveErr error
}

func (m *model) checkLaunches() tea.Cmd {
	if m.launches == nil {
		return m.loadLaunches()
	}
	var cmds []tea.Cmd
	for _, f := range m.launches {
		cmds = append(cmds, m.checkLaunch(f, false))
	}
	return tea.Batch(cmds...)
}

func (m *model) checkLaunch(f *launchFlight, first bool) tea.Cmd {
	if f.busy {
		return nil
	}
	f.busy = true
	parent, c, r, data := m.ctx, m.client, f.receipt, f.unsaved
	return func() tea.Msg {
		if data != nil {
			if err := privatefile.WriteFile(r.path(c), data); err != nil {
				return launchSettled{flight: f, saveErr: err}
			}
		}
		ctx, cancel := context.WithTimeout(parent, fleetclient.Timeout)
		defer cancel()
		return launchSettled{flight: f, launchDecision: resolveLaunch(ctx, c, r, first)}
	}
}

func (m *model) updateLaunch(msg tea.Msg) (tea.Cmd, bool) {
	switch v := msg.(type) {
	case loadedLaunches:
		m.readingLaunches = false
		if v.err != nil {
			m.fail(v.err.Error())
		}
		if v.flights == nil && m.launches == nil {
			return nil, true
		}
		if m.launches == nil {
			m.launches = v.flights
		} else {
			for _, f := range v.flights {
				if !slices.ContainsFunc(m.launches, func(other *launchFlight) bool { return other.receipt.Key == f.receipt.Key }) {
					m.launches = append(m.launches, f)
				}
			}
		}
		cmd := m.checkLaunches()
		if visit := m.launchVisit; visit != nil && visit.recall {
			visit.recall, visit.status = false, ""
			cmd = tea.Batch(cmd, m.showVisitDraft(visit, m.openNewDraft()))
		}
		return cmd, true
	case clearLaunchReceipt:
		return m.clearLaunch(v), true
	case launchSettled:
		return m.settleLaunch(v), true
	}
	return nil, false
}

func (m *model) settleLaunch(v launchSettled) tea.Cmd {
	f := v.flight
	f.busy = false
	if v.saveErr != nil {
		// WriteFile may fail after rename. Retry these same bytes under this key.
		m.fail("could not sync launch receipt · " + v.saveErr.Error())
		return nil
	}
	f.unsaved = nil
	foreground := m.fold.kind == foldDraft && m.form.submission == f
	r := f.receipt
	index := m.peerIndex(r.Host)
	if v.action == launchAdopt && index < 0 && !(foreground && m.standalone) {
		v.action, v.reason = launchUnknown, "session opened · waiting for host inventory"
	}
	if v.action == launchUnknown {
		reason := displaytext.SingleLine(v.reason)
		if f.pending != reason {
			m.receipt(r.Host + " · " + reason)
		}
		f.pending = reason
		return nil
	}
	if parked := m.parkedLaunch; parked != nil && parked.submission == f {
		m.parkedLaunch = nil
	}
	var command tea.Cmd
	if v.action == launchAdopt {
		m.rememberSession(f.recall)
		value := fleetclient.ObservedLifecycleLaunch(*v.target, r.Echo.Name, r.Echo.CWD, r.Echo.Group)
		if index >= 0 {
			value.Label = m.peers[index].Label
		}
		if foreground {
			m.form, m.fold = createDraft{}, fold{}
			m.clearDirectorySearch()
			command = m.adoptDraftCreated(r.Key, value)
		} else {
			m.recordCreated(index, value.Session)
			m.rebuild()
			m.receipt("session created on " + r.Host + " · open it from sessions")
		}
	} else {
		reason := displaytext.SingleLine(v.reason)
		if foreground && (v.action == launchAbandon || m.form.machine.Handle == "") {
			// An abandoned key cannot authorize a retry. A recovered receipt
			// carries no editable form.
			m.form, m.fold = createDraft{}, fold{}
			if m.launchVisit != nil {
				command = m.finishVisitLaunch(reason)
			}
		} else if foreground {
			m.form.submission = nil
			field := v.field
			if field == formFieldCount {
				field = m.form.focus
			}
			m.refuseForm(field, reason)
		}
		m.fail(reason)
	}
	m.launches = slices.DeleteFunc(m.launches, func(other *launchFlight) bool { return other == f })
	return tea.Batch(command, m.clearLaunch(clearLaunchReceipt(r.path(m.client))))
}
