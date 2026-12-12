package sessionui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
	"github.com/charmbracelet/x/ansi"
)

const promptStashLimit = 100

type passageStashOrigin struct {
	Environment  string                 `json:"environment"`
	Directory    string                 `json:"directory"`
	Conversation api.ReviewConversation `json:"conversation"`
}

type passageStashReceipt struct {
	AppliedRevision int64  `json:"appliedRevision"`
	StashID         string `json:"stashId"`
	EditID          string `json:"editId"`
}

type passageStashEntry struct {
	RestoreEdit string                      `json:"restoreEdit,omitempty"`
	Restoring   string                      `json:"restoring,omitempty"`
	ID          string                      `json:"id"`
	Origin      passageStashOrigin          `json:"origin"`
	Segments    []api.ReviewSegment         `json:"segments"`
	Threads     []api.ReviewThreadReference `json:"threads,omitempty"`
	Files       []passageAttachment         `json:"files,omitempty"`
}

type passageStashPicker struct {
	entries []passageStashEntry
	row     int
}

type stashTake uint8

const (
	stashDelete stashTake = iota
	stashRestore
	stashReviewedRestore
)

// The stable lock serializes the limit check and taking an entry across readers.
// Publish the destination before clearing the source on either transfer.
type passageStashStore struct {
	lock    *os.File
	dir     string
	entries []passageStashEntry
}

func (p *passageView) openStash() (*passageStashStore, error) {
	dir := filepath.Join(p.stateDir, "prompt-stash")
	ctx, cancel := context.WithTimeout(p.ctx, 200*time.Millisecond)
	defer cancel()
	lock, err := privatefile.Lock(ctx, filepath.Join(dir, "lock"))
	if err != nil {
		return nil, errors.New("prompt stash busy or unavailable · try again")
	}
	store := &passageStashStore{lock: lock, dir: dir}
	data, err := privatefile.ReadAll(filepath.Join(dir, "entries.json"))
	if !errors.Is(err, os.ErrNotExist) && (err != nil || json.Unmarshal(data, &store.entries) != nil) {
		lock.Close()
		return nil, errors.New("could not read the private prompt stash")
	}
	// A reader can browse from another conversation before the recipient
	// reopens. Its durable acknowledgement already consumed this exact entry.
	for i := len(store.entries) - 1; i >= 0; i-- {
		e := store.entries[i]
		if e.Restoring == "" {
			continue
		}
		raw, err := privatefile.ReadAll(e.Restoring)
		var recipient struct {
			StashReceipt *passageStashReceipt `json:"stashReceipt"`
		}
		if err == nil && json.Unmarshal(raw, &recipient) == nil && recipient.StashReceipt != nil &&
			recipient.StashReceipt.StashID == e.ID && (e.RestoreEdit == "" || recipient.StashReceipt.EditID == e.RestoreEdit) {
			if err := store.remove(i); err != nil {
				lock.Close()
				return nil, errors.New("could not finish the acknowledged stash restore")
			}
		}
	}
	// Prune unreferenced or expired snapshots on access. Keep their prompt
	// and descriptors so an expired attachment can be replaced deliberately.
	live := map[string]bool{}
	now := time.Now().Unix()
	for _, entry := range store.entries {
		for _, file := range entry.Files {
			if file.StashExpires > now {
				live[file.CacheID] = true
			}
		}
	}
	assets, _ := os.ReadDir(filepath.Join(dir, "files"))
	for _, asset := range assets {
		if api.ValidUUID(asset.Name()) && !live[asset.Name()] {
			_ = privatefile.Remove(filepath.Join(dir, "files", asset.Name()))
		}
	}
	return store, nil
}

func (s *passageStashStore) write(entries []passageStashEntry) error {
	data, err := json.Marshal(entries)
	if err == nil {
		err = privatefile.WriteFile(filepath.Join(s.dir, "entries.json"), data)
	}
	return err
}

func (f passageAttachment) stashUsable(environment string, now time.Time) error {
	if f.StashExpires == 0 {
		return nil
	}
	if environment == "" || f.StashEnvironment != environment {
		return errors.New("stashed files belong to their original environment")
	}
	if f.StashExpires <= now.Unix() || !api.ValidUUID(f.CacheID) {
		return fmt.Errorf("%s expired or unavailable · remove it with "+attachmentChord+" or attach it again", f.Descriptor.Name)
	}
	return nil
}

// Snapshot from the verified open descriptor. The basename of a private copy
// is an opaque cache id, while its user-facing name remains in the descriptor.
func copyStashFile(f passageAttachment, source, destination string) error {
	file, err := fleetclient.OpenReviewAttachment(source, f.Descriptor.Kind)
	if err != nil {
		return err
	}
	defer file.Close()
	if !file.MatchDraft(f.Descriptor, f.CacheID != "") {
		return errors.New("attachment changed")
	}
	sealed, err := file.Snapshot(destination)
	if err != nil {
		return err
	}
	return sealed.Close()
}

func (p *passageView) stashOrigin() passageStashOrigin {
	if r := p.local.Recipient; p.parkedEpoch != "" && r != nil {
		return passageStashOrigin{Environment: r.Environment, Directory: r.Directory, Conversation: r.Conversation}
	}
	origin := passageStashOrigin{Environment: p.latest.EnvironmentID, Directory: p.latest.WorkspaceCWD}
	if p.latest.Conversation != nil {
		origin.Conversation = *p.latest.Conversation
	}
	return origin
}

func (p *passageView) stashReady() bool {
	if p.local.StashReceipt != nil && !p.completeStashReceipt() {
		return false
	}
	if why := p.stashRefusal(); why != "" {
		p.fail(why)
		return false
	}
	return true
}

func (p *passageView) stashRefusal() string {
	if !p.candidatePage() || !p.workCurrent || p.localUnavailable || p.journal == "" || p.child != nil || p.note || p.latest.Target == nil || p.latest.Editor == nil || p.editorPending() || p.latest.Editor.UnknownAction != "" || p.local.Conflict || p.local.Delivery != nil || p.local.Edit != nil || p.sending || p.editing || p.sendAfterEdit != nil || p.local.WaitRevision != 0 || p.latest.Editor.ID != p.local.ID || p.latest.Editor.Revision != p.local.Revision {
		return "prompt stash needs a current main draft · finish the pending edit or delivery"
	}
	return ""
}

type passageCancelStash struct {
	target    api.ReviewTarget
	epoch, id string
	draft     []api.ReviewSegment
	threads   []api.ReviewThreadReference
	files     []passageAttachment
}

func (p *passageView) requestCancelStash() tea.Cmd {
	if p.canKeepParkedDraft() || !p.local.Dirty && p.local.Edit == nil && !p.editing {
		return p.promptStash(false)
	}
	if !p.candidatePage() || !p.workCurrent || p.latest.Target == nil || p.local.Conflict || p.local.Delivery != nil {
		return p.promptStash(false)
	}
	p.cancelStash = &passageCancelStash{
		target: *p.latest.Target, epoch: p.latest.Epoch, id: p.local.ID,
		draft: slices.Clone(p.local.Draft), threads: slices.Clone(p.local.MainThreads), files: slices.Clone(p.local.MainAttachments),
	}
	p.receipt("saving draft · then stashing")
	return p.flushEditor()
}

func (p *passageView) finishCancelStash() tea.Cmd {
	s := p.cancelStash
	if s == nil {
		return nil
	}
	if p.latest.Target == nil || *p.latest.Target != s.target || p.latest.Epoch != s.epoch || p.local.ID != s.id ||
		p.local.Conflict || p.local.Delivery != nil || p.child != nil || p.note ||
		!slices.EqualFunc(p.local.Draft, s.draft, textedit.SameSegment) || !slices.Equal(p.local.MainThreads, s.threads) ||
		!slices.Equal(p.local.MainAttachments, s.files) {
		p.cancelStash = nil
		p.receipt("draft changed · press ctrl+c to stash it")
		return nil
	}
	if p.editing || p.local.Dirty || p.local.Edit != nil {
		return nil
	}
	p.cancelStash = nil
	return p.promptStash(false)
}

func (p *passageView) stashCommandAvailable() bool {
	return p.child == nil && !p.note && (p.candidatePage() || p.canKeepParkedDraft())
}

func (p *passageView) promptStash(browse bool) tea.Cmd {
	p.browser.status.begin()
	if p.child == nil && !p.note && p.canKeepParkedDraft() {
		// The previous visit no longer owns the live editor. Only this client's
		// local words and verified file copies move into the ordinary stash.
		prior := p.local
		if !p.keepDraft(newUUID(), prior.Draft, prior.MainThreads, prior.MainAttachments) {
			return nil
		}
		p.local.Draft, p.local.MainAttachments, p.local.MainThreads = nil, nil, nil
		p.local.Dirty, p.local.Conflict, p.local.Caret = false, false, 0
		if !p.persist() {
			p.local = prior
			return nil
		}
		return p.read(passageLatest, "", nil)
	}
	if !p.stashReady() {
		return nil
	}
	if !browse && hasSharedStashFiles(p.local.MainAttachments) {
		if p.stashing {
			return nil
		}
		p.stashing = true
		edit := p.newLocalEdit(true)
		files := slices.Clone(p.local.MainAttachments)
		return func() tea.Msg {
			sealed, discard, err := p.sealStashFiles(p.ctx, edit.Request.Target, edit.Request.Epoch, files)
			return passageStashFiles{view: p, edit: edit, originals: files, sealed: sealed, discard: discard, err: err}
		}
	}
	s, err := p.openStash()
	if err != nil {
		p.fail(err.Error())
		return nil
	}
	defer s.lock.Close()
	if !browse && !p.composerEmpty() {
		if !p.appendStash(s, newUUID(), p.local.Draft, p.local.MainThreads, p.local.MainAttachments) {
			return nil
		}
		return p.clearStashedDraft()
	}
	p.stashPicker = &passageStashPicker{entries: s.entries}

	if !browse && len(s.entries) == 1 {
		return p.restoreStash(s, 0, stashRestore)
	}
	return nil
}

func hasSharedStashFiles(files []passageAttachment) bool {
	return slices.ContainsFunc(files, func(file passageAttachment) bool { return file.Source.Action != "" })
}

// Read host-owned parts before taking the device stash lock. A revision check
// after this asynchronous read decides whether the original draft may move.
func (p *passageView) sealStashFiles(ctx context.Context, target api.ReviewTarget, epoch string, files []passageAttachment) ([]passageAttachment, func(), error) {
	dir, err := os.MkdirTemp("", "skid-stash-")
	if err != nil {
		return nil, nil, err
	}
	discard := func() { _ = os.RemoveAll(dir) }
	staged := slices.Clone(files)
	for i, file := range staged {
		if file.Source.Action == "" {
			continue
		}
		if !file.Descriptor.ValidQuestionFile() && !file.Descriptor.Valid(target.Foreground.Provider) {
			discard()
			return nil, nil, errors.New("invalid draft file")
		}
		path := filepath.Join(dir, newUUID(), file.Descriptor.Name)
		err := privatefile.WriteStream(path, func(w io.Writer) error {
			return p.client.ReadAttachmentPreview(ctx, p.ref, target, epoch, file.Source, file.Descriptor, w)
		})
		if err != nil {
			discard()
			return nil, nil, err
		}
		staged[i].Path, staged[i].CacheID, staged[i].Source = path, "", api.ReviewAttachmentSource{}
	}
	stop := context.AfterFunc(ctx, discard)
	return staged, func() { stop(); discard() }, nil
}

type passageStashFiles struct {
	view              *passageView
	edit              *passageLocalEdit
	originals, sealed []passageAttachment
	discard           func()
	err               error
}

func (p *passageView) acceptStashFiles(e passageStashFiles) tea.Cmd {
	if e.discard != nil {
		defer e.discard()
	}
	if p != e.view {
		return nil
	}
	p.stashing = false
	if e.err != nil {
		p.fail("could not read draft files · " + reviewError(e.err))
		return nil
	}
	req := e.edit.Request
	if !p.stashReady() || *p.latest.Target != req.Target || p.latest.Epoch != req.Epoch || p.local.ID != req.Editor ||
		p.local.Revision != req.ExpectedRevision || !slices.Equal(p.local.MainAttachments, e.originals) ||
		!slices.EqualFunc(p.local.Draft, e.edit.Draft, textedit.SameSegment) || !slices.Equal(p.local.MainThreads, e.edit.Threads) {
		p.fail("draft changed while reading files · stash again")
		return nil
	}
	if !p.keepDraft(e.edit.ID, e.edit.Draft, e.edit.Threads, e.sealed) {
		return nil
	}
	return p.clearStashedDraft()
}

func (p *passageView) clearStashedDraft() tea.Cmd {
	if !p.installStashDraft(nil, nil, nil, "") {
		return nil
	}
	p.pruneAttachmentCache()
	p.receipt("prompt stashed")
	return p.flushEditor()
}

func (p *passageView) keepDraft(id string, draft []api.ReviewSegment, refs []api.ReviewThreadReference, files []passageAttachment) bool {
	store, err := p.openStash()
	if err != nil {
		p.fail(err.Error())
		return false
	}
	defer store.lock.Close()
	if slices.ContainsFunc(store.entries, func(entry passageStashEntry) bool { return entry.ID == id }) {
		return true
	}
	return p.appendStash(store, id, draft, refs, files)
}

// The original stays usable until its text, references and local file snapshots are durable.
func (p *passageView) appendStash(s *passageStashStore, id string, draft []api.ReviewSegment, threads []api.ReviewThreadReference, files []passageAttachment) bool {
	if len(s.entries) >= promptStashLimit {
		p.fail("prompt stash full (100) · ctrl+g stash to delete an entry")
		return false
	}
	entry := passageStashEntry{ID: id, Origin: p.stashOrigin(), Segments: draft, Threads: matchingThreadReferences(draft, threads)}
	if entry.semantic() && (entry.Origin.Environment == "" || entry.Origin.Conversation.Thread == "") {
		p.fail("cannot verify the conversation for these references")
		return false
	}
	now := time.Now()
	for _, file := range files {
		if err := file.stashUsable(entry.Origin.Environment, now); err != nil {
			p.fail(err.Error())
			return false
		}
		if entry.Origin.Environment == "" || file.Source.Action != "" {
			p.fail("file snapshot unavailable · draft kept")
			return false
		}
		copy := passageAttachment{CacheID: newUUID(), Descriptor: file.Descriptor, SourceName: file.SourceName, FileOnly: file.FileOnly, StashEnvironment: entry.Origin.Environment, StashExpires: file.StashExpires}
		if copy.StashExpires == 0 {
			copy.StashExpires = now.Add(24 * time.Hour).Unix()
		}
		if err := copyStashFile(file, p.attachmentPath(file), filepath.Join(s.dir, "files", copy.CacheID)); err != nil {
			p.fail("file changed or unavailable · reselect " + file.Descriptor.Name + " before stashing")
			return false
		}
		entry.Files = append(entry.Files, copy)
	}
	if err := s.write(append([]passageStashEntry{entry}, s.entries...)); err != nil {
		p.fail("could not save prompt stash")
		return false
	}
	return true
}

func (p *passageView) installStashDraft(draft []api.ReviewSegment, threads []api.ReviewThreadReference, files []passageAttachment, stashID string) bool {
	old := p.local
	p.local.Draft, p.local.Caret, p.local.MainThreads, p.local.MainAttachments, p.local.Dirty = draft, textedit.SegmentsSize(draft), threads, files, true
	// Journal the exact target, epoch and idempotent edit with the transferred bytes.
	p.local.Edit = p.newLocalEdit(true)
	p.local.Edit.StashID = stashID
	if stashID == "" {
		p.local.Edit.Request.ClearAttachments = hasSharedStashFiles(old.MainAttachments)
	} else {
		// Only expired placeholders stay on this device. The edit transfers
		// all usable files and text in one revision before the stash is taken.
		p.local.MainAttachments = nil
		for _, file := range files {
			if file.CacheID == "" {
				p.local.MainAttachments = append(p.local.MainAttachments, file)
			} else {
				p.local.Edit.Files = append(p.local.Edit.Files, file)
			}
		}
		if len(p.local.Edit.Files) != 0 {
			p.local.Edit.Request.Attach = &api.ReviewEditorUpload{Upload: newUUID(), Files: attachmentDescriptors(p.local.Edit.Files)}
		}
	}
	if !p.persist() {
		p.local = old
		return false
	}
	p.focus = passageEditor
	return true
}

func (e passageStashEntry) semantic() bool {
	return len(e.Threads) > 0 || slices.ContainsFunc(e.Segments, func(s api.ReviewSegment) bool {
		return s.Citation != nil || s.Text != nil && strings.Contains(strings.ToLower(*s.Text), "skid-context://")
	})
}

func (p *passageView) restoreStash(s *passageStashStore, index int, take stashTake) tea.Cmd {
	entry := s.entries[index]
	if !p.stashAvailable(entry) {
		return nil
	}
	quote := len(entry.Files)+len(entry.Threads) == 0 && len(entry.Segments) != 0 &&
		!slices.ContainsFunc(entry.Segments, func(segment api.ReviewSegment) bool { return segment.Citation == nil })
	if !quote && (textedit.SegmentsSize(p.local.Draft) > 0 || len(p.local.MainAttachments) > 0 || len(p.local.MainThreads) > 0) {
		p.fail("stash or clear the current draft before restoring")
		return nil
	}
	dest := p.stashOrigin()
	sameEnvironment := entry.Origin.Environment != "" && entry.Origin.Environment == dest.Environment
	sameConversation := sameEnvironment && entry.Origin.Conversation.Thread != "" && entry.Origin.Conversation == dest.Conversation
	if entry.semantic() && !sameConversation {
		p.fail("restore these references in their original conversation")
		return nil
	}
	if len(entry.Files) > 0 && !sameEnvironment {
		p.fail("restore these files in their original environment")
		return nil
	}
	sameWorkspace := sameEnvironment && entry.Origin.Directory == dest.Directory && (dest.Directory != "" || sameConversation)
	if take == stashRestore && (!sameWorkspace || entry.Restoring != "" && entry.RestoreEdit == "") {
		p.askStash(entry, stashReviewedRestore)
		return nil
	}
	var files []passageAttachment
	missing := false
	for _, file := range entry.Files {
		copy := file
		copy.CacheID = newUUID()
		if file.StashExpires <= time.Now().Unix() {
			copy.CacheID = ""
			missing = true
		} else if err := copyStashFile(file, filepath.Join(s.dir, "files", file.CacheID), p.attachmentPath(copy)); err != nil {
			p.fail("could not copy " + file.Descriptor.Name + " · stash kept; check storage or return to the original file")
			p.pruneAttachmentCache()
			return nil
		}
		files = append(files, copy)
	}
	// Both records carry the original edit identity before its one dispatch.
	// If reservation fails, the journal cannot dispatch an unclaimed edit.
	old := p.local
	if quote {
		left, right := textedit.SplitSegments(old.Draft, old.Caret)
		left = textedit.JoinSegments(append(left, entry.Segments...))
		draft := textedit.JoinSegments(slices.Concat(left, right))
		if problem := composerProblem(draft); problem != "" {
			p.fail(problem)
			return nil
		}
		p.local.Draft, p.local.Caret, p.local.Dirty = draft, textedit.SegmentsSize(left), true
		p.local.Edit = p.newLocalEdit(true)
		p.local.Edit.StashID = entry.ID
		p.local.Edit.StashInsert = true
		if !p.persist() {
			p.local = old
			return nil
		}
	} else if !p.installStashDraft(entry.Segments, entry.Threads, files, entry.ID) {
		return nil
	}
	s.entries[index].Restoring, s.entries[index].RestoreEdit = p.journal, p.local.Edit.ID
	if err := s.write(s.entries); err != nil {
		p.local = old
		p.persist()
		p.fail("could not reserve prompt stash · reopen to check")
		return nil
	}
	p.stashPicker = nil
	p.readerFocus = readerFocus{focus: passageEditor}
	if missing {
		p.fail("file expired or unavailable · remove or replace it with " + attachmentChord + " before sending")
	}
	return p.flushEditor()
}

// Releasing the journal lock proves the reader exited, not that its host edit failed.
func (p *passageView) stashAvailable(entry passageStashEntry) bool {
	if entry.Restoring == "" || entry.Restoring == p.journal {
		return true
	}
	ctx, cancel := context.WithTimeout(p.ctx, 25*time.Millisecond)
	defer cancel()
	lock, err := privatefile.Lock(ctx, entry.Restoring+".lock")
	if err != nil {
		p.fail("restore pending in another reader · finish there or close it to recover here")
		return false
	}
	defer lock.Close()
	// A dead writer can still have an applied edit with a lost reply. Its
	// lock alone cannot authorize another restore of the same source.
	raw, readErr := privatefile.ReadAll(entry.Restoring)
	if !errors.Is(readErr, os.ErrNotExist) {
		var owner passageEditorState
		if readErr != nil || json.Unmarshal(raw, &owner) != nil ||
			owner.Edit != nil && owner.Edit.StashID == entry.ID || owner.StashReceipt != nil && owner.StashReceipt.StashID == entry.ID {
			p.fail("reopen the receiving conversation to check its original stash receipt")
			return false
		}
	}
	return true
}

func (s *passageStashStore) claimed(id, edit, journal string) int {
	return slices.IndexFunc(s.entries, func(e passageStashEntry) bool {
		return e.ID == id && e.Restoring == journal && (e.RestoreEdit == "" || e.RestoreEdit == edit)
	})
}

func (p *passageView) stopStashEdit(edit *passageLocalEdit, editor api.ReviewEditor) {
	// Both directions keep their source until acceptance. Adopt the winning
	// editor without offering to reapply a clear over another writer's words.
	p.local.Edit, p.local.Dirty, p.local.Conflict = nil, false, false
	if !edit.StashInsert {
		p.local.MainAttachments = nil
	}
	p.sendAfterEdit = nil
	if editor.ID != "" {
		p.latest.Editor, p.latest.EditorRevision = &editor, editor.Revision
	}
	p.observeEditor(p.latest.Editor)
	p.fail("stash transfer stopped · check the current draft and prompt stash")
	if p.persist() {
		p.pruneAttachmentCache()
		p.releaseStash(edit)
	}
}

func (p *passageView) completeStashReceipt() bool {
	receipt := p.local.StashReceipt
	s, err := p.openStash() // Reaps entries whose destination acknowledgement is durable.
	if err != nil {
		p.fail(err.Error())
		return false
	}
	pending := s.claimed(receipt.StashID, receipt.EditID, p.journal) >= 0
	s.lock.Close()
	if pending {
		p.fail("could not verify the saved stash receipt")
		return false
	}
	p.local.StashReceipt = nil
	if !p.persist() {
		p.local.StashReceipt = receipt
		return false
	}
	return true
}

func (p *passageView) releaseStash(edit *passageLocalEdit) {
	if edit.StashID == "" {
		return
	}
	s, err := p.openStash()
	if err == nil {
		defer s.lock.Close()
		if i := s.claimed(edit.StashID, edit.ID, p.journal); i >= 0 {
			s.entries[i].Restoring, s.entries[i].RestoreEdit = "", ""
			err = s.write(s.entries)
		}
	}
	if err != nil {
		p.fail("could not release the stash entry · reopen to check")
	}
}

func (s *passageStashStore) remove(index int) error {
	entry := s.entries[index]
	entries := slices.Delete(slices.Clone(s.entries), index, index+1)
	if err := s.write(entries); err != nil {
		return err
	}
	s.entries = entries
	for _, file := range entry.Files {
		if api.ValidUUID(file.CacheID) {
			_ = privatefile.Remove(filepath.Join(s.dir, "files", file.CacheID))
		}
	}
	return nil
}

func (p *passageView) stashKey(key string) tea.Cmd {
	picker := p.stashPicker
	if key == "esc" {
		p.stashPicker = nil
		return nil
	}
	if len(picker.entries) == 0 {
		return nil
	}
	switch key {
	case "up", "down", "pgup", "pgdown":
		delta := 1
		if key == "pgup" || key == "pgdown" {
			delta = max(1, p.height-9)
		}
		if key == "up" || key == "pgup" {
			delta = -delta
		}
		picker.row = max(0, min(len(picker.entries)-1, picker.row+delta))
	case "d":
		p.askStash(picker.entries[picker.row], stashDelete)
	case "enter":
		return p.takeStash(picker.entries[picker.row], stashRestore)
	}
	return nil
}

func (p *passageView) askStash(entry passageStashEntry, take stashTake) {
	picker := p.stashPicker
	verb := "delete"
	evidence := fmt.Sprintf("1 draft · %d attachments", len(entry.Files))
	dest, editor, revision := p.stashOrigin(), p.local.ID, p.local.Revision
	if take == stashReviewedRestore {
		verb = "restore"
		from, to := entry.Origin.Directory, dest.Directory
		if from == "" {
			from = "unknown workspace"
		}
		if to == "" {
			to = "unknown workspace"
		}
		if entry.Origin.Environment != dest.Environment {
			from += " @ " + entry.Origin.Environment
			to += " @ " + dest.Environment
		}
		evidence = "from ‹" + from + "› to ‹" + to + "›"
		if entry.Restoring != "" && entry.RestoreEdit == "" {
			evidence += " · earlier restore unconfirmed"
		}
	}
	subject := strings.TrimSpace(displaytext.SingleLine(entry.text()))
	if subject == "" {
		subject = "stash"
	} else {
		subject = "‹" + ansi.Truncate(subject, 54, "…") + "›"
	}
	p.askInBar(&question{verb: verb, destructive: take == stashDelete, check: func(*model) barFacts {
		if p.stashPicker != picker || take == stashReviewedRestore && (p.stashOrigin() != dest || p.local.ID != editor || p.local.Revision != revision) {
			return barFacts{ended: statusFailure{"stash selection or receiving draft changed"}}
		}
		return barFacts{subject: subject, evidence: []string{evidence}, why: p.stashRefusal()}
	}, perform: func(*model) tea.Cmd { return p.takeStash(entry, take) }})
}

func (p *passageView) takeStash(entry passageStashEntry, take stashTake) tea.Cmd {
	if !p.stashReady() {
		return nil
	}
	s, err := p.openStash()
	if err != nil {
		p.fail(err.Error())
		return nil
	}
	defer s.lock.Close()
	index := slices.IndexFunc(s.entries, func(e passageStashEntry) bool { return e.ID == entry.ID })
	if index < 0 || !reflect.DeepEqual(s.entries[index], entry) {
		p.stashPicker = nil
		p.fail("stash changed · reopen prompt stash")
		return nil
	}
	if take != stashDelete {
		return p.restoreStash(s, index, take)
	}
	if !p.stashAvailable(entry) {
		return nil
	}
	if err := s.remove(index); err != nil {
		p.fail("could not delete prompt stash · reopen to check")
		return nil
	}
	p.stashPicker = nil
	return nil
}

func (e passageStashEntry) text() string {
	var text strings.Builder
	for _, part := range e.Segments {
		if part.Text != nil {
			text.WriteString(*part.Text)
		} else if part.PullRequest != nil {
			text.WriteString(part.PullRequest.Prompt())
		} else if part.Citation != nil {
			text.WriteString("[" + part.Citation.Text + "]")
		} else if part.ReviewComment != nil {
			text.WriteString("[" + part.ReviewComment.Label() + "]")
		}
	}
	for _, file := range e.Files {
		text.WriteString(" [" + file.Descriptor.Name + "]")
	}
	return text.String()
}

func (p *passageView) stashPage() pageContent {
	page := pageContent{title: "prompt stash", empty: "no stashed prompts · ctrl+s saves an unsent draft"}
	for _, entry := range p.stashPicker.entries {
		page.rows = append(page.rows, line{{text: displaytext.SingleLine(entry.text())}})
	}
	return page
}
