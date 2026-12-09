package sessionui

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

// The start command owns a fresh receipt once. The receipt has no write payload
// or client-side retry authority. Recovery can only observe its original key.
type shellReceipt struct {
	Key        api.OperationKey `json:"key" required:"true"`
	Host       string           `json:"host" required:"true"`
	Enrollment string           `json:"enrollment" required:"true"`
	Name       string           `json:"name" required:"true"`
	CWD        string           `json:"cwd" required:"true"`
	Group      string           `json:"group" required:"true"`
}

func (r shellReceipt) authority() api.HostCapabilities {
	return api.HostCapabilities{Protocol: api.LifecycleProtocol, Host: r.Host,
		Enrollment: r.Enrollment, StoreIncarnation: r.Key.Incarnation}
}

func (r shellReceipt) form(m *model) createForm {
	label := r.Host
	if peer := m.createWorld().peer(r.Host); peer != nil {
		label = peer.Label
	}
	g, _ := group.Parse(r.Group)
	return createForm{machine: fleetclient.Machine{Handle: r.Host, Label: label},
		target: terminalTarget{}, place: folder{path: r.CWD}, name: r.Name, group: g, groupAccepted: true}
}

func (r shellReceipt) path(c *fleetclient.Client) string {
	return filepath.Join(launchDir(c, r.Key.ID), "shell-receipt.json")
}

func (r shellReceipt) save(c *fleetclient.Client) error {
	path := r.path(c)
	if err := writeLaunchJSON(path, r); err != nil {
		return err
	}
	// WriteFile syncs the containing directory, not the new entries for that
	// directory and the draft-launches root. Neither may disappear after put.
	base := launchDir(c, "")
	return errors.Join(privatefile.SyncDirectory(base), privatefile.SyncDirectory(filepath.Dir(base)))
}

func readShellReceipt(base, id string) (shellReceipt, error) {
	data, err := privatefile.Read(filepath.Join(base, id, "shell-receipt.json"), 8192)
	if err != nil {
		return shellReceipt{}, err
	}
	var r shellReceipt
	if err := strictjson.Decode(data, &r); err != nil {
		return shellReceipt{}, err
	}
	_, hostErr := machine.Parse(r.Host)
	_, groupErr := group.Parse(r.Group)
	cwd, _, _ := parseDirectoryDraft(r.CWD)
	if !r.Key.Valid() || r.Key.ID != id || !api.ValidEnrollment(r.Enrollment) || hostErr != nil || groupErr != nil || cwd == "" || cwd != r.CWD {
		return shellReceipt{}, errors.New("invalid saved shell receipt")
	}
	return r, nil
}

type shellFlight struct {
	receipt  shellReceipt
	checking bool
	result   shellOutcome
}

func (f *shellFlight) operationKey() api.OperationKey { return f.receipt.Key }

type shellOutcome interface{ shellOutcome() }
type shellUnobserved struct{ reason string }
type shellNotOpened struct {
	reason string
	field  formField
}
type shellOpened struct{ session fleetclient.ObservedSession }

func (shellUnobserved) shellOutcome() {}
func (shellNotOpened) shellOutcome()  {}
func (shellOpened) shellOutcome()     {}

type shellSettled struct {
	flight *shellFlight
	result shellOutcome
}

type shellRetired struct{ err error }

func (m *model) submitShell(request fleetclient.Request) tea.Cmd {
	if m.shellReceipts == nil {
		return m.refuseForm(m.form.focus, "checking saved launches · try again when ready")
	}
	peer := m.draftPeer()
	if peer == nil || peer.LifecycleAuthority == nil || peer.Machine != request.MachineID.String() {
		return m.refuseForm(formMachine, "host state unavailable · select the machine again")
	}
	caps := *peer.LifecycleAuthority
	key := api.OperationKey{Incarnation: caps.StoreIncarnation, ID: newUUID()}
	if !key.Valid() || caps.Host != peer.Machine || caps.Protocol != api.LifecycleProtocol || !api.ValidEnrollment(caps.Enrollment) {
		return m.refuseForm(formMachine, "launch scope changed · select the machine again")
	}
	request.ID = key.String()
	r := shellReceipt{Key: key, Host: caps.Host, Enrollment: caps.Enrollment,
		Name: request.Name, CWD: request.CWD, Group: request.Group.String()}
	f := &shellFlight{receipt: r, checking: true}
	m.form.submission = f
	m.shellReceipts = append(m.shellReceipts, f)
	m.receipt("starting on " + peer.Label + " · enter checks the same launch")
	client, parent := m.client, m.ctx
	return func() tea.Msg {
		if err := r.save(client); err != nil {
			return shellSettled{f, shellNotOpened{"could not save the shell receipt · nothing was sent", formFieldCount}}
		}
		ctx, cancel := context.WithTimeout(parent, fleetclient.Timeout)
		defer cancel()
		if ctx.Err() != nil {
			return shellSettled{f, shellNotOpened{"launch canceled · nothing was sent", formFieldCount}}
		}
		result := client.StartPreparedTerminal(ctx, caps, request)
		failure := result.Error
		if result.OK {
			started := result.Value.(fleetclient.StartResult)
			if started.Terminal != nil {
				return shellSettled{f, shellOpened{*started.Terminal}}
			}
			if started.LaunchReason != "" {
				return shellSettled{f, shellNotOpened{started.LaunchReason, launchRefusalField("launch_refused", started.LaunchReason)}}
			}
			failure = started.Failure
		}
		if failure != nil && failure.Dispatch == "not_sent" {
			return shellSettled{f, shellNotOpened{reviewError(failure), launchRefusalField(failure.Code, "")}}
		}
		return shellSettled{f, shellUnobserved{"outcome unknown · enter checks the same launch"}}
	}
}

func (m *model) recoverableShell() *shellFlight {
	if len(m.shellReceipts) != 0 {
		return m.shellReceipts[0]
	}
	return nil
}

func (m *model) checkShell(f *shellFlight) tea.Cmd {
	switch f.result.(type) {
	case shellOpened, shellNotOpened:
		return m.settleShell(f)
	}
	if f.checking {
		m.receipt("checking the same launch")
		return nil
	}
	f.checking = true
	m.receipt("checking the same launch")
	client, parent, r := m.client, m.ctx, f.receipt
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, fleetclient.Timeout)
		defer cancel()
		receipt, err := client.GetLifecycleLaunch(ctx, r.authority(), r.Key)
		if err == nil {
			switch receipt.Phase {
			case api.LaunchOpened:
				if receipt.Target != nil {
					if _, native := receipt.Target.BindingTarget(); native {
						return shellSettled{f, shellOpened{fleetclient.ObservedLifecycleLaunch(*receipt.Target, r.Name, r.CWD, r.Group)}}
					}
				}
			case api.LaunchEnded, api.LaunchRefused, api.LaunchCanceled:
				return shellSettled{f, shellNotOpened{cmp.Or(receipt.Reason, "terminal did not open"), launchRefusalField("launch_refused", receipt.Reason)}}
			}
		}
		return shellSettled{f, shellUnobserved{"outcome unknown · enter checks the same launch"}}
	}
}

func (m *model) settleShell(f *shellFlight) tea.Cmd {
	m.shellReceipts = slices.DeleteFunc(m.shellReceipts, func(current *shellFlight) bool { return current == f })
	path := f.receipt.path(m.client)
	retire := func() tea.Msg {
		if err := privatefile.Remove(path); err != nil {
			return shellRetired{err}
		}
		return shellRetired{privatefile.Remove(filepath.Dir(path))}
	}
	var command tea.Cmd
	if opened, ok := f.result.(shellOpened); ok {
		if peer := m.createWorld().peer(f.receipt.Host); peer != nil {
			opened.session.Label = peer.Label
		}
		m.form, m.fold = createDraft{}, fold{}
		m.clearDirectorySearch()
		command = m.adoptDraftCreated(f.receipt.Key, opened.session)
	} else {
		m.form.submission = nil
		refused := f.result.(shellNotOpened)
		field := m.form.focus
		if refused.field < formFieldCount {
			field = refused.field
		}
		m.refuseForm(field, displaytext.SingleLine(refused.reason))
	}
	return tea.Batch(command, retire)
}

func (m *model) shellStatus() []string {
	var lines []string
	for _, f := range m.shellReceipts {
		var status string
		switch result := f.result.(type) {
		case shellOpened:
			status = "created · waiting to open"
		case shellNotOpened:
			status = displaytext.SingleLine(result.reason)
		case shellUnobserved:
			status = result.reason
		default:
			status = "starting"
		}
		lines = append(lines, cmp.Or(f.receipt.Name, "terminal")+" · "+status)
	}
	return lines
}
