package sessionui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/charmbracelet/x/ansi"
)

type passageAttachment struct {
	StashEnvironment string                     `json:"stashEnvironment,omitempty"`
	StashExpires     int64                      `json:"stashExpires,omitempty"`
	Source           api.ReviewAttachmentSource `json:"source,omitzero"`
	Path             string                     `json:"path,omitempty"`
	CacheID          string                     `json:"cacheId,omitempty"`
	Descriptor       api.ReviewAttachment       `json:"descriptor"`
}

type passageAttachmentPicker struct {
	queue         *passageWorkConfirmation
	question      *api.ReviewInteraction
	imageReader   string
	windowPicker  string
	cancelCapture context.CancelFunc
	note          bool
	row           int
	mime          string
	path          string
	loading       bool
	choices       []string
}

type passageAttachmentPicked struct {
	view          *passageView
	picker        *passageAttachmentPicker
	files         []passageAttachment
	pasted        bool
	captureTarget *api.ReviewTarget
	epoch         string
	err           error
}

type passageAttachmentsStaged struct {
	view   *passageView
	id     string
	req    *api.ReviewDeliveryRequest
	files  []passageAttachment
	staged []passageAttachment
	err    error
}

func (p *passageView) attachmentCache() string {
	return p.journal + ".attachments"
}

func (p *passageView) attachmentPath(file passageAttachment) string {
	if file.CacheID == "" {
		return file.Path
	}
	return filepath.Join(p.attachmentCache(), file.CacheID)
}

func (p *passageView) releaseAttachment(file passageAttachment) {
	if api.ValidUUID(file.CacheID) {
		_ = privatefile.Remove(filepath.Join(p.attachmentCache(), file.CacheID))
	}
}

func (p *passageView) pruneAttachmentCache() {
	entries, _ := os.ReadDir(p.attachmentCache())
	if len(entries) == 0 {
		return
	}
	var retained = make(map[string]bool)
	for _, files := range [][]passageAttachment{p.local.MainAttachments, p.local.NoteAttachments} {
		for _, file := range files {
			if file.StashExpires != 0 && file.StashExpires <= time.Now().Unix() {
				continue
			}
			retained[file.CacheID] = true
		}
	}
	for _, draft := range p.local.Questions {
		for _, file := range draft.Files {
			retained[file.CacheID] = true
		}
	}
	for _, queued := range p.local.QueuedAttachments {
		for _, file := range queued.Files {
			retained[file.CacheID] = true
		}
	}
	for _, entry := range entries {
		if !entry.IsDir() && !retained[entry.Name()] &&
			(api.ValidUUID(entry.Name()) || strings.HasPrefix(entry.Name(), ".skid-")) {
			_ = os.Remove(filepath.Join(p.attachmentCache(), entry.Name()))
		}
	}
}

func (p *passageView) composerAttachments(note bool) *[]passageAttachment {
	if note {
		return &p.local.NoteAttachments
	}
	return &p.local.MainAttachments
}

func (p *passageView) pickerFiles(picker *passageAttachmentPicker) []passageAttachment {
	if picker.queue != nil {
		return picker.queue.queue.added
	}
	if picker.question != nil {
		return p.questionDraft().Files
	}
	return *p.composerAttachments(picker.note)
}

func (p *passageView) setPickerFiles(picker *passageAttachmentPicker, files []passageAttachment) bool {
	if picker.queue != nil {
		picker.queue.queue.added = files
		return true
	}
	if picker.question != nil {
		d := p.questionDraft()
		if len(files) > len(d.Files) && d.Choice < len(p.answer.Choices) {
			d.Choice = len(p.answer.Choices)
		}
		d.Files = files
		if !p.saveQuestion(d) {
			return false
		}
		p.answerChoice, p.answerText = d.Choice, d.Text
		return true
	}
	existing := p.composerAttachments(picker.note)
	previous := *existing
	*existing = files
	if p.persist() {
		return true
	}
	*existing = previous
	return false
}

func (p *passageView) pickerRecoveries(picker *passageAttachmentPicker) []passageQueuedAttachments {
	if picker.question != nil || picker.queue != nil {
		return nil
	}
	return p.attachmentRecoveries(picker.note)
}

func (p *passageView) attachmentTypes(mode string) []string {
	if !p.workCurrent || !p.candidatePage() || !p.supportsDelivery(mode) {
		return nil
	}
	return p.latest.AttachmentTypes[api.ReviewAttachmentOperation(mode, p.latest.CurrentRoot, p.freshArm().id != "")]
}

func (p *passageView) composerAttachmentTypes() []string {
	var types []string
	files := *p.composerAttachments(p.note)
	for _, mode := range []string{"direct", "queue"} {
		if !p.attachmentsFit(mode, files) {
			continue
		}
		for _, mime := range p.attachmentTypes(mode) {
			if _, kind := passageAttachmentType(mime); kind != "" && !slices.Contains(types, mime) {
				types = append(types, mime)
			}
		}
	}
	return types
}

func attachmentDescriptors(files []passageAttachment) []api.ReviewAttachment {
	parts := make([]api.ReviewAttachment, len(files))
	for i, file := range files {
		parts[i] = file.Descriptor
	}
	return parts
}

func (p *passageView) attachmentsFit(mode string, files []passageAttachment) bool {
	if len(files) == 0 {
		return true
	}
	if p.latest.Target == nil {
		return false
	}
	provider := p.latest.Target.Foreground.Provider
	parts := attachmentDescriptors(files)
	operation := api.ReviewAttachmentOperation(mode, p.latest.CurrentRoot, p.freshArm().id != "")
	if api.ReviewAttachmentLimitError(provider, parts) != "" || !api.ReviewAttachmentFitsFrame(provider, operation, parts) {
		return false
	}
	types := p.attachmentTypes(mode)
	for _, file := range files {
		if !slices.Contains(types, file.Descriptor.MediaType) {
			return false
		}
	}
	return true
}

func passageAttachmentType(mime string) (label, kind string) {
	switch mime {
	case "clipboard":
		return "clipboard image", "image"
	case "*/*", "application/octet-stream":
		return "file", "file"
	case "image/png":
		return "PNG image", "image"
	case "image/jpeg":
		return "JPEG image", "image"
	case "image/gif":
		return "GIF image", "image"
	case "image/webp":
		return "WebP image", "image"
	case "application/pdf":
		return "PDF document", "document"
	}
	return "", ""
}

func (p *passageView) openAttachmentPicker() {
	if p.local.Delivery != nil || p.sending {
		p.notice = "check pending delivery before changing attachments"
		return
	}
	types := p.composerAttachmentTypes()
	if len(types) == 0 && len(*p.composerAttachments(p.note)) == 0 && len(p.attachmentRecoveries(p.note)) == 0 {
		p.notice = "attachments unavailable in this conversation"
		return
	}
	p.sendAfterEdit = nil
	p.notice = ""
	p.attachmentPicker = &passageAttachmentPicker{note: p.note, choices: types}
	p.offerWindowCapture(p.attachmentPicker)
}

func (p *passageView) attachmentKey(key tea.KeyPressMsg) tea.Cmd {
	picker := p.attachmentPicker
	if (key.String() == "alt+f" || key.String() == "esc") && picker.cancelCapture != nil {
		picker.cancelCapture()
	}
	if key.String() == "alt+f" {
		p.attachmentPicker = nil
		p.notice = ""
		return nil
	}
	if key.String() == "esc" {
		if picker.mime != "" && !picker.loading {
			picker.mime, picker.path = "", ""
		} else {
			p.attachmentPicker = nil
		}
		p.notice = ""
		return nil
	}
	if picker.loading {
		return nil
	}
	if picker.question != nil && (p.answer != picker.question || !p.questionAllowsFiles()) {
		p.notice = "question changed · review it again"
		return nil
	}
	files := p.pickerFiles(picker)
	if picker.mime == "" {
		recoveries := p.pickerRecoveries(picker)
		firstRecovery := len(picker.choices) + len(files)
		switch key.String() {
		case "up":
			picker.row = max(0, picker.row-1)
		case "down":
			picker.row = max(0, min(firstRecovery+len(recoveries)-1, picker.row+1))
		case "enter":
			if picker.row < len(picker.choices) && len(files) < api.ReviewAttachmentCount {
				if picker.choices[picker.row] == "window" {
					return p.pickWindow(picker)
				}
				if picker.choices[picker.row] == "clipboard" {
					picker.loading = true
					p.notice = "reading clipboard image…"
					return func() tea.Msg { return p.pickClipboardImages(picker) }
				}
				picker.mime = picker.choices[picker.row]
			} else if index := picker.row - firstRecovery; index >= 0 && index < len(recoveries) {
				p.removeQueuedAttachments(recoveries[index], true)
				picker.row = max(0, min(picker.row, len(picker.choices)+len(files)+len(p.pickerRecoveries(picker))-1))
			}
		case "delete", "x":
			if index := picker.row - len(picker.choices); index >= 0 && index < len(files) {
				remaining := slices.Delete(slices.Clone(files), index, index+1)
				if p.setPickerFiles(picker, remaining) {
					p.releaseAttachment(files[index])
					files = remaining
					picker.row = max(0, min(picker.row, len(picker.choices)+len(files)+len(recoveries)-1))
				}
			} else if index := picker.row - firstRecovery; index >= 0 && index < len(recoveries) {
				p.removeQueuedAttachments(recoveries[index], false)
				picker.row = max(0, min(picker.row, firstRecovery+len(p.pickerRecoveries(picker))-1))
			}
		}
		return nil
	}
	switch key.String() {
	case "backspace":
		_, width := utf8.DecodeLastRuneInString(picker.path)
		picker.path = picker.path[:len(picker.path)-width]
	case "enter":
		if picker.path == "" {
			return nil
		}
		path, err := filepath.Abs(picker.path)
		if err != nil {
			p.notice = "could not resolve local attachment path"
			return nil
		}
		mime := picker.mime
		_, kind := passageAttachmentType(mime)
		picker.loading = true
		p.notice = "reading attachment…"
		return func() tea.Msg {
			picked := passageAttachmentPicked{view: p, picker: picker}
			var file *fleetclient.ReviewAttachmentFile
			var err error
			if picker.question != nil {
				file, err = fleetclient.OpenQuestionAttachment(path)
			} else {
				file, err = fleetclient.OpenReviewAttachment(path, kind)
			}
			if err != nil {
				picked.err = fmt.Errorf("could not read %s", filepath.Base(path))
				return picked
			}
			defer file.Close()
			if picker.question != nil || kind == "file" && picker.queue == nil {
				part := passageAttachment{CacheID: newUUID(), Descriptor: file.Descriptor}
				picked.files = []passageAttachment{part}
				sealed, err := file.Snapshot(p.attachmentPath(part))
				if err != nil {
					picked.err = fmt.Errorf("could not preserve %s", filepath.Base(path))
				} else {
					_ = sealed.Close()
				}
				return picked
			}
			if file.Descriptor.MediaType != mime {
				picked.err = fmt.Errorf("file is %s", file.Descriptor.MediaType)
				return picked
			}
			picked.files = []passageAttachment{{Path: path, Descriptor: file.Descriptor}}
			return picked
		}
	default:
		if !strings.ContainsAny(key.Text, "\x00\r\n") {
			picker.path += key.Text
		}
	}
	return nil
}

func (p *passageView) acceptAttachment(event passageAttachmentPicked) {
	discard := func() {
		for _, file := range event.files {
			event.view.releaseAttachment(file)
		}
	}
	if event.view != p || p.attachmentPicker != event.picker {
		discard()
		return
	}
	picker := event.picker
	picker.loading = false
	picker.cancelCapture = nil
	if event.captureTarget != nil && (p.latest.Target == nil || *p.latest.Target != *event.captureTarget || p.latest.Epoch != event.epoch) {
		discard()
		p.notice = "conversation changed during window selection"
		return
	}
	if event.err != nil {
		discard()
		p.notice = event.err.Error()
		return
	}
	if picker.question != nil {
		if p.answer != picker.question || !p.questionAllowsFiles() {
			discard()
			p.notice = "question changed · review it again"
			return
		}
		if !p.questionFilesFit(event.files) {
			discard()
			p.notice = "question file limit reached"
			return
		}
	} else if picker.queue != nil {
		if !p.queueFormCurrent(picker.queue) || !p.attachmentsFit("queue", picker.queue.queueFiles(append(slices.Clone(picker.queue.queue.added), event.files...))) {
			discard()
			p.notice = "these files do not fit this queued message"
			return
		}
	} else if p.latest.Target == nil || !slices.Contains(p.composerAttachmentTypes(), event.files[0].Descriptor.MediaType) {
		discard()
		p.notice = "attachment type became unavailable"
		return
	}
	files := slices.Clone(p.pickerFiles(picker))
	for _, file := range event.files {
		if event.pasted {
			ext := filepath.Ext(file.Descriptor.Name)
			for i := 2; slices.ContainsFunc(files, func(prior passageAttachment) bool { return prior.Descriptor.Name == file.Descriptor.Name }); i++ {
				file.Descriptor.Name = fmt.Sprintf("pasted-image-%d%s", i, ext)
			}
		}
		files = append(files, file)
	}
	if picker.question == nil && picker.queue == nil {
		problem := api.ReviewAttachmentLimitError(p.latest.Target.Foreground.Provider, attachmentDescriptors(files))
		if problem == "" && !p.attachmentsFit("direct", files) && !p.attachmentsFit("queue", files) {
			problem = "these attachments do not fit an available send mode"
		}
		if problem != "" {
			discard()
			p.notice = problem
			return
		}
	}
	if !p.setPickerFiles(picker, files) {
		discard()
		return
	}
	picker.mime, picker.path = "", ""
	picker.row = len(picker.choices) + len(files) - 1
	p.notice = ""
}

func (p *passageView) paintAttachments(stage func(int, string)) {
	picker := p.attachmentPicker
	if picker.question != nil {
		stage(2, "question files")
	} else {
		stage(2, "local attachments")
	}
	if picker.mime != "" {
		label, _ := passageAttachmentType(picker.mime)
		stage(3, label+" · local file path")
		path := displaytext.SingleLine(picker.path)
		if width := ansi.StringWidth(path); width > p.textW-2 {
			path = ansi.TruncateLeft(path, width-p.textW+3, "…")
		}
		stage(4, "> "+path)
		stage(p.height-2, "enter adds file · esc back")
	} else {
		var rows []string
		for _, mime := range picker.choices {
			label, _ := passageAttachmentType(mime)
			if mime == "clipboard" {
				rows = append(rows, "paste clipboard image")
			} else if mime == "window" {
				rows = append(rows, "capture a window")
			} else {
				rows = append(rows, "add "+label)
			}
		}
		for i, file := range p.pickerFiles(picker) {
			rows = append(rows, fmt.Sprintf("%d. %s", i+1, attachmentLabel(file.Descriptor)))
		}
		for _, entry := range p.pickerRecoveries(picker) {
			var names []string
			for _, file := range entry.Files {
				names = append(names, attachmentLabel(file.Descriptor))
			}
			if len(entry.ThreadReferences) != 0 {
				names = append(names, fmt.Sprintf("%d thread references", len(entry.ThreadReferences)))
			}
			label := "restore " + strings.Join(names, " + ")
			if entry.Note != nil {
				label = "restore recalled note"
				if entry.Refused {
					label = "restore refused note"
				}
				if len(names) > 0 {
					label += " · " + strings.Join(names, " + ")
				}
			} else if entry.Recalled {
				label += " · recalled"
			}
			rows = append(rows, label)
		}
		visible := p.height - 6
		first := min(len(rows), max(0, picker.row-visible+1))
		for i, row := range rows[first:min(len(rows), first+visible)] {
			marker := "  "
			if first+i == picker.row {
				marker = "› "
			}
			stage(3+i, marker+displaytext.SingleLine(row))
		}
		stage(p.height-2, "↑↓ select · enter add · x remove · esc back to draft")
	}
	stage(p.height-1, displaytext.SingleLine(p.notice))
}

func (p *passageView) stageAttachments(id string, req *api.ReviewDeliveryRequest, files []passageAttachment) tea.Cmd {
	p.sending = true
	p.notice = "uploading attachments…"
	return func() tea.Msg {
		event := passageAttachmentsStaged{view: p, id: id, req: req, files: files, staged: slices.Clone(files)}
		for i, source := range files {
			if source.Source.Action != "" {
				if err := p.client.StageRecalledAttachment(p.ctx, req.Target, req.Epoch, id, i, source.Descriptor, source.Source); err != nil {
					event.err = fmt.Errorf("could not restore %s · %s", source.Descriptor.Name, reviewError(err))
					break
				}
				continue
			}
			file, err := fleetclient.OpenReviewAttachment(p.attachmentPath(source), source.Descriptor.Kind)
			if err != nil || !file.MatchDraft(source.Descriptor, source.CacheID != "") {
				if file != nil {
					_ = file.Close()
				}
				event.err = fmt.Errorf("attachment changed or unavailable · select %s again", source.Descriptor.Name)
				break
			}
			if req.Mode == "queue" && source.CacheID == "" {
				copy := passageAttachment{CacheID: newUUID(), Descriptor: source.Descriptor}
				event.staged[i] = copy
				sealed, err := file.Snapshot(p.attachmentPath(copy))
				_ = file.Close()
				if err != nil {
					event.err = fmt.Errorf("could not preserve %s for queue recovery", source.Descriptor.Name)
					break
				}
				file = sealed
			}
			err = p.client.UploadReviewAttachment(p.ctx, req.Target, req.Epoch, id, i, file)
			_ = file.Close()
			if err != nil {
				event.err = fmt.Errorf("could not upload %s · %s", source.Descriptor.Name, reviewError(err))
				break
			}
		}
		return event
	}
}

func (p *passageView) acceptStagedAttachments(event passageAttachmentsStaged) tea.Cmd {
	if event.view != p {
		return nil
	}
	p.sending = false
	discardCopies := func() {
		for i, file := range event.staged {
			if file.CacheID != event.files[i].CacheID {
				p.releaseAttachment(file)
			}
		}
	}
	if event.err != nil {
		p.notice = event.err.Error()
		discardCopies()
		return nil
	}
	req := event.req
	note := req.Scope == "note"
	if p.child != nil || p.note != note || p.deliveryArm != p.freshArm() || p.latest.Target == nil || *p.latest.Target != req.Target ||
		req.CompactBeforeSend != p.compactBeforeSend() ||
		p.latest.Epoch != req.Epoch || p.latest.CurrentRoot != req.ObservedRoot || !p.attachmentsFit(req.Mode, event.files) ||
		!slices.Equal(*p.composerAttachments(note), event.files) ||
		note && (!slices.EqualFunc(p.local.Note, req.Segments, passageSameSegment) ||
			!slices.Equal(matchingThreadReferences(p.local.Note, p.local.NoteThreads), req.ThreadReferences)) ||
		!note && (p.local.Dirty || p.local.Edit != nil || p.local.Revision != req.EditorRevision ||
			p.latest.Editor == nil || p.latest.Editor.Pending != "" || p.latest.Editor.Revision != req.EditorRevision) {
		p.notice = "conversation or draft changed during upload · send again"
		discardCopies()
		return nil
	}
	for _, file := range event.files {
		if err := file.stashUsable(p.latest.EnvironmentID, time.Now()); err != nil {
			p.notice = err.Error()
			discardCopies()
			return nil
		}
	}
	files := p.composerAttachments(note)
	*files = event.staged
	cmd := p.sendDelivery(event.id, req)
	if cmd == nil {
		*files = event.files
	}
	return cmd
}
