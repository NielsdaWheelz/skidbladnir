package sessionui

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/clipperhouse/uax29/v2/graphemes"
)

const promptLengthNotice = "message limit is 120,000 characters after expanding quotes"

func promptProblem(text string) string {
	if strings.ContainsRune(text, 0) {
		return "remove the null character from the message"
	}
	if !api.ValidPromptText(text) {
		return promptLengthNotice
	}
	return ""
}

func composerProblem(segments []api.ReviewSegment) string {
	_, err := review.RenderSegments(segments)
	if errors.Is(err, review.ErrOversize) {
		return promptLengthNotice
	}
	if err != nil {
		for _, segment := range segments {
			if segment.Text != nil && strings.ContainsRune(*segment.Text, 0) {
				return "message contains a null character"
			}
		}
		return "invalid message text or citation"
	}
	return ""
}

type passageLocalEdit struct {
	unsent      bool                        // Only the reader that prepared this edit may make its first dispatch.
	Files       []passageAttachment         `json:"files,omitempty"`
	StashID     string                      `json:"stashId,omitempty"`
	StashInsert bool                        `json:"stashInsert,omitempty"`
	Threads     []api.ReviewThreadReference `json:"threads,omitempty"`
	Draft       []api.ReviewSegment         `json:"draft"`
	ID          string                      `json:"id"`
	Request     api.ReviewEditorEdit        `json:"request"`
}

type passageEditorState struct {
	Store          api.StoreIncarnation `json:"storeIncarnation,omitempty"`
	VisitReference string               `json:"visitReference,omitempty"`

	Recipient       *passageRecipient               `json:"recipient,omitempty"`
	StashReceipt    *passageStashReceipt            `json:"stashReceipt,omitempty"`
	ReceivedSwitch  string                          `json:"receivedSwitch,omitempty"`
	Switch          *passageSwitch                  `json:"switch,omitempty"`
	MainThreads     []api.ReviewThreadReference     `json:"mainThreads,omitempty"`
	SideChat        *passageSideChat                `json:"sideChat,omitempty"`
	MessageDrafts   map[string]passageQuestionDraft `json:"messageDrafts,omitempty"`
	MessageAnswers  map[string]passageAnswerAttempt `json:"messageAnswers,omitempty"`
	RequestAttempts requestAttempts                 `json:"requestAttempts,omitempty"`
	NoteThreads     []api.ReviewThreadReference     `json:"noteThreads,omitempty"`
	WorkReceipt     *passageWorkReceipt             `json:"workReceipt,omitempty"`
	Fork            *passageForkResult              `json:"fork,omitempty"`
	WaitUnknown     bool                            `json:"waitUnknown,omitempty"`
	LastChild       *passageChildDraft              `json:"lastChild,omitempty"`
	Base            []api.ReviewSegment             `json:"base,omitempty"`
	FollowUp        []api.ReviewSegment             `json:"followUp,omitempty"`
	FollowCaret     int                             `json:"followCaret,omitempty"`
	WaitRevision    int64                           `json:"waitRevision,omitempty"`
	ID              string                          `json:"id"`
	Revision        int64                           `json:"revision"`

	Draft                []api.ReviewSegment        `json:"draft"`
	Caret                int                        `json:"caret"`
	Dirty                bool                       `json:"dirty"`
	Conflict             bool                       `json:"conflict"`
	Edit                 *passageLocalEdit          `json:"edit,omitempty"`
	Note                 []api.ReviewSegment        `json:"note,omitempty"`
	NoteCaret            int                        `json:"noteCaret,omitempty"`
	CommandID            string                     `json:"commandId,omitempty"`
	DeliveryID           string                     `json:"deliveryId,omitempty"`
	Child                *passageChildDraft         `json:"child,omitempty"`
	Delivery             *api.ReviewDeliveryRequest `json:"delivery,omitempty"`
	MainAttachments      []passageAttachment        `json:"mainAttachments,omitempty"`
	NoteAttachments      []passageAttachment        `json:"noteAttachments,omitempty"`
	HandledRecalledNotes []string                   `json:"handledRecalledNotes,omitempty"`
	QueuedAttachments    []passageQueuedAttachments `json:"queuedAttachments,omitempty"`
}

type passageSendIntent struct {
	mode    string
	target  api.ReviewTarget
	epoch   string
	root    string
	draft   []api.ReviewSegment
	arm     freshContextArm
	compact string
}

type passageEditResponse struct {
	view   *passageView
	edit   *passageLocalEdit
	result api.ReviewEditorResult
	err    error
	first  bool
}

type passageFlush struct {
	view       *passageView
	generation uint64
}

type passageSendResponse struct {
	statusOperation
	view     *passageView
	action   string
	method   string
	delivery api.ReviewDelivery
	err      error
}

func passageSegmentSize(segment api.ReviewSegment) int {
	if segment.Citation != nil || segment.PullRequest != nil || segment.ReviewComment != nil {
		return 1
	}
	if segment.Text == nil {
		return 0
	}
	count := 0
	for g := graphemes.FromString(*segment.Text); g.Next(); {
		count++
	}
	return count
}

func passageDraftSize(segments []api.ReviewSegment) int {
	count := 0
	for _, segment := range segments {
		count += passageSegmentSize(segment)
	}
	return count
}

func passageSplit(segments []api.ReviewSegment, at int) ([]api.ReviewSegment, []api.ReviewSegment) {
	var left, right []api.ReviewSegment
	for i, segment := range segments {
		size := passageSegmentSize(segment)
		if at >= size {
			left = append(left, segment)
			at -= size
			continue
		}
		if at > 0 && segment.Text != nil {
			clusters := graphemes.FromString(*segment.Text)
			for range at {
				clusters.Next()
			}
			index := clusters.End()
			left = append(left, api.ReviewSegment{Text: new((*segment.Text)[:index])})
			right = append(right, api.ReviewSegment{Text: new((*segment.Text)[index:])})
			i++
		}
		return left, append(right, segments[i:]...)
	}
	return left, nil
}

func passageJoin(segments []api.ReviewSegment) []api.ReviewSegment {
	out := make([]api.ReviewSegment, 0, len(segments))
	var text strings.Builder
	for _, segment := range segments {
		if segment.Text != nil {
			text.WriteString(*segment.Text)
		} else {
			if text.Len() != 0 {
				out = append(out, api.ReviewSegment{Text: new(text.String())})
				text.Reset()
			}
			out = append(out, segment)
		}
	}
	if text.Len() != 0 {
		out = append(out, api.ReviewSegment{Text: new(text.String())})
	}
	return out
}

type passageEditRange struct {
	start, end int
	segments   []api.ReviewSegment
}

// passageDelta returns one enclosing replacement in editor coordinates. Chips
// are indivisible, and shared grapheme clusters are retained as context.
func passageDelta(before, after []api.ReviewSegment, threads []api.ReviewThreadReference) passageEditRange {
	atoms := func(segments []api.ReviewSegment) []api.ReviewSegment {
		out := make([]api.ReviewSegment, 0, passageDraftSize(segments))
		for _, segment := range segments {
			if segment.Text == nil {
				out = append(out, segment)
				continue
			}
			for cluster := graphemes.FromString(*segment.Text); cluster.Next(); {
				out = append(out, api.ReviewSegment{Text: new(cluster.Value())})
			}
		}
		return out
	}
	left, right := atoms(before), atoms(after)
	start, end, afterEnd := 0, len(left), len(right)
	for start < min(end, afterEnd) && passageSameSegment(left[start], right[start]) {
		start++
	}
	for end > start && afterEnd > start && passageSameSegment(left[end-1], right[afterEnd-1]) {
		end--
		afterEnd--
	}
	// The host binds a new reference only when the edit contains its complete
	// token. A common prefix or suffix can end inside a same-titled mention.
	if len(threads) != 0 {
		offset := 0
		for _, part := range after {
			if part.Text != nil {
				for _, ref := range threads {
					token := "](skid-context://v1/thread/" + ref.ContextID + ")"
					at := strings.Index(*part.Text, token)
					if at < 0 {
						continue
					}
					first := offset + passageSegmentSize(api.ReviewSegment{Text: new((*part.Text)[:at])})
					last := first + len(token)
					if start > first && start < last {
						start = first
					}
					if afterEnd > first && afterEnd < last {
						end += last - afterEnd
						afterEnd = last
					}
				}
			}
			offset += passageSegmentSize(part)
		}
	}
	return passageEditRange{start, end, passageJoin(right[start:afterEnd])}
}

func (p *passageView) conflictEditor(reason string) {
	p.local.Conflict = true
	p.sendAfterEdit = nil
	p.fail(reason)
}

func (p *passageView) canReapplyEditor() bool {
	return p.workCurrent && p.parkedEpoch == "" && p.local.Conflict && p.latest.Editor != nil
}

func (p *passageView) reapplyEditor() tea.Cmd {
	current := p.latest.Editor
	local := &p.local
	change := passageDelta(local.Base, local.Draft, nil)
	remote := passageDelta(local.Base, current.Segments, nil)
	switch {
	case remote.end <= change.start:
		shift := passageDraftSize(remote.segments) - (remote.end - remote.start)
		change.start, change.end = change.start+shift, change.end+shift
	case change.end <= remote.start:
	default:
		p.fail("same words changed elsewhere · your local draft is still here")
		return nil
	}
	left, _ := passageSplit(current.Segments, change.start)
	_, right := passageSplit(current.Segments, change.end)
	local.Base, local.ID, local.Revision = slices.Clone(current.Segments), current.ID, current.Revision
	local.MainThreads = slices.Concat(current.ThreadReferences, local.MainThreads)
	left = passageJoin(append(left, change.segments...))
	local.Caret = passageDraftSize(left)
	local.Draft = passageJoin(append(left, right...))
	local.Conflict = false
	local.Dirty = true
	p.persist()
	return p.flushEditor()
}

func (p *passageView) readLocal() {
	if p.stateDir == "" {
		p.localUnavailable = true
		return
	}
	dir := filepath.Join(p.stateDir, "passage-viewer", p.ref.Handle())
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		p.localUnavailable = true
		return
	}
	var candidates []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".json") {
			candidates = append(candidates, filepath.Join(dir, entry.Name()))
		}
	}
	// Opening the same conversation must find the recipient even when several
	// earlier readers left journals. A live recipient still holds its own lock.
	if len(candidates) > 1 {
		raw, _ := privatefile.ReadAll(filepath.Join(p.stateDir, "prompt-stash", "entries.json"))
		var entries []passageStashEntry
		if json.Unmarshal(raw, &entries) == nil {
			claimed := make(map[string]int, len(entries))
			for _, e := range entries {
				claimed[e.Restoring] = 1
			}
			slices.SortStableFunc(candidates, func(a, b string) int { return claimed[b] - claimed[a] })
		}
	}
	fresh := filepath.Join(dir, newUUID()+".json")
	candidates = append(candidates, fresh)
	waitForEditor, earlierDraft := false, false
	for _, candidate := range candidates {
		if candidate == fresh && waitForEditor {
			return
		}
		ctx, cancel := context.WithTimeout(p.ctx, 25*time.Millisecond)
		lock, err := privatefile.Lock(ctx, candidate+".lock")
		cancel()
		if err != nil {
			continue
		}
		data, err := privatefile.ReadAll(candidate)
		var saved passageEditorState
		if err == nil {
			err = json.Unmarshal(data, &saved)
		}
		if saved.Store != "" && (p.visit == nil || p.visit.Store != saved.Store || p.visit.Reference() != saved.VisitReference) {
			lock.Close()
			continue
		}
		if saved.Recipient != nil && !saved.Recipient.valid(p.ref) {
			lock.Close()
			continue
		}
		// Older journals were indexed by session alone. The worker's durable
		// editor id proves which conversation owns an established draft.
		if err == nil && saved.Store == "" && saved.Recipient == nil && (saved.ID != "" || len(saved.Draft)+len(saved.Note)+len(saved.MainAttachments)+len(saved.NoteAttachments) > 0) {
			if p.latest.Editor == nil {
				waitForEditor = true
			}
			if p.latest.Editor == nil || saved.ID == "" || saved.ID != p.latest.Editor.ID {
				earlierDraft = true
				lock.Close()
				continue
			}
		}
		p.journal = candidate
		prior := p.cancel
		p.cancel = func() {
			prior()
			_ = lock.Close()
		}
		if errors.Is(err, os.ErrNotExist) {
			if earlierDraft {
				p.fail("earlier draft kept on this device · its editor could not be verified")
			}
			return
		}
		if err != nil {
			p.fail("could not open local draft")
			p.localUnavailable = true
		} else {
			p.local = saved
			p.journalSaved = true
			// A retired selection has no current wire representation. Keep the
			// original journal available for disposition with its old client.
			var retired struct {
				Main     json.RawMessage              `json:"mainTasks"`
				Note     json.RawMessage              `json:"noteTasks"`
				Delivery map[string]json.RawMessage   `json:"delivery"`
				Queue    []map[string]json.RawMessage `json:"queuedAttachments"`
			}
			_ = json.Unmarshal(data, &retired)
			hasSelection := func(field json.RawMessage) bool {
				return len(field) != 0 && string(field) != "null" && string(field) != "[]"
			}
			if hasSelection(retired.Main) || hasSelection(retired.Note) || hasSelection(retired.Delivery["taskReferences"]) ||
				slices.ContainsFunc(retired.Queue, func(entry map[string]json.RawMessage) bool {
					return hasSelection(entry["taskReferences"])
				}) {
				p.fail("old reference draft preserved · check it with the previous client")
				p.local, p.localUnavailable = passageEditorState{}, true
			} else {
				p.pruneAttachmentCache()
			}
		}
		return
	}
	p.localUnavailable = true
}

func (p *passageView) persist() bool {
	if p.ctx != nil && p.ctx.Err() != nil {
		return false
	}
	if p.localUnavailable {
		p.fail("local draft is unavailable")
		return false
	}
	if p.visit != nil {
		p.local.Store, p.local.VisitReference = p.visit.Store, p.visit.Reference()
	}
	data, err := json.Marshal(p.local)
	if err == nil {
		err = privatefile.WriteFile(p.journal, data)
	}
	p.journalSaved = err == nil
	if err != nil {
		p.fail("could not save local draft")
		return false
	}
	return true
}

func (p *passageView) observeEditor(editor *api.ReviewEditor) {
	if editor == nil || p.local.Edit != nil || p.local.Delivery != nil {
		return
	}
	if receipt := p.local.StashReceipt; receipt != nil && len(p.local.MainAttachments) > 0 && editor.Revision > receipt.AppliedRevision {
		p.fail("draft changed elsewhere · review the restored files before sending")
	}
	p.observeRestoredFiles(editor)
	if recalled := editor.RecalledInput; recalled != nil && recalled.FreshContext && recalled.ActionID != "" &&
		slices.Contains(p.latest.Capabilities, api.ReviewFreshContextCapability) {
		p.armFresh(recalled.ActionID)
	}
	if p.local.WaitRevision != 0 {
		if editor.Revision <= p.local.WaitRevision {
			return
		}
		p.local.WaitRevision, p.local.WaitUnknown = 0, false
		p.local.ID, p.local.Revision = editor.ID, editor.Revision
		p.local.Base = slices.Clone(editor.Segments)
		p.local.MainThreads = slices.Clone(editor.ThreadReferences)
		p.local.Caret = passageDraftSize(editor.Segments) + p.local.FollowCaret
		p.local.Draft = passageJoin(append(slices.Clone(editor.Segments), p.local.FollowUp...))
		p.local.Dirty = len(p.local.FollowUp) != 0
		p.local.FollowUp, p.local.FollowCaret = nil, 0
		p.persist()
		return
	}
	if p.local.Dirty {
		// The reader can save keystrokes before it has an editor revision.
		// Only an empty, unoccupied first editor can supply their base.
		unbound := p.local.ID == "" && p.local.Revision == 0 && len(p.local.Base) == 0
		if unbound && (!p.workCurrent || !p.candidatePage()) {
			return
		}
		if unbound && !p.local.Conflict &&
			api.ValidUUID(editor.ID) && editor.Revision > 0 && len(editor.Segments)+len(editor.ThreadReferences)+len(editor.RestoredFiles) == 0 &&
			editor.Pending == "" && !editor.PendingClaimed && editor.UnknownAction == "" && editor.RecalledInput == nil {
			p.local.ID, p.local.Revision = editor.ID, editor.Revision
		} else if editor.ID != p.local.ID || editor.Revision != p.local.Revision {
			p.conflictEditor("draft changed elsewhere · use /restore-edit to reapply your edit")
		}
		return
	}
	p.local.ID, p.local.Revision = editor.ID, editor.Revision
	p.local.Draft = slices.Clone(editor.Segments)
	p.local.MainThreads = slices.Clone(editor.ThreadReferences)
	p.local.Base = slices.Clone(editor.Segments)
	p.local.Caret = min(p.local.Caret, passageDraftSize(editor.Segments))
}

func (p *passageView) editorText() (*[]api.ReviewSegment, *int) {
	if p.child != nil {
		return &p.child.Segments, &p.child.Caret
	}
	if p.note {
		return &p.local.Note, &p.local.NoteCaret
	}
	if editor := p.latest.Editor; editor != nil && editor.PendingClaimed ||
		p.local.Delivery != nil && p.local.Delivery.Scope == "main" || p.local.WaitRevision != 0 {
		return &p.local.FollowUp, &p.local.FollowCaret
	}
	if h := p.historyCycle; h != nil && h.draft != nil {
		return &h.draft, &h.caret
	}
	return &p.local.Draft, &p.local.Caret
}

func (p *passageView) canOpenNote() bool {
	return p.child == nil && p.journal != "" && !p.localUnavailable &&
		(p.local.Recipient != nil || p.latest.Conversation != nil || p.local.ID != "" || len(p.local.Note) > 0 || len(p.local.NoteAttachments) > 0)
}

func (p *passageView) changeEditor(start, end int, insert []api.ReviewSegment) tea.Cmd {
	cmd, _ := p.replaceEditor(start, end, insert)
	return cmd
}

func (p *passageView) replaceEditor(start, end int, insert []api.ReviewSegment) (tea.Cmd, bool) {
	if p.child != nil && p.child.busy() {
		return nil, false
	}
	current, caret := p.editorText()
	left, _ := passageSplit(*current, start)
	_, right := passageSplit(*current, end)
	left = passageJoin(append(left, insert...))
	next := passageJoin(append(slices.Clone(left), right...))
	if p.child == nil && len(insert) != 0 {
		if problem := composerProblem(next); problem != "" {
			p.fail(problem)
			return nil, false
		}
	}
	if h := p.historyCycle; h != nil && current == &h.draft {
		if !p.adoptPromptHistory(next, passageDraftSize(left)) {
			return nil, false
		}
		p.selection = nil
		return p.flushEditor(), true
	}
	saved, oldCaret, oldDirty := *current, *caret, p.local.Dirty
	*caret = passageDraftSize(left)
	*current = next
	child := p.child
	var manifest *api.ReviewContextManifest
	if child != nil {
		manifest, child.Manifest = child.Manifest, nil
	} else if !p.note && current == &p.local.Draft {
		p.local.Dirty = true
		if p.sendAfterEdit != nil {
			p.sendAfterEdit = nil
			p.fail("draft changed before sending · send again")
		}
	}
	if !p.persist() {
		*current, *caret, p.local.Dirty = saved, oldCaret, oldDirty
		if child != nil {
			child.Manifest = manifest
		}
		return nil, false
	}
	p.selection = nil
	if child != nil || p.note || current == &p.local.FollowUp {
		return nil, true
	}
	p.editGeneration++
	generation := p.editGeneration
	return tea.Tick(140*time.Millisecond, func(time.Time) tea.Msg { return passageFlush{p, generation} }), true
}

func (p *passageView) insertText(text string) tea.Cmd { cmd, _ := p.tryInsertText(text); return cmd }

func (p *passageView) tryInsertText(text string) (tea.Cmd, bool) {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	if text == "" {
		return nil, false
	}
	start, end := p.editorRange()
	return p.replaceEditor(start, end, []api.ReviewSegment{{Text: &text}})
}

func (p *passageView) newLocalEdit(requireIdle bool) *passageLocalEdit {
	local, page := &p.local, p.latest
	threads := matchingThreadReferences(local.Draft, local.MainThreads)
	added := slices.DeleteFunc(slices.Clone(threads), func(ref api.ReviewThreadReference) bool {
		return slices.Contains(page.Editor.ThreadReferences, ref)
	})
	change := passageDelta(local.Base, local.Draft, added)
	edit := &passageLocalEdit{unsent: true, ID: newUUID(), Draft: slices.Clone(local.Draft), Threads: threads, Request: api.ReviewEditorEdit{
		Target: *page.Target, Epoch: page.Epoch, Editor: local.ID,
		RequireIdle: requireIdle, ExpectedRevision: local.Revision, Start: change.start, End: change.end, Caret: local.Caret,
		Segments: change.segments, ThreadReferences: matchingThreadReferences(change.segments, local.MainThreads),
	}}
	if edit.Request.Segments == nil {
		edit.Request.Segments = []api.ReviewSegment{}
	}
	return edit
}

func (p *passageView) editorTransferPending() bool {
	return p.local.Edit != nil && p.local.Edit.Request.RequireIdle
}

func (p *passageView) flushEditor() tea.Cmd {
	if !p.legacyActionsAllowed() {
		return nil
	}
	if p.local.StashReceipt != nil && !p.completeStashReceipt() {
		return nil
	}
	local, page := &p.local, p.latest
	if !p.candidatePage() || p.editing || !local.Dirty || local.Conflict || local.Delivery != nil || page.Editor == nil ||
		page.Target == nil || page.Epoch == "" {
		return nil
	}
	first := local.Edit == nil || local.Edit.unsent
	observing := !first
	if page.Editor.Pending != "" && !observing {
		return nil
	}
	if local.Edit == nil {
		if problem := composerProblem(local.Draft); problem != "" {
			p.fail(problem)
			return nil
		}
		if page.Editor.ID != local.ID || page.Editor.Revision != local.Revision {
			p.conflictEditor("draft changed elsewhere · use /restore-edit to reapply your edit")
			return nil
		}
		local.Edit = p.newLocalEdit(false)
		if !p.persist() {
			local.Edit = nil
			return nil
		}
	}
	edit := local.Edit
	original := edit.Request.Target
	target := *page.Target
	if original.Thread != target.Thread || original.Account != target.Account ||
		original.Foreground.Provider != target.Foreground.Provider || original.Session != target.Session {
		if edit.StashID != "" {
			p.fail("reopen the original conversation to check the stash restore")
			return nil
		}
		if edit.Request.RequireIdle {
			p.stopStashEdit(edit, *page.Editor)
			return nil
		}
		p.conflictEditor("conversation changed · draft saved here")
		p.persist()
		return nil
	}
	// The route can change on restart. The action id, expected editor,
	// original epoch and range are the worker's replay fingerprint.
	routed := edit.Request
	routed.Target = target
	routed.SessionProtocol = api.ManagedSessionProtocol
	edit.unsent = false
	p.editing = true
	return func() tea.Msg {
		if edit.StashID != "" {
			store, err := p.openStash()
			if err != nil {
				return passageEditResponse{p, edit, api.ReviewEditorResult{}, err, false}
			}
			owned := store.claimed(edit.StashID, edit.ID, p.journal) >= 0
			store.lock.Close()
			if !owned {
				return passageEditResponse{p, edit, api.ReviewEditorResult{State: "taken"}, nil, false}
			}
		}
		if observing {
			result, err := p.client.ObserveManagedEdit(p.ctx, edit.ID, routed)
			if edit.StashID != "" && err == nil && result.State == "conflict" {
				err = errors.New("original stash receipt does not match")
			}
			return passageEditResponse{p, edit, result, err, false}
		}
		if routed.Attach != nil {
			if _, err := p.uploadAttachments(target, routed.Epoch, routed.Attach.Upload, edit.Files, false); err != nil {
				return passageEditResponse{p, edit, api.ReviewEditorResult{State: "unsubmitted"}, err, first}
			}
		}
		result, err := p.client.EditManaged(p.ctx, edit.ID, routed)
		return passageEditResponse{p, edit, result, err, first}
	}
}

// An edit can lose its writer while the admitted close is awaiting proof.
// Its journal still owns the draft and the original edit request.
func (p *passageView) closingWriter(epoch string) bool {
	if !p.visible() || p.live == nil || p.latest.Epoch != epoch {
		return false
	}
	binding, ok := p.live.Binding.(api.ManagedBinding)
	if !ok || binding.Epoch != epoch {
		return false
	}
	if d := p.browser.closing; d != nil && d.lifecycle.target == *p.live {
		return true
	}
	return slices.ContainsFunc(p.browser.unresolvedCloses, func(issue unresolvedClose) bool {
		w := issue.dialog.lifecycle
		return w.closing && w.target == *p.live
	})
}

func (p *passageView) settleEdit(msg passageEditResponse) tea.Cmd {
	if msg.view != p || p.local.Edit != msg.edit {
		return nil
	}
	p.editing = false
	fileEdit := msg.edit.Request.Attach != nil || msg.edit.Request.RemoveAttachment != nil
	if msg.err != nil {
		var failure *fleetclient.Failure
		if msg.edit.Request.ClearAttachments && msg.first && errors.As(msg.err, &failure) && failure.Dispatch == "not_sent" {
			p.stopStashEdit(msg.edit, api.ReviewEditor{})
			return nil
		}
		if fileEdit && msg.first && (msg.result.State == "unsubmitted" ||
			errors.As(msg.err, &failure) && failure.Dispatch == "not_sent") {
			if msg.edit.StashID != "" {
				p.stopStashEdit(msg.edit, api.ReviewEditor{})
				return nil
			}
			p.local.Edit = nil
			p.local.MainAttachments = append(p.local.MainAttachments, msg.edit.Files...)
			p.sendAfterEdit = nil
			p.fail("draft files kept on this device · " + reviewError(msg.err))
			p.persist()
			return nil
		}
		if errors.As(msg.err, &failure) && failure.Code == "RequestTooLarge" && failure.Dispatch == "not_sent" {
			if !msg.first {
				p.fail("earlier edit outcome unconfirmed · checking the original request")
				return nil
			}
			if msg.edit.StashID != "" {
				p.stopStashEdit(msg.edit, api.ReviewEditor{})
				return nil
			}
			p.local.Edit, p.sendAfterEdit = nil, nil
			p.fail("draft saved here · this connection refused the message size")
			p.persist()
			return nil
		}
		if msg.edit.StashID != "" {
			p.fail("stash restore awaiting its original editor receipt · reopen the receiving conversation")
		} else if !p.closingWriter(msg.edit.Request.Epoch) {
			p.fail("draft saved here · waiting for the session")
		}
		return nil
	}
	result := msg.result
	if !msg.first && result.State == "absent" && result.Editor.ID == msg.edit.Request.Editor &&
		result.Editor.Revision == msg.edit.Request.ExpectedRevision && p.latest.Epoch == msg.edit.Request.Epoch {
		// The original request can still arrive while its compare-and-swap
		// precondition holds. Another writer's edit will fence it.
		p.fail("no editor receipt yet · edit this draft in a second reader to settle it")
		return nil
	}
	// The receipt settles this edit. Only the newest exact observation
	// owns custody, which can change at the same draft revision.
	editor := &result.Editor
	epoch := msg.edit.Request.Epoch
	current := p.latest.Target != nil && *p.latest.Target == msg.edit.Request.Target && p.latest.Epoch == epoch &&
		editor.Observation.Epoch == epoch && editor.Observation.Sequence != 0
	if latest := p.latest.Editor; current && editorObservedAfter(latest, editor, epoch) {
		editor = latest
	}
	if msg.edit.StashID != "" && (result.State == "applied" || result.State == "same") {
		if result.AppliedRevision <= 0 {
			p.fail("stash receipt has no applied revision · source kept")
			return nil
		}
		old := p.local
		p.local.StashReceipt = &passageStashReceipt{StashID: msg.edit.StashID, EditID: msg.edit.ID, AppliedRevision: result.AppliedRevision}
		p.local.Edit, p.local.Dirty, p.local.Conflict = nil, false, false
		p.sendAfterEdit = nil
		if current {
			p.latest.Editor, p.latest.EditorRevision = editor, editor.Revision
			p.observeEditor(editor)
		}
		if !p.persist() {
			p.local = old
			return nil
		}
		p.completeStashReceipt()
		p.pruneAttachmentCache()
		return nil
	}
	if msg.edit.Request.RequireIdle {
		accepted := (result.State == "applied" || result.State == "same") &&
			(result.AppliedRevision == 0 || result.AppliedRevision == result.Editor.Revision) &&
			slices.Equal(result.Editor.ThreadReferences, msg.edit.Threads) &&
			slices.EqualFunc(result.Editor.Segments, msg.edit.Draft, passageSameSegment)
		if !accepted {
			if !current {
				editor = &api.ReviewEditor{}
			}
			p.stopStashEdit(msg.edit, *editor)
			return nil
		}
	}
	switch result.State {
	case "applied", "same":
		if (result.AppliedRevision == 0 || result.AppliedRevision == editor.Revision) &&
			!slices.Equal(editor.ThreadReferences, msg.edit.Threads) {
			p.conflictEditor("thread references did not match the saved draft · review the local draft")
			break
		}
		p.local.Dirty = !slices.EqualFunc(p.local.Draft, msg.edit.Draft, passageSameSegment)
		p.local.ID, p.local.Revision = editor.ID, editor.Revision
		p.local.Base = slices.Clone(editor.Segments)

		if !p.local.Dirty {
			p.local.Draft = slices.Clone(editor.Segments)
			p.local.MainThreads = slices.Clone(editor.ThreadReferences)
		} else if editor.ID != result.Editor.ID || editor.Observation.Epoch != result.Editor.Observation.Epoch ||
			result.AppliedRevision != 0 && editor.Revision != result.AppliedRevision {
			p.local.Base = msg.edit.Draft
			p.conflictEditor("draft changed elsewhere · use /restore-edit to reapply your edit")
		}
	case "pending":
		if !fileEdit {
			return nil
		}
		p.fail("send in progress · draft file change stopped")
	case "conflict", "absent":
		p.conflictEditor("draft changed elsewhere · use /restore-edit to reapply your edit")
	default:
		p.conflictEditor("draft edit refused · words saved here")
	}
	if fileEdit && result.State != "applied" && result.State != "same" {
		p.local.MainAttachments = append(p.local.MainAttachments, msg.edit.Files...)
	}
	if current {
		p.latest.Editor, p.latest.EditorRevision = editor, editor.Revision
	}
	p.local.Edit = nil
	if !p.persist() || p.local.Conflict {
		p.sendAfterEdit = nil
		return nil
	}
	if fileEdit {
		p.observeRestoredFiles(editor)
		p.pruneAttachmentCache()
	}
	if p.local.Dirty {
		return p.flushEditor()
	}
	if intent := p.sendAfterEdit; intent != nil {
		p.sendAfterEdit = nil
		contract, ready := p.composerContract().(contractReady)
		if !ready || !contract.stillDelivers(intent.mode, intent.compact) ||
			p.latest.Target == nil || *p.latest.Target != intent.target || p.latest.Epoch != intent.epoch ||
			p.latest.CurrentRoot != intent.root || p.note || p.freshArm() != intent.arm ||
			!slices.EqualFunc(p.local.Draft, intent.draft, passageSameSegment) {
			p.fail("conversation or draft changed before sending · send again")
			return nil
		}
		p.browser.status.begin()
		return p.dispatchComposer(contract, contract.keyEffect(intent.mode), intent.mode)
	}
	return nil
}

func passageSameSegment(a, b api.ReviewSegment) bool {
	if a.Text != nil && b.Text != nil {
		return *a.Text == *b.Text
	}
	if a.PullRequest != nil && b.PullRequest != nil {
		return reflect.DeepEqual(a.PullRequest, b.PullRequest)
	}
	if a.ReviewComment != nil && b.ReviewComment != nil {
		return reflect.DeepEqual(a.ReviewComment, b.ReviewComment) // a chip holds its read by pointer
	}
	return a.Citation != nil && b.Citation != nil && a.Citation.ID == b.Citation.ID
}

func (p *passageView) candidatePage() bool {
	return p.parkedEpoch == "" && slices.Contains(p.latest.Capabilities, api.ManagedSessionProtocol)
}

func modeUnavailableLabel(reason string) string {
	switch reason {
	case "send_unverified":
		return "sending is unverified"
	case "steer_unverified":
		return "steering is unverified"
	case "queue_unverified":
		return "queueing is unverified"
	case "previous_queue_unconfirmed":
		return "previous queue outcome is unknown"
	case "session_unavailable":
		return "session is unavailable"
	case "claude_goal_pause_unavailable":
		return "claude goals cannot pause or resume · use /goal clear"
	case "goal_control_unavailable":
		return "this session has no available goal control for that request"
	case "compaction_instructions_unsupported":
		return "codex accepts /compact without instructions"
	case "compaction_history_unavailable":
		return "conversation history unavailable · reconnect to compact"
	case "queue_quote_changed":
		return "recall this message to edit its code quotes"
	case "queue_command_changed":
		return "recall this message to change it into a different command"
	case "start_a_conversation_before_compacting":
		return "send a message before compacting"
	case "compaction_unavailable":
		return "this agent cannot compact this conversation"
	case "compaction_in_progress":
		return "compacting · queue a message for the next turn"
	case "wait_for_current_turn":
		return "wait for the current turn"
	case "dialog":
		return "agent needs an answer"
	case "busy":
		return "agent is busy"
	default:
		return reason
	}
}

func (p *passageView) submit(key composerKey) tea.Cmd {
	contract := p.composerContract()
	if _, child := contract.(contractChild); child {
		if key == composerEnter {
			p.browser.status.begin()
			return p.submitChild()
		}
		return nil
	}
	if p.fitAddress(contract, true, p.width).keys&key == 0 {
		return nil
	}
	switch c := contract.(type) {
	case contractEmpty:
		cmd, _ := p.takePrompt(false)
		return cmd
	case contractReady:
		mode := "direct"
		if key == composerTab {
			mode = "queue"
		}
		p.browser.status.begin()
		return p.dispatchComposer(c, c.keyEffect(mode), mode)
	}
	return nil
}

func (p *passageView) dispatchComposer(c contractReady, chosen effect, mode string) tea.Cmd {
	if chosen == effectCheckDelivery {
		return p.inspectDelivery()
	}
	if h := p.historyCycle; h != nil && h.draft != nil && !p.adoptPromptHistory(h.draft, h.caret) {
		return nil
	}
	words, _ := p.editorText()
	switch chosen {
	case effectOpenAside:
		return p.submitSideChat(*words, c.arg)
	case effectClearNext:
		return p.clearForNextMessage(*words)
	case effectOpenUsage:
		return p.openUsage()
	case effectOpenFeedback:
		source := &passageFeedbackDraft{Text: p.plainComposerText(), Note: p.note}
		if !p.note && p.latest.Editor != nil {
			source.Revision = p.latest.Editor.Revision
		}
		return p.openFeedback(*c.offer, c.arg, source)
	}
	typedGoal, typedCompact := c.command == commandGoal, c.command == commandCompact
	arm := p.freshArm()
	compact := c.compactionFor(mode)
	if !p.note && (p.local.Dirty || p.local.Edit != nil) {
		p.sendAfterEdit = &passageSendIntent{mode: mode, epoch: p.latest.Epoch,
			target: *p.latest.Target, root: p.latest.CurrentRoot, draft: slices.Clone(p.local.Draft), arm: arm, compact: compact}
		return p.flushEditor()
	}
	target := *p.latest.Target
	req := &api.ReviewDeliveryRequest{SessionProtocol: api.ManagedSessionProtocol, Target: target, Session: &target.Session, Scope: "main",
		Interactive:       target.Foreground.Provider == "Antigravity",
		CompactBeforeSend: compact, CompactCommand: typedCompact, GoalCommand: typedGoal,
		Epoch: p.latest.Epoch, EditorRevision: p.local.Revision, Mode: mode, ObservedRoot: p.latest.CurrentRoot, ThreadReferences: c.threads, FreshContext: c.fresh}
	p.deliveryArm = arm
	if p.note {
		req.Scope, req.EditorRevision = "note", 0
		req.Segments = slices.Clone(p.local.Note)
	} else if p.latest.Editor != nil && p.latest.Editor.Revision == p.local.Revision {
		req.ThreadReferences = slices.Clone(p.latest.Editor.ThreadReferences)
	}
	id := newUUID()
	if files := *p.composerAttachments(p.note); len(files) != 0 {
		for _, file := range files {
			req.Attachments = append(req.Attachments, file.Descriptor)
		}
		return p.stageAttachments(id, req, slices.Clone(files))
	}
	return p.sendDelivery(id, req, p.browser.status.operation)
}

func (p *passageView) sendDelivery(id string, req *api.ReviewDeliveryRequest, operation statusOperation) tea.Cmd {
	req.Composer = true
	p.local.DeliveryID, p.local.Delivery = id, req
	if !p.persist() {
		p.local.CommandID, p.local.DeliveryID, p.local.Delivery = "", "", nil
		return nil
	}
	send := p.callDelivery(http.MethodPut, id, req, operation)
	return tea.Batch(send, p.tick())
}

func (p *passageView) inspectDelivery() tea.Cmd {
	if p.local.Delivery == nil || p.sending {
		return nil
	}
	return p.callDelivery(http.MethodGet, p.local.DeliveryID, nil, p.browser.status.operation)
}

func (p *passageView) callDelivery(method, action string, request any, operation statusOperation) tea.Cmd {
	p.sending = true
	p.deliveryOperation = operation
	path := "/v1/reviews/" + p.ref.Handle() + "/deliveries/" + action
	return func() tea.Msg {
		var result api.ReviewDelivery
		err := p.client.Review(p.ctx, p.ref.Machine, method, path, request, &result)
		return passageSendResponse{operation, p, action, method, result, err}
	}
}

func (p *passageView) settleDelivery(msg passageSendResponse) {
	if msg.view != p || p.local.DeliveryID != msg.action {
		return
	}
	p.sending = false
	delivery := p.local.Delivery
	command := p.local.CommandID == msg.action
	resolve := command && explicitResolve(delivery.Segments)
	if msg.err != nil || msg.delivery.Receipt == nil {
		var failure *fleetclient.Failure
		if msg.method == http.MethodPut && errors.As(msg.err, &failure) && failure.Dispatch == "not_sent" {
			p.fail(reviewError(msg.err))
			if command && !resolve && !p.keepRejectedCommand(msg.action, delivery.Segments) {
				return
			}
			p.local.CommandID, p.local.DeliveryID, p.local.Delivery = "", "", nil
			p.persist()
		} else {
			p.fail("delivery unknown · inspect " + p.name)
		}
		return
	}
	receipt := msg.delivery.Receipt
	if msg.delivery.Input.ExpectedWorkspace != delivery.ExpectedWorkspace || msg.delivery.Input.GoalCommand != delivery.GoalCommand ||
		receipt.State == "applied" && (!delivery.GoalCommand || receipt.NativeID == "") ||
		delivery.GoalCommand && (receipt.State == "accepted" || receipt.State == "steered") ||
		msg.delivery.Input.CompactCommand != delivery.CompactCommand || msg.delivery.Input.CompactBeforeSend != delivery.CompactBeforeSend || msg.delivery.Input.FreshContext != delivery.FreshContext ||
		(delivery.FreshContext || delivery.CompactBeforeSend != "" || msg.delivery.Input.CompactCommand) && receipt.State == "steered" {
		p.fail("delivery context changed · inspect " + p.name)
		return
	}
	if msg.delivery.ID != msg.action || receipt.ActionID != msg.action || receipt.Digest == "" ||
		receipt.Digest != msg.delivery.Digest || receipt.Target != delivery.Target ||
		delivery.SessionProtocol == api.ManagedSessionProtocol && receipt.Epoch != delivery.Epoch {
		p.fail("delivery receipt identity changed · inspect " + p.name)
		return
	}
	if input := msg.delivery.Input; (len(delivery.ThreadReferences) != 0 || len(input.ThreadReferences) != 0 ||
		len(delivery.Attachments) != 0 || delivery.Scope == "note" && receipt.State == "queued") &&
		(input.Target != delivery.Target || input.Epoch != delivery.Epoch ||
			input.Scope != delivery.Scope || input.Mode != delivery.Mode ||
			!slices.Equal(input.Attachments, delivery.Attachments) ||
			!slices.Equal(input.ThreadReferences, delivery.ThreadReferences) ||
			receipt.State == "queued" && delivery.Mode != "queue" && !delivery.FreshContext && !input.CompactCommand && !input.GoalCommand) {
		p.fail("delivery input changed · inspect " + p.name)
		return
	}
	before, wasNote := p.local, p.note
	var released []passageAttachment
	switch receipt.State {
	case "accepted", "steered", "queued", "applied":
		files := p.composerAttachments(delivery.Scope == "note")
		if receipt.State == "queued" && !command {
			p.local.QueuedAttachments = append(slices.Clone(p.local.QueuedAttachments), passageQueuedAttachments{
				Action: msg.action, Digest: receipt.Digest, Target: delivery.Target, Epoch: delivery.Epoch,
				Scope: delivery.Scope, Files: *files, ThreadReferences: delivery.ThreadReferences, FreshContext: delivery.FreshContext,
			})
		} else if len(delivery.Attachments) != 0 {
			released = *files
		}
		if len(delivery.Attachments) != 0 {
			*files = nil
		}
		if !command && delivery.Scope == "note" && slices.EqualFunc(p.local.Note, delivery.Segments, passageSameSegment) {
			p.local.Note, p.local.NoteThreads, p.local.NoteCaret, p.note = nil, nil, 0, false
		}
		if p.local.Delivery.Scope == "main" {
			p.local.WaitRevision = p.local.Delivery.EditorRevision
		}
		if resolve {
			p.receipt("asked the agent to resolve conflicts")
		} else if receipt.State == "applied" {
			p.receipt(cmp.Or(receipt.Reason, "goal command applied"))
		} else if receipt.State != "queued" && receipt.Reason != "next_turn" && receipt.AcceptedItem == "" {
			p.fail("sent · citation link pending")
		}
	case "refused", "failed", "interrupted", "invalid", "conflict":
		if receipt.State != "interrupted" || receipt.Reason != "queue_removed" {
			p.fail("delivery " + receipt.State)
			if receipt.State == "invalid" {
				p.fail("invalid request")
			}
			if receipt.Reason != "" {
				p.appendResult(" · " + modeUnavailableLabel(receipt.Reason))
			}
		}
		if command && !resolve && !p.keepRejectedCommand(msg.action, delivery.Segments) {
			return
		}
		if len(p.local.FollowUp) > 0 {
			p.appendResult(" · use /restore-words to add your new words")
		}
	case "unknown":
		if command {
			p.fail("command outcome unknown · choose check delivery")
			return
		}
		notice := p.unknownDeliveryLabel()
		if delivery.Scope == "main" {
			notice += " · shift+tab to resolve"
		}
		p.fail(notice)
		if receipt.Reason == "previous_goal_cleared_new_goal_unconfirmed" {
			p.fail("previous goal cleared · new goal unconfirmed · inspect " + p.name)
		}
		if p.local.Delivery.Scope == "main" {
			p.local.WaitRevision, p.local.WaitUnknown = p.local.Delivery.EditorRevision, true
		}
	case "claimed":
		p.fail("delivery pending")
		return
	default:
		return
	}
	p.local.CommandID, p.local.DeliveryID, p.local.Delivery = "", "", nil
	if !p.persist() {
		p.local, p.note = before, wasNote
		return
	}
	if delivery.FreshContext && (receipt.State == "queued" || receipt.State == "accepted") {
		p.disarmFresh(p.deliveryArm)
	}
	for _, file := range released {
		p.releaseAttachment(file)
	}
}

func (p *passageView) editKey(key tea.KeyPressMsg) tea.Cmd {
	segments, caret := p.editorText()
	size := passageDraftSize(*segments)
	start, end := p.editorRange()
	switch key.String() {
	case "ctrl+v":
		p.plainPaste = true
		p.receipt("next paste stays inline")
		return nil
	case "shift+left", "shift+right", "shift+home", "shift+end":
		if p.selection == nil {
			p.selection = &composerSelection{owner: segments, segments: *segments, anchor: *caret}
		}
		switch key.String() {
		case "shift+left":
			*caret = max(0, *caret-1)
		case "shift+right":
			*caret = min(size, *caret+1)
		case "shift+home":
			*caret = 0
		case "shift+end":
			*caret = size
		}
		p.selection.head = *caret
		return nil
	case "left":
		p.selection = nil
		*caret = max(0, *caret-1)
		if start != end {
			*caret = start
		}
	case "right":
		p.selection = nil
		*caret = min(size, *caret+1)
		if start != end {
			*caret = end
		}
	case "home":
		p.selection = nil
		*caret = 0
	case "end":
		p.selection = nil
		*caret = size
	case "backspace":
		if start != end {
			return p.changeEditor(start, end, nil)
		}
		if *caret > 0 {
			return p.changeEditor(*caret-1, *caret, nil)
		}
	case "delete":
		if start != end {
			return p.changeEditor(start, end, nil)
		}
		if *caret < size {
			return p.changeEditor(*caret, *caret+1, nil)
		}
	case "shift+enter":
		return p.insertText("\n")
	case "enter":
		return p.submit(composerEnter)
	case "tab":
		return p.submit(composerTab)
	case "up", "down":
		if p.child == nil && !p.note {
			if key.String() == "up" {
				return p.movePrompt(-1)
			}
			return p.movePrompt(1)
		}
	case "ctrl+r":
		return p.openInputHistory()
	default:
		if text := key.Text; text != "" && !strings.ContainsRune(text, 0) {
			if text == "/" && !p.note && p.child == nil && size == 0 && len(p.local.MainThreads) == 0 {
				return p.openCommands()
			}
			if text == "#" && p.canPickPull() && start == end && pullTriggerStart(*segments, start) {
				cmd := p.insertText(text)
				return tea.Batch(cmd, p.openPullPicker(true, ""))
			}
			return p.insertText(text)
		}
	}
	return nil
}

func (p *passageView) unknownDeliveryLabel() string {
	provider := "the provider"
	if c := p.latest.Conversation; c != nil && c.Provider != "" {
		provider = strings.ToLower(c.Provider)
	}
	return "last send · may have reached " + provider
}

func (p *passageView) stashUnknownDelivery() tea.Cmd {
	editor, local := p.latest.Editor, &p.local
	notice := "new draft"
	if len(local.Draft) != 0 {
		stashID := editor.ID + ":" + strconv.FormatInt(local.WaitRevision, 10)
		if !p.keepDraft(stashID, local.Draft, local.MainThreads, nil) {
			return nil
		}
		notice = "sent words kept in prompt stash · new draft"
	}
	prior := *local
	local.WaitUnknown, local.WaitRevision = false, 0
	local.Base, local.Revision = slices.Clone(editor.Segments), editor.Revision
	local.MainThreads = matchingThreadReferences(local.FollowUp, local.MainThreads)
	local.Draft, local.Caret = local.FollowUp, local.FollowCaret
	local.FollowUp, local.FollowCaret = nil, 0
	local.Dirty = true
	if !p.persist() {
		*local = prior
		return nil
	}
	p.receipt(notice)
	return p.flushEditor()
}

func (p *passageView) restoreFollowUp() tea.Cmd {
	segments, _ := p.editorText()
	size := passageDraftSize(*segments)
	if len(p.local.FollowUp) > 0 && p.local.WaitRevision == 0 && p.local.Delivery == nil {
		tail, caret := p.local.FollowUp, p.local.FollowCaret
		expected := passageJoin(slices.Concat(*segments, tail))
		p.local.FollowUp, p.local.FollowCaret = nil, 0
		cmd := p.changeEditor(size, size, tail)
		if !slices.EqualFunc(*segments, expected, passageSameSegment) {
			p.local.FollowUp, p.local.FollowCaret = tail, caret
		}
		return cmd
	}
	return nil
}

func (p *passageView) openFeedback(offer api.ReviewAvailableAction, reason string, source *passageFeedbackDraft) tea.Cmd {
	cmd := p.openOfferedAction(offer)
	if p.work != nil && p.work.confirm != nil && p.work.confirm.offer.Operation == offer.Operation && p.work.confirm.offer.Target == offer.Target {
		p.work.confirm.feedback = source
		p.work.confirm.form = passageActionForm{values: map[string]string{"reason": reason}, caret: len(reason)}
	}
	return cmd
}

// Palette text owns no editor revision. Send just its explicit command through the
// same standalone input scope used by quick messages, retaining both drafts.
func (p *passageView) typedCommand(name, arg string) tea.Cmd {
	if p.latest.Target == nil || !p.workScope(*p.latest.Target, p.latest.Epoch) {
		p.fail("command target unavailable")
		return nil
	}
	if name == "clear" {
		if problem := p.clearProblem(); problem != "" {
			p.fail(problem)
			return nil
		}
		return p.clearForNextMessage(nil)
	}
	if p.sending || p.local.Delivery != nil {
		p.fail("delivery pending · choose check delivery")
		return nil
	}
	text := "/" + name
	if arg != "" {
		text += " " + arg
	}
	compact := name == "compact"
	if compact && !slices.Contains(p.latest.Modes, "queue") {
		p.fail(cmp.Or(modeUnavailableLabel(p.latest.UnavailableModes["queue"]), "compaction unavailable"))
		return nil
	}
	return p.sendExplicit(text, api.ReviewDeliveryRequest{CompactCommand: compact, GoalCommand: name == "goal"}, p.browser.status.operation)
}

const resolveCheckoutMessage = "resolve the merge conflicts in this checkout."

// Other explicit deliveries are user-authored slash commands.
func explicitResolve(segments []api.ReviewSegment) bool {
	return len(segments) == 1 && segments[0].Text != nil && *segments[0].Text == resolveCheckoutMessage
}

func (p *passageView) resolveCheckoutConflicts(operation statusOperation, workspace string) tea.Cmd {
	if !p.visible() || p.latest.Target == nil || !p.workScope(*p.latest.Target, p.latest.Epoch) || !p.candidatePage() ||
		workspace == "" || p.latest.WorkspaceCWD != workspace {
		p.fail("message controls unavailable")
		return nil
	}
	if p.sending || p.local.Delivery != nil || p.sendAfterEdit != nil {
		p.fail("delivery pending · choose check delivery")
		return nil
	}
	if !slices.Contains(p.latest.Modes, "direct") {
		p.fail(cmp.Or(modeUnavailableLabel(p.latest.UnavailableModes["direct"]), "this session cannot send directly"))
		return nil
	}
	return p.sendExplicit(resolveCheckoutMessage,
		api.ReviewDeliveryRequest{ExpectedWorkspace: workspace, Interactive: p.latest.Target.Foreground.Provider == "Antigravity"}, operation)
}

// A command has its own literal input and owns neither composer.
func (p *passageView) sendExplicit(text string, request api.ReviewDeliveryRequest, operation statusOperation) tea.Cmd {
	target := *p.latest.Target
	request.SessionProtocol, request.Target, request.Session = api.ManagedSessionProtocol, target, &target.Session
	request.Scope, request.Mode = "note", "direct"
	request.ObservedRoot, request.Epoch = p.latest.CurrentRoot, p.latest.Epoch
	request.Segments = []api.ReviewSegment{{Text: &text}}
	id := newUUID()
	p.local.CommandID = id
	return p.sendDelivery(id, &request, operation)
}
