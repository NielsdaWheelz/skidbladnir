package sessionui

import (
	"path/filepath"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

type childFilePaste struct {
	file       passageAttachment
	start, end int
}

func (p *passageView) pasteChildFile(child *passageChild, text string, start, end int) tea.Cmd {
	total := len(text)
	for _, part := range child.Files {
		total += part.Descriptor.Length
	}
	if !child.editable() || len(child.Files) >= api.ReviewAttachmentCount || total > api.ReviewFileLimit {
		p.fail("child pasted files exceed the count or size limit · draft kept")
		return nil
	}
	id, name, cache := api.NewUUID(), p.pastedFileName(child.AsideID, child.Files), p.attachmentCache()
	child.phase = childPasting
	return func() tea.Msg {
		file := pastedTextFile(text, name, id)
		err := privatefile.WriteFile(filepath.Join(cache, id), []byte(text))
		return passageChildResponse{view: p, child: child, paste: &childFilePaste{file, start, end}, err: err}
	}
}

func (p *passageView) acceptChildPaste(response passageChildResponse) tea.Cmd {
	child, paste := response.child, response.paste
	if p != response.view || p.child != child || p.local.Child != child.passageChildDraft || child.phase != childPasting {
		response.view.releaseAttachment(paste.file)
		return nil
	}
	child.phase = childEditing
	if response.err != nil {
		p.releaseAttachment(paste.file)
		p.fail("could not preserve pasted text · draft kept")
		return nil
	}
	before := child.Files
	child.Files = append(child.Files, paste.file)
	if paste.start != paste.end {
		cmd, saved := p.replaceEditor(paste.start, paste.end, nil)
		if saved {
			return cmd
		}
	} else if p.persist() {
		return nil
	}
	child.Files = before
	// A directory sync can fail after journal rename. The next open prunes.
	return nil
}
