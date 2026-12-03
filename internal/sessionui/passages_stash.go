package sessionui

import (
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
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

const promptStashLimit = 100

type passageStashOrigin struct {
	Environment  string                 `json:"environment"`
	Directory    string                 `json:"directory"`
	Conversation api.ReviewConversation `json:"conversation"`
}

type passageStashEntry struct {
	ID       string                      `json:"id"`
	Origin   passageStashOrigin          `json:"origin"`
	Segments []api.ReviewSegment         `json:"segments"`
	Threads  []api.ReviewThreadReference `json:"threads,omitempty"`
	Files    []passageAttachment         `json:"files,omitempty"`
}

type passageStashPicker struct {
	entries      []passageStashEntry
	row          int
	confirmation string
	destination  passageStashOrigin
	top          int
}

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
		return fmt.Errorf("%s expired or unavailable · remove it with option+f or attach it again", f.Descriptor.Name)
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
	if f.CacheID != "" {
		file.Descriptor.Name = f.Descriptor.Name
	}
	if file.Descriptor != f.Descriptor {
		return errors.New("attachment changed")
	}
	sealed, err := file.Snapshot(destination)
	if err != nil {
		return err
	}
	return sealed.Close()
}

func (p *passageView) stashOrigin() passageStashOrigin {
	origin := passageStashOrigin{Environment: p.latest.EnvironmentID, Directory: p.latest.WorkspaceCWD}
	if p.latest.Conversation != nil {
		origin.Conversation = *p.latest.Conversation
	}
	return origin
}

func (p *passageView) stashReady() bool {
	if !p.candidatePage() || !p.workCurrent || p.localUnavailable || p.journal == "" || p.child != nil || p.note || p.latest.Target == nil || p.editorPending() || p.latest.Editor.UnknownAction != "" || p.local.Conflict || p.local.Delivery != nil || p.local.Edit != nil || p.sending || p.editing || p.sendAfterEdit != nil || p.local.WaitRevision != 0 || p.latest.Editor.ID != p.local.ID || p.latest.Editor.Revision != p.local.Revision {
		p.notice = "prompt stash needs a current main draft · finish the pending edit or delivery"
		return false
	}
	return true
}

func (p *passageView) promptStash(browse bool) tea.Cmd {
	if !p.stashReady() {
		return nil
	}
	s, err := p.openStash()
	if err != nil {
		p.notice = err.Error()
		return nil
	}
	defer s.lock.Close()
	if !browse && (passageDraftSize(p.local.Draft) > 0 || len(p.local.MainAttachments) > 0) {
		if len(s.entries) >= promptStashLimit {
			p.notice = "prompt stash full (100) · open actions → prompt stash to delete an entry"
			return nil
		}
		entry := passageStashEntry{ID: newUUID(), Origin: p.stashOrigin(), Segments: p.local.Draft, Threads: matchingThreadReferences(p.local.Draft, p.local.MainThreads)}
		if entry.semantic() && (entry.Origin.Environment == "" || entry.Origin.Conversation.Thread == "") {
			p.notice = "cannot verify the conversation for these references · draft kept"
			return nil
		}
		now := time.Now()
		for _, file := range p.local.MainAttachments {
			if err := file.stashUsable(entry.Origin.Environment, now); err != nil {
				p.notice = err.Error()
				return nil
			}
			if entry.Origin.Environment == "" || file.Source.Action != "" {
				p.notice = "cannot stash this file here · remove it or select a local copy"
				return nil
			}
			copy := passageAttachment{CacheID: newUUID(), Descriptor: file.Descriptor, StashEnvironment: entry.Origin.Environment, StashExpires: file.StashExpires}
			if copy.StashExpires == 0 {
				copy.StashExpires = now.Add(24 * time.Hour).Unix()
			}
			if err := copyStashFile(file, p.attachmentPath(file), filepath.Join(s.dir, "files", copy.CacheID)); err != nil {
				p.notice = "file changed or unavailable · reselect " + file.Descriptor.Name + " before stashing"
				return nil
			}
			entry.Files = append(entry.Files, copy)
		}
		if err := s.write(append([]passageStashEntry{entry}, s.entries...)); err != nil {
			p.notice = "could not save prompt stash · draft kept"
			return nil
		}
		if !p.installStashDraft(nil, nil, nil) {
			return nil
		}
		p.pruneAttachmentCache()
		p.notice = "prompt stashed"
		return p.flushEditor()
	}
	p.stashPicker = &passageStashPicker{entries: s.entries}
	p.notice = ""
	if !browse && len(s.entries) == 1 {
		return p.restoreStash(s, 0)
	}
	return nil
}

func (p *passageView) installStashDraft(draft []api.ReviewSegment, threads []api.ReviewThreadReference, files []passageAttachment) bool {
	old := p.local
	p.local.Draft, p.local.Caret, p.local.MainThreads, p.local.MainAttachments, p.local.Dirty = draft, passageDraftSize(draft), threads, files, true
	// Journal the exact target, epoch and idempotent edit with the transferred bytes.
	p.local.Edit = p.newLocalEdit(true)
	if !p.persist() {
		p.local = old
		return false
	}
	p.focus = passageEditor
	return true
}

func (e passageStashEntry) semantic() bool {
	return len(e.Threads) > 0 || slices.ContainsFunc(e.Segments, func(s api.ReviewSegment) bool {
		return s.Citation != nil || s.Text != nil && strings.Contains(*s.Text, "skid-context://")
	})
}

func (p *passageView) restoreStash(s *passageStashStore, index int) tea.Cmd {
	entry := s.entries[index]
	if passageDraftSize(p.local.Draft) > 0 || len(p.local.MainAttachments) > 0 {
		p.notice = "stash or clear the current draft before restoring"
		return nil
	}
	dest := p.stashOrigin()
	sameEnvironment := entry.Origin.Environment != "" && entry.Origin.Environment == dest.Environment
	sameConversation := sameEnvironment && entry.Origin.Conversation.Thread != "" && entry.Origin.Conversation == dest.Conversation
	if entry.semantic() && !sameConversation {
		p.notice = "restore these references in their original conversation"
		return nil
	}
	if len(entry.Files) > 0 && !sameEnvironment {
		p.notice = "restore these files in their original environment"
		return nil
	}
	sameWorkspace := sameEnvironment && entry.Origin.Directory == dest.Directory && (dest.Directory != "" || sameConversation)
	picker := p.stashPicker
	if !sameWorkspace && (picker.confirmation != "review" || picker.destination != dest) {
		picker.confirmation, picker.destination, picker.top = "review", dest, 0
		p.notice = ""
		return nil
	}
	var files []passageAttachment
	missing := false
	for _, file := range entry.Files {
		copy := file
		copy.CacheID = newUUID()
		if file.stashUsable(dest.Environment, time.Now()) != nil || copyStashFile(file, filepath.Join(s.dir, "files", file.CacheID), p.attachmentPath(copy)) != nil {
			copy.CacheID = ""
			missing = true
		}
		files = append(files, copy)
	}
	if !p.installStashDraft(entry.Segments, entry.Threads, files) {
		return nil
	}
	p.stashPicker = nil
	p.notice = "prompt restored"
	if missing {
		p.notice = "file expired or unavailable · remove or replace it with option+f before sending"
	}
	if err := s.remove(index); err != nil {
		p.notice = "draft restored locally · check the stash before restoring again"
	}
	return p.flushEditor()
}

func (s *passageStashStore) remove(index int) error {
	entry := s.entries[index]
	if err := s.write(slices.Delete(slices.Clone(s.entries), index, index+1)); err != nil {
		return err
	}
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
		p.notice = ""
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
		if picker.confirmation == "review" {
			picker.top = max(0, picker.top+delta)
			return nil
		}
		picker.row = max(0, min(len(picker.entries)-1, picker.row+delta))
		picker.confirmation = ""
		p.notice = ""
		return nil
	case "d":
		picker.confirmation = "delete"
		p.notice = "enter deletes the selected stash · esc cancels"
		return nil
	case "enter":
	default:
		return nil
	}
	if !p.stashReady() {
		return nil
	}
	s, err := p.openStash()
	if err != nil {
		p.notice = err.Error()
		return nil
	}
	defer s.lock.Close()
	id := picker.entries[picker.row].ID
	index := slices.IndexFunc(s.entries, func(e passageStashEntry) bool { return e.ID == id })
	if index < 0 {
		p.stashPicker = nil
		p.notice = "stash already restored or deleted · reopen prompt stash"
		return nil
	}
	if picker.confirmation == "delete" {
		if err := s.remove(index); err != nil {
			p.notice = "could not delete prompt stash · reopen to check"
			return nil
		}
		p.stashPicker = nil
		p.notice = "stash deleted"
		return nil
	}
	return p.restoreStash(s, index)
}

func (e passageStashEntry) text() string {
	var text strings.Builder
	for _, part := range e.Segments {
		if part.Text != nil {
			text.WriteString(*part.Text)
		} else if part.Citation != nil {
			text.WriteString("[" + part.Citation.Text + "]")
		}
	}
	for _, file := range e.Files {
		text.WriteString(" [" + file.Descriptor.Name + "]")
	}
	return text.String()
}

func (p *passageView) paintStash(stage func(int, string)) {
	picker := p.stashPicker
	stage(2, fmt.Sprintf("prompt stash · %d/%d", len(picker.entries), promptStashLimit))
	if picker.confirmation == "review" {
		entry := picker.entries[picker.row]
		stage(3, "review draft for a different workspace")
		stage(4, "from "+displaytext.SingleLine(entry.Origin.Environment+" "+entry.Origin.Directory))
		stage(5, "to   "+displaytext.SingleLine(picker.destination.Environment+" "+picker.destination.Directory))
		lines := wrapped(entry.text(), max(1, p.textW-2))
		room := max(1, p.height-10)
		top := min(picker.top, max(0, len(lines)-room))
		for i, line := range lines[top:min(len(lines), top+room)] {
			stage(7+i, displaytext.SingleLine(line))
		}
		stage(p.height-2, "↑↓ review paths · enter restores here · esc keeps stash")
	} else {
		room := max(1, p.height-7)
		top := max(0, picker.row-room+1)
		for i, e := range picker.entries[top:min(len(picker.entries), top+room)] {
			prefix := "  "
			if top+i == picker.row {
				prefix = "› "
			}
			stage(4+i, prefix+displaytext.SingleLine(e.text()))
		}
		if len(picker.entries) == 0 {
			stage(4, "no stashed prompts · ctrl+s saves an unsent draft")
		}
		stage(p.height-2, "↑↓ select · enter restore · d delete · esc close")
	}
	stage(p.height-1, p.notice)
}
