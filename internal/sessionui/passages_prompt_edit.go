package sessionui

import (
	"encoding/json"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type selectedPrompt struct {
	target            api.ReviewTarget
	epoch, turn, item string
	restoreFiles      bool
	revision          int64
	existingFiles     int
	containsFile      bool
	inlineBytes       int64
}

func (p *passageView) selectedPrompt() *selectedPrompt {
	i := p.book.caret.block
	if i != p.book.anchor.block || i < 0 || i >= len(p.book.page.Blocks) || !p.workCurrent || p.latest.Target == nil || p.latest.Editor == nil ||
		p.window.WorkID != "" || p.window.Epoch != p.latest.Epoch || p.window.Conversation == nil || p.latest.Conversation == nil || *p.window.Conversation != *p.latest.Conversation {
		return nil
	}
	row := p.book.page.Blocks[i]
	s := row.Source
	if row.EditFromHere == nil || s.Kind != "item" || s.Thread != p.latest.Target.Thread || s.Account != p.latest.Target.Account || s.OriginThread != "" ||
		!isStrip(row) || s.Turn == "" || s.Item == "" {
		return nil
	}
	selected := &selectedPrompt{target: *p.latest.Target, epoch: p.latest.Epoch, turn: s.Turn, item: s.Item, restoreFiles: row.EditFromHere.RestoreFiles, revision: p.latest.Editor.Revision, existingFiles: len(p.local.MainAttachments)}
	for _, file := range p.local.MainAttachments {
		if file.Descriptor.Kind == "file" {
			selected.containsFile = true
		} else {
			selected.inlineBytes += int64(file.Descriptor.Length)
		}
	}
	return selected
}

func (p *passageView) openPromptEdit() tea.Cmd {
	source := p.selectedPrompt()
	if source == nil {
		return nil
	}
	if p.local.Dirty || p.local.Edit != nil {
		return p.flushEditor()
	}
	if p.local.Delivery != nil || p.local.WorkReceipt != nil {
		p.fail("finish the pending send or control first")
		return nil
	}
	p.promptEdit = source
	return nil
}

func (p *passageView) confirmPromptEdit(key string) tea.Cmd {
	selected := p.promptEdit
	if key == "esc" || key == "ctrl+]" {
		p.promptEdit = nil
		return nil
	}
	if key != "enter" && (key != "r" || !selected.restoreFiles) {
		return nil
	}
	p.promptEdit = nil
	current := p.selectedPrompt()
	if current == nil || *current != *selected {
		p.fail("the selected prompt or draft changed")
		return nil
	}
	args := api.ReviewArguments{}
	for k, v := range map[string]any{"turnId": selected.turn, "restoreFiles": key == "r", "draftRevision": selected.revision, "attachmentCount": selected.existingFiles, "containsFile": selected.containsFile, "inlineBytes": selected.inlineBytes} {
		args[k], _ = json.Marshal(v)
	}
	return p.startWorkControl(selected.target, selected.epoch, api.ReviewAction{Operation: "message.edit", TargetID: selected.item, Arguments: args})
}

func (p *passageView) observeRestoredFiles(editor *api.ReviewEditor) {
	files := slices.Clone(p.local.MainAttachments)
	files = slices.DeleteFunc(files, func(f passageAttachment) bool { return f.Source.Edit != "" })
	var released []passageAttachment
	queued := p.local.QueuedAttachments
	for _, group := range editor.RestoredFiles {
		if !api.ValidUUID(group.Edit) || !api.ValidUUID(group.Source) {
			continue
		}
		for i, file := range group.Files {
			if !slices.Contains(group.Removed, i) {
				files = append(files, passageAttachment{Descriptor: file, Source: api.ReviewAttachmentSource{Edit: group.Edit, Action: group.Source, Index: i}})
			}
		}
		if target := p.latest.Target; group.Edit == group.Source && target != nil && p.workScope(*target, p.latest.Epoch) {
			// The current editor now owns this exact upload, even if the
			// original delivery receipt has not been read on this device.
			index := slices.IndexFunc(queued, func(entry passageQueuedAttachments) bool {
				return entry.Action == group.Source && entry.Scope == "main" && queueRecoveryScope(entry.Target, *target) &&
					slices.EqualFunc(entry.Files, group.Files, func(file passageAttachment, part api.ReviewAttachment) bool {
						return file.Descriptor == part
					})
			})
			if index >= 0 {
				released = append(released, queued[index].Files...)
				queued = slices.Delete(slices.Clone(queued), index, index+1)
			}
		}
	}
	if slices.Equal(files, p.local.MainAttachments) && len(queued) == len(p.local.QueuedAttachments) {
		return
	}
	before := p.local
	p.local.MainAttachments, p.local.QueuedAttachments = files, queued
	if !p.persist() {
		p.local = before
		return
	}
	for _, file := range released {
		p.releaseAttachment(file)
	}
}
