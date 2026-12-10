package sessionui

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

// The desktop owns one immutable draft snapshot. Only the execution host
// decides its launch.
type launchDraft struct {
	ID        string
	Machine   string
	Choices   []launchChoiceRequest
	Created   time.Time
	Complete  bool
	Authority api.HostCapabilities
}

type launchChoiceRequest struct {
	LaunchID  string
	Request   api.AgentLaunchRequest
	Parent    *api.LiveTarget
	Placement api.ChildAdmission `json:",omitzero"`
}

type launchProgress struct {
	LaunchID, State, Reason string
	Ref                     fleetclient.Reference
	Inspection              string         `json:",omitempty"`
	Live                    api.LiveTarget `json:",omitzero"`
}

type desktopLaunch struct {
	recall  *recallLaunch
	draft   launchDraft
	rows    []launchProgress
	running []bool
	open    bool
}

type launchDraftSaved struct {
	recall *recallLaunch
	draft  launchDraft
	err    error
}
type recoveredLaunches struct {
	drafts []launchDraft
	shells []shellReceipt
	err    error
}
type launchUpdated struct {
	id    string
	index int
	row   launchProgress
}

func launchDir(client *fleetclient.Client, id string) string {
	return filepath.Join(client.StateDirectory(), "draft-launches", id)
}

func writeLaunchJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(path, data)
}

func (m *model) submitDraftLaunch(r fleetclient.Request, recall *recallLaunch) tea.Cmd {
	if m.busy {
		return nil
	}
	peer := m.draftPeer()
	reviewed := m.reviewedLaunchHost()
	if reviewed == nil || peer.Machine != r.MachineID.String() {
		m.fail("host state unavailable · select the machine again")
		return nil
	}
	draft := launchDraft{ID: newUUID(), Machine: peer.Machine, Created: time.Now(), Authority: *reviewed}
	key, scoped := api.ParseOperationKey(r.ID)
	if !scoped {
		id := r.ID
		if id == "" {
			id = newUUID()
		}
		key = api.OperationKey{Incarnation: draft.Authority.StoreIncarnation, ID: id}
	}
	if r.Kind != fleetclient.LaunchAgent || r.MachineID.String() != draft.Machine || !key.Valid() ||
		key.Incarnation != draft.Authority.StoreIncarnation || r.LaunchEnrollment != "" && r.LaunchEnrollment != draft.Authority.Enrollment {
		m.fail("launch scope changed · select the machine again")
		return nil
	}
	options := r.AgentLaunch()
	options.Parent = nil
	draft.Choices = []launchChoiceRequest{{LaunchID: key.String(), Request: options, Parent: r.LiveParent}}
	m.busy = true
	m.form.submission = agentFlight{draft.ID, key}
	m.receipt("saving launch on " + peer.Label)
	client, parentContext := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(parentContext, fleetclient.Timeout)
		defer cancel()
		choice := &draft.Choices[0]
		if choice.Parent != nil {
			placement, err := client.ChildAdmission(ctx, *choice.Parent, draft.Authority, key, api.WorkflowID("attached launch admission", key.String()))
			if err != nil {
				return launchDraftSaved{draft: draft, err: err}
			}
			choice.Placement = placement
		}
		dir := launchDir(client, draft.ID)
		// Publish the draft only after its unattempted choice is durable.
		// A missing progress file cannot distinguish an old draft from a lost put.
		row := launchProgress{LaunchID: choice.LaunchID, State: "prepared"}
		if err := writeLaunchJSON(launchChoicePath(dir, 0), row); err != nil {
			_ = os.RemoveAll(dir)
			return launchDraftSaved{draft: draft, err: err}
		}
		path := filepath.Join(dir, "draft.json")
		err := writeLaunchJSON(path, draft)
		if err != nil {
			// A directory sync can fail after the journal rename. Preserve
			// the same admitted identities if the complete record is visible.
			data, readErr := privatefile.ReadAll(path)
			if errors.Is(readErr, os.ErrNotExist) {
				_ = os.RemoveAll(dir)
			} else if readErr == nil {
				expected, _ := json.Marshal(draft)
				if string(data) == string(expected) {
					err = privatefile.Sync(path)
				}
			}
		}
		return launchDraftSaved{recall, draft, err}
	}
}

func launchChoicePath(dir string, i int) string {
	return filepath.Join(dir, "choice-"+strconv.Itoa(i)+".json")
}

func (m *model) recoverDraftLaunches() tea.Cmd {
	client := m.client
	if client == nil {
		return nil
	}
	return func() tea.Msg {
		base := launchDir(client, "")
		dirs, err := os.ReadDir(base)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return recoveredLaunches{err: err}
		}
		var drafts []launchDraft
		var shells []shellReceipt
		var latest *launchDraft
		var unreadable error
		for _, d := range dirs {
			if !d.IsDir() || !api.ValidUUID(d.Name()) {
				continue
			}
			shell, err := readShellReceipt(base, d.Name())
			if err == nil {
				shells = append(shells, shell)
				continue
			}
			if !errors.Is(err, os.ErrNotExist) {
				unreadable = errors.New("one saved shell receipt could not be read")
				continue
			}
			data, err := privatefile.ReadAll(filepath.Join(base, d.Name(), "draft.json"))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			var draft launchDraft
			if err != nil || json.Unmarshal(data, &draft) != nil || draft.ID != d.Name() {
				unreadable = errors.New("one saved launch could not be read")
				continue
			}
			if draft.Complete {
				if latest == nil || draft.Created.After(latest.Created) {
					latest = &draft
				}
			} else {
				drafts = append(drafts, draft)
			}
		}
		if latest != nil {
			drafts = append(drafts, *latest)
		}
		slices.SortFunc(drafts, func(a, b launchDraft) int { return a.Created.Compare(b.Created) })
		return recoveredLaunches{drafts: drafts, shells: shells, err: unreadable}
	}
}

func (m *model) addDraftLaunch(d launchDraft, open bool, recall *recallLaunch) tea.Cmd {
	for _, run := range m.launches {
		if run.draft.ID == d.ID {
			return nil
		}
	}
	run := &desktopLaunch{recall: recall, draft: d, rows: make([]launchProgress, len(d.Choices)), running: make([]bool, len(d.Choices)), open: open}
	m.launches = append(m.launches, run)
	return m.advanceDraftLaunch(run)
}

func (m *model) retryDraftLaunches() tea.Cmd {
	var cmds []tea.Cmd
	for _, run := range m.launches {
		cmds = append(cmds, m.advanceDraftLaunch(run))
	}
	return tea.Batch(cmds...)
}

func (m *model) advanceDraftLaunch(run *desktopLaunch) tea.Cmd {
	var cmds []tea.Cmd
	for i := range run.draft.Choices {
		row := run.rows[i]
		if run.running[i] || row.State == "refused" || row.State == "created" {
			continue
		}
		cmds = append(cmds, m.advanceDraftRow(run, i))
	}
	return tea.Batch(cmds...)
}

func (m *model) advanceDraftRow(run *desktopLaunch, i int) tea.Cmd {
	client, ctx, draft := m.client, m.ctx, run.draft
	run.running[i] = true
	return func() tea.Msg { return advanceDraftChoice(ctx, client, draft, i) }
}

func (m *model) openLaunchResult(run *desktopLaunch, i int) tea.Cmd {
	row := run.rows[i]
	index := m.peerIndex(run.draft.Machine)
	if !row.Live.Valid() || row.State != "created" {
		return nil
	}
	options := run.draft.Choices[i].Request
	name, label := "", ""
	if options.OptionalTmuxName != nil {
		name = *options.OptionalTmuxName
	}
	if options.Group != nil {
		label = *options.Group
	}
	run.open = false
	value := fleetclient.ObservedLifecycleLaunch(row.Live, name, options.CWD, label)
	if index >= 0 {
		value.Label = m.peers[index].Label
	}
	key, _ := api.ParseOperationKey(row.LaunchID)
	m.form.submission = nil
	m.fold = fold{}
	m.clearDirectorySearch()
	return m.adoptDraftCreated(key, value)
}

func (m *model) settleForegroundLaunch(run *desktopLaunch) tea.Cmd {
	if run.rows[0].State == "refused" {
		row := run.rows[0]
		inspection, _ := fleetclient.DecodeReference(row.Inspection)
		m.form.submission, m.form.inspection = nil, fleetclient.Ref{Reference: inspection}
		if field := launchRefusalField("launch_refused", row.Reason); field < formFieldCount {
			m.focusForm(field)
			m.form.refusal = launchRefusalText(row.Reason)
		}
		m.fail("agent launch refused · " + launchRefusalText(row.Reason))
		run.open = false
		return nil
	}
	if run.rows[0].State == "created" {
		return m.openLaunchResult(run, 0)
	}
	return m.advanceDraftLaunch(run)
}

func advanceDraftChoice(ctx context.Context, c *fleetclient.Client, d launchDraft, i int) launchUpdated {
	dir := launchDir(c, d.ID)
	path := launchChoicePath(dir, i)
	choice := d.Choices[i]
	row := launchProgress{LaunchID: choice.LaunchID}
	msg := launchUpdated{id: d.ID, index: i}
	pending := func(reason string) launchUpdated {
		row.State, row.Reason = "pending", reason
		msg.row = row
		return msg
	}
	save := func(state, reason string) launchUpdated {
		row.State, row.Reason = state, reason
		if err := writeLaunchJSON(path, row); err != nil {
			return pending(err.Error())
		}
		msg.row = row
		return msg
	}
	lock, err := privatefile.Lock(ctx, path+".lock")
	if err != nil {
		return pending(err.Error())
	}
	defer lock.Close()
	observe := true
	data, err := privatefile.Read(path, 16<<10)
	if err == nil {
		if json.Unmarshal(data, &row) != nil || row.LaunchID != choice.LaunchID {
			return pending("invalid saved launch progress")
		}
		switch row.State {
		case "prepared":
			observe = false
		case "created", "refused":
			msg.row = row
			return msg
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return pending(err.Error())
	}
	if d.Complete {
		return pending("saved launch outcome unavailable")
	}
	key, valid := api.ParseOperationKey(row.LaunchID)
	if !valid || key.Incarnation != d.Authority.StoreIncarnation || d.Authority.Host != d.Machine {
		return pending("saved launch belongs to a previous host state")
	}
	if row.Ref.IsZero() {
		var placement *api.ChildAdmission
		if choice.Placement.Launch.Valid() {
			a := choice.Placement
			if a.Launch != key {
				a.Launch, a.ID = key, api.WorkflowID("attached launch admission", key.String())
			}
			placement = &a
		}
		var launch fleetclient.Result
		if observe {
			launch = c.ObserveSelectedLaunch(ctx, d.Authority, key, choice.Request, placement)
		} else {
			// Retain original-key observation authority before crossing the
			// dispatch boundary, even if the process dies during the request.
			if saved := save("pending", ""); saved.row.Reason != "" {
				return saved
			}
			launch = c.LaunchSelected(ctx, d.Authority, key, choice.Request, placement)
		}
		if !launch.OK {
			reason := reviewError(launch.Error)
			if !observe && launch.Error.Dispatch == "not_sent" {
				return save("prepared", reason)
			}
			return pending(reason)
		}
		birth := launch.Value.(fleetclient.ManagedLaunch)
		if birth.AdmissionFailure != nil {
			return pending(birth.AdmissionFailure.Error())
		}
		if birth.State == "refused" {
			if birth.Reason == api.LaunchWriterInUse && birth.Live != nil {
				existing := fleetclient.ObservedLifecycleLaunch(*birth.Live, "", choice.Request.CWD, "")
				row.Ref, row.Live = existing.Session.Ref.Reference, *birth.Live
				return save("created", birth.Message)
			}
			row.Inspection = birth.InspectionRef.Encode()
			return save("refused", cmp.Or(birth.Message, birth.Reason))
		}
		if birth.State != "created" || birth.Ref.IsZero() || birth.Live == nil {
			return pending("waiting for the selected session")
		}
		row.Ref, row.Live = birth.Ref.Reference, *birth.Live
	}
	return save("created", "")
}

func (m *model) updateDraftLaunch(msg tea.Msg) (tea.Cmd, bool) {
	switch v := msg.(type) {
	case recoveredLaunches:
		if m.shellReceipts == nil {
			m.shellReceipts = []*shellFlight{}
		}
		if v.err != nil {
			m.fail(v.err.Error())
		}
		var cmds []tea.Cmd
		for _, receipt := range v.shells {
			if !slices.ContainsFunc(m.shellReceipts, func(f *shellFlight) bool { return f.receipt.Key == receipt.Key }) {
				m.shellReceipts = append(m.shellReceipts, &shellFlight{receipt: receipt, result: shellUnobserved{"check the original launch"}})
			}
		}
		for _, d := range v.drafts {
			cmds = append(cmds, m.addDraftLaunch(d, false, nil))
			if !d.Complete && v.err == nil {
				m.receipt("checking a saved launch on " + d.Machine)
			}
		}
		return tea.Batch(cmds...), true
	case shellSettled:
		v.flight.checking, v.flight.result = false, v.result
		if m.fold.kind == foldDraft && m.form.submission == v.flight {
			if pending, ok := v.result.(shellUnobserved); ok {
				m.receipt(pending.reason)
				return nil, true
			}
			return m.settleShell(v.flight), true
		}
		m.receipt("shell receipt available · N checks the same launch")
		return nil, true
	case shellRetired:
		if v.err != nil {
			m.fail("could not clear the checked shell receipt")
		}
		return nil, true
	case launchDraftSaved:
		m.busy = false
		if v.err != nil {
			if m.form.isAgentFlight(v.draft.ID) {
				m.form.submission = nil
			}
			if parked := m.parkedLaunch; parked != nil && parked.isAgentFlight(v.draft.ID) {
				parked.submission = nil
			}
			m.fail("could not save the launch draft: " + v.err.Error())
			return nil, true
		}
		m.receipt("starting on " + m.form.machine.Label + " · enter checks the same launch")
		return m.addDraftLaunch(v.draft, true, v.recall), true
	case launchUpdated:
		for _, run := range m.launches {
			if run.draft.ID != v.id {
				continue
			}
			run.rows[v.index], run.running[v.index] = v.row, false
			if !v.row.Ref.IsZero() {
				m.rememberSession(run.recall)
				run.recall = nil
			}
			if !run.draft.Complete && !slices.ContainsFunc(run.rows, func(r launchProgress) bool { return r.State != "created" }) {
				summary := run.draft
				summary.Complete = true
				if err := writeLaunchJSON(filepath.Join(launchDir(m.client, summary.ID), "draft.json"), summary); err == nil {
					run.draft = summary
				} else {
					m.fail(err.Error())
				}
			}
			if run.open {
				if m.fold.kind == foldDraft && m.form.isAgentFlight(run.draft.ID) {
					if v.row.State == "refused" || v.row.State == "created" {
						return m.settleForegroundLaunch(run), true
					}
					if v.row.Reason != "" {
						m.receipt("check launch · " + displaytext.SingleLine(v.row.Reason))
					}
				}
			}
			break
		}
		return nil, true
	}
	return nil, false
}
