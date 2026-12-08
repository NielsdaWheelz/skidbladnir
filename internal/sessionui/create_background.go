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
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

// The desktop owns one immutable draft snapshot. Each target gets its own
// launch, upload scope and first input. Only the execution host decides them.
type launchDraft struct {
	ID       string
	Machine  string
	Prompt   string
	Files    []api.ReviewAttachment
	Choices  []launchChoiceRequest
	Created  time.Time
	Complete bool
}

type launchChoiceRequest struct {
	LaunchID, InputID string
	Request           api.AgentLaunchRequest
}

type launchProgress struct {
	LaunchID, InputID, State, Reason string
	Ref                              fleetclient.Reference
	Target                           api.ReviewTarget
	Epoch                            string
}

type desktopLaunch struct {
	recall  *recallLaunch
	draft   launchDraft
	rows    []launchProgress
	running []bool
	open    bool
}

type launchDraftSaved struct {
	recall     *recallLaunch
	draft      launchDraft
	background bool
	err        error
}
type recoveredLaunches struct {
	drafts []launchDraft
	err    error
}
type launchUpdated struct {
	id       string
	index    int
	row      launchProgress
	observed *fleetclient.ObservedSession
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

func (m *model) submitDraftLaunches(requests []fleetclient.Request, prompt string, files []*fleetclient.ReviewAttachmentFile, background bool, recall *recallLaunch) tea.Cmd {
	if m.busy || len(requests) == 0 {
		return nil
	}
	if problem := promptProblem(prompt); problem != "" {
		m.fail(problem)
		return nil
	}
	if len(files) > api.ReviewAttachmentCount {
		m.fail("too many attachments")
		return nil
	}
	draft := launchDraft{ID: newUUID(), Machine: requests[0].MachineID.String(), Prompt: prompt, Created: time.Now()}
	seen := make(map[[2]string]bool)
	for _, r := range requests {
		if r.ID == "" {
			r.ID = newUUID()
		}
		if r.Kind != fleetclient.LaunchAgent || r.MachineID.String() != draft.Machine || !api.ValidUUID(r.ID) || !api.ValidSHA256(r.ExpectedAccount) || r.Conversation != nil || r.ForkFrom != nil || r.ResumeFrom != "" {
			m.fail("choose a new conversation and a verified profile")
			return nil
		}
		modelID := ""
		if r.Model != nil {
			modelID = *r.Model
		}
		key := [2]string{r.Profile, modelID}
		if seen[key] || len(requests) > 1 && (modelID == "" || !r.NewWorktree || r.WorktreeBaseRef == "" || prompt == "" && len(files) == 0) {
			m.fail("choose distinct models, a base branch and a prompt or file")
			return nil
		}
		seen[key] = true
		draft.Choices = append(draft.Choices, launchChoiceRequest{r.ID, newUUID(), r.AgentLaunch()})
	}
	for _, f := range files {
		draft.Files = append(draft.Files, f.Descriptor)
	}
	m.busy = true
	client := m.client
	files = slices.Clone(files)
	return func() tea.Msg {
		dir := launchDir(client, draft.ID)
		for i, f := range files {
			sealed, err := f.Snapshot(draft.filePath(dir, i))
			if err == nil {
				err = sealed.Close()
			}
			if err != nil {
				_ = os.RemoveAll(dir)
				return launchDraftSaved{err: err}
			}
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
		return launchDraftSaved{recall, draft, background, err}
	}
}

func (d launchDraft) filePath(dir string, i int) string {
	return filepath.Join(dir, "files", strconv.Itoa(i), d.Files[i].Name)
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
		var latest *launchDraft
		var unreadable error
		for _, d := range dirs {
			if !d.IsDir() || !api.ValidUUID(d.Name()) {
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
		return recoveredLaunches{drafts: drafts, err: unreadable}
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

func (m *model) retryableDraftLaunchAt(index int) (*desktopLaunch, int) {
	for _, run := range m.launches {
		if index >= 0 && index < len(run.rows) {
			if run.rows[index].State == "refused" && !run.running[index] {
				return run, index
			}
			break
		}
		index -= len(run.rows)
	}
	return nil, 0
}

func (m *model) advanceDraftLaunch(run *desktopLaunch) tea.Cmd {
	var cmds []tea.Cmd
	for i := range run.draft.Choices {
		row := run.rows[i]
		if run.running[i] || row.State == "refused" || !run.open && (row.State == "sent" || row.State == "created") {
			continue
		}
		cmds = append(cmds, m.advanceDraftRow(run, i, false))
	}
	return tea.Batch(cmds...)
}

func (m *model) advanceDraftRow(run *desktopLaunch, i int, retry bool) tea.Cmd {
	client, ctx, draft, previous, open := m.client, m.ctx, run.draft, run.rows[i], run.open
	run.running[i] = true
	return func() tea.Msg {
		msg := advanceDraftChoice(ctx, client, draft, i, retry, previous)
		if open && (msg.row.State == "created" || msg.row.State == "sent") {
			msg.observed = observeCreatedSession(ctx, client, msg.row.Ref, api.LaunchManaged)
		}
		return msg
	}
}

func advanceDraftChoice(ctx context.Context, c *fleetclient.Client, d launchDraft, i int, retry bool, expected launchProgress) launchUpdated {
	dir := launchDir(c, d.ID)
	path := filepath.Join(dir, "choice-"+strconv.Itoa(i)+".json")
	choice := d.Choices[i]
	row := launchProgress{LaunchID: choice.LaunchID, InputID: choice.InputID}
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
	data, err := privatefile.Read(path, 16<<10)
	if err == nil {
		if json.Unmarshal(data, &row) != nil || !api.ValidUUID(row.LaunchID) || !api.ValidUUID(row.InputID) {
			return pending("invalid saved launch progress")
		}
		switch row.State {
		case "created", "sent":
			msg.row = row
			return msg
		case "refused":
			// Only a deliberate retry of the very refusal the user saw may
			// reserve another id. A transport error always keeps both ids.
			if !retry || expected != row {
				msg.row = row
				return msg
			}
			if row.Ref.IsZero() {
				row.LaunchID = newUUID()
			}
			row.InputID = newUUID()
			// A refused input made no admission. Recheck the writer's
			// current epoch, requiring the exact original public thread.
			row.Epoch = ""
			if saved := save("pending", ""); saved.row.Reason != "" {
				return saved
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return pending(err.Error())
	}
	if d.Complete {
		return pending("saved launch outcome unavailable")
	}
	if row.Ref.IsZero() {
		if choice.Request.Parent != nil {
			choice.Request.Admission = strings.ReplaceAll(row.LaunchID, "-", "")
		}
		launch := c.LaunchSelected(ctx, d.Machine, row.LaunchID, choice.Request)
		if !launch.OK {
			return pending(reviewError(launch.Error))
		}
		birth := launch.Value.(fleetclient.ManagedLaunch)
		if birth.AdmissionFailure != nil {
			return pending(birth.AdmissionFailure.Error())
		}
		if birth.State == "refused" {
			return save("refused", cmp.Or(birth.Message, birth.Reason))
		}
		if birth.State != "created" || birth.Ref.IsZero() {
			return pending("waiting for the selected session")
		}
		row.Ref = birth.Ref.Reference
		if saved := save("pending", ""); saved.row.Reason != "" {
			return saved
		}
	}
	if d.Prompt != "" || len(d.Files) > 0 {
		if row.Epoch == "" {
			target, epoch, err := c.DraftInputTarget(ctx, row.Ref, choice.Request, row.LaunchID)
			if err != nil {
				return pending(err.Error())
			}
			row.Target, row.Epoch = target, epoch
			if saved := save("pending", ""); saved.row.Reason != "" {
				return saved
			}
		}
		var uploads []*fleetclient.ReviewAttachmentFile
		for n, a := range d.Files {
			f, err := fleetclient.OpenReviewAttachment(d.filePath(dir, n), a.Kind)
			if err != nil {
				return pending("selected file unavailable: " + a.Name)
			}
			defer f.Close()
			if !f.MatchDraft(a, false) {
				return pending("selected file changed: " + a.Name)
			}
			uploads = append(uploads, f)
		}
		r := c.SendDraftInput(ctx, row.Ref, fleetclient.Request{Operation: "send", ID: row.InputID, Mode: "direct", ReviewTarget: &row.Target, Epoch: row.Epoch, Text: d.Prompt, Attachments: uploads, Interactive: choice.Request.Interactive})
		if !r.OK {
			reason := reviewError(r.Error)
			if r.Error.Dispatch == "not_sent" && (r.Error.Code == "ReviewAttachmentsUnavailable" || r.Error.Code == "invalid_attachment") {
				return save("refused", reason)
			}
			return pending(reason)
		}
		receipt := r.Value.(api.ReviewReceipt)
		switch receipt.State {
		case "accepted", "queued":
			msg = save("sent", "")
		case "refused", "invalid", "conflict":
			return save("refused", cmp.Or(receipt.Reason, receipt.State))
		default:
			return pending(receipt.State)
		}
	} else {
		msg = save("created", "")
	}
	return msg
}

func (m *model) draftLaunchStatus() []string {
	var lines []string
	for _, run := range m.launches {
		for i, choice := range run.draft.Choices {
			row := run.rows[i]
			name := cmp.Or(choice.Request.Profile, row.Target.Profile, "new-thread defaults")
			if choice.Request.Model != nil {
				name += " / " + *choice.Request.Model
			}
			state := cmp.Or(row.State, "starting")
			if run.open && (row.State == "created" || row.State == "sent") {
				state += " · waiting to open"
			}
			if row.Reason != "" {
				state += " · " + displaytext.SingleLine(row.Reason)
			}
			if !row.Ref.IsZero() {
				session := row.Ref.TmuxID
				if current := m.rowForReference(row.Ref); current != nil {
					session = current.Session.Name
				}
				state += " · " + displaytext.SingleLine(session)
			}
			lines = append(lines, fmt.Sprintf("%s · %s", name, state))
		}
	}
	return lines
}

func (m *model) updateDraftLaunch(msg tea.Msg) (tea.Cmd, bool) {
	switch v := msg.(type) {
	case recoveredLaunches:
		if v.err != nil {
			m.fail(v.err.Error())
		}
		var cmds []tea.Cmd
		for _, d := range v.drafts {
			cmds = append(cmds, m.addDraftLaunch(d, false, nil))
		}
		return tea.Batch(cmds...), true
	case launchDraftSaved:
		m.busy = false
		if v.err != nil {
			if m.form.send != nil {
				m.form.send.waiting = false
			}
			m.fail("could not save the launch draft: " + v.err.Error())
			return nil, true
		}
		m.advanceSubmittedDraft(v.background)
		return m.addDraftLaunch(v.draft, !v.background, v.recall), true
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
			if !run.draft.Complete && !slices.ContainsFunc(run.rows, func(r launchProgress) bool { return r.State != "sent" && r.State != "created" }) {
				// Every receipt already owns its target's input. Release the
				// desktop's file copies and prompt, leaving a small summary.
				summary := run.draft
				summary.Prompt, summary.Files, summary.Complete = "", nil, true
				dir := launchDir(m.client, summary.ID)
				if err := os.RemoveAll(filepath.Join(dir, "files")); err == nil {
					if err = writeLaunchJSON(filepath.Join(dir, "draft.json"), summary); err == nil {
						run.draft = summary
					} else {
						m.fail(err.Error())
					}
				} else {
					m.fail(err.Error())
				}
			}
			if run.open && v.observed != nil {
				if index := m.peerIndex(run.draft.Machine); index >= 0 {
					run.open = false
					return m.adoptCreated(index, *v.observed), true
				}
			}
			break
		}
		return nil, true
	}
	return nil, false
}
