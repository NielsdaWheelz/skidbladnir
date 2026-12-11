package sessionui

import (
	"context"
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
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

type passageAttachment struct {
	SourceName       string                     `json:"sourceName,omitempty"`
	FileOnly         bool                       `json:"fileOnly,omitempty"`
	StashEnvironment string                     `json:"stashEnvironment,omitempty"`
	StashExpires     int64                      `json:"stashExpires,omitempty"`
	Source           api.ReviewAttachmentSource `json:"source,omitzero"`
	Path             string                     `json:"path,omitempty"`
	CacheID          string                     `json:"cacheId,omitempty"`
	Descriptor       api.ReviewAttachment       `json:"descriptor"`
}

type passageAttachmentPicker struct {
	child         *passageChild
	queue         *passageWorkConfirmation
	question      *api.MessageQuestion
	follow        *followClipboardScope
	imageReader   string
	windowPicker  string
	cancelCapture context.CancelFunc
	paste         *pastedFileOffer
	add           *attachmentAdd
	note          bool
	row           int
	mime          string
	path          field
	loading       bool
	clipboardOnly bool
	choices       []string
}

// A follow-up can end and another begin in the same conversation while
// the clipboard reader is running. Pin the particular original delivery
// or worker claim whose completion will promote these files.
type followClipboardScope struct {
	editor, pending, delivery string
	revision, waiting         int64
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
	if p.attachmentPicker != nil && p.attachmentPicker.loading || p.child != nil && p.child.phase == childPasting {
		return // A selected snapshot can still be on its way to this draft.
	}
	entries, _ := os.ReadDir(p.attachmentCache())
	if len(entries) == 0 {
		return
	}
	var retained = make(map[string]bool)
	for _, files := range [][]passageAttachment{p.local.MainAttachments, p.local.NoteAttachments, p.local.FollowAttachments} {
		for _, file := range files {
			if file.StashExpires != 0 && file.StashExpires <= time.Now().Unix() {
				continue
			}
			retained[file.CacheID] = true
		}
	}
	for _, draft := range []*passageChildDraft{p.local.Child, p.local.LastChild} {
		if draft != nil {
			for _, file := range draft.Files {
				retained[file.CacheID] = true
			}
		}
	}
	if edit := p.local.Edit; edit != nil {
		for _, file := range edit.Files {
			retained[file.CacheID] = true
		}
	}
	for _, draft := range p.local.MessageDrafts {
		for _, file := range draft.allFiles() {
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
	if picker.child != nil {
		return picker.child.Files
	}
	if picker.queue != nil {
		return picker.queue.queue.added
	}
	if picker.question != nil {
		d := p.questionDraft()
		return d.value(p.answerField).Files
	}
	if picker.follow != nil {
		return p.local.FollowAttachments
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
		v := d.value(p.answerField)
		v.Files = files
		if !p.saveQuestion(d) {
			return false
		}
		return true
	}
	existing := p.composerAttachments(picker.note)
	if picker.child != nil {
		if p.child != picker.child || !picker.child.editable() {
			return false
		}
		existing = &picker.child.Files
	}
	if picker.follow != nil {
		existing = &p.local.FollowAttachments
	}
	previous := *existing
	*existing = files
	if p.persist() {
		return true
	}
	*existing = previous
	return false
}

func (p *passageView) pickerRecoveries(picker *passageAttachmentPicker) []passageQueuedAttachments {
	if picker.child != nil || picker.question != nil || picker.queue != nil {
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
	return p.composerAttachmentTypesFor(*p.composerAttachments(p.note))
}

func (p *passageView) composerAttachmentTypesFor(files []passageAttachment) []string {
	var types []string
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
	route := fleetclient.AttachmentRoute{
		Provider:  p.latest.Target.Foreground.Provider,
		Operation: api.ReviewAttachmentOperation(mode, p.latest.CurrentRoot, p.freshArm().id != ""),
		Types:     p.attachmentTypes(mode),
	}
	return attachmentRouteFits(route, attachmentDescriptors(files))
}

func attachmentRouteFits(route fleetclient.AttachmentRoute, parts []api.ReviewAttachment) bool {
	if api.ReviewAttachmentLimitError(route.Provider, parts) != "" ||
		!api.ReviewAttachmentFitsFrame(route.Provider, route.Operation, parts) {
		return false
	}
	for _, part := range parts {
		if !slices.Contains(route.Types, part.MediaType) {
			return false
		}
	}
	return true
}

func (p *passageView) followAttachmentRoutes() []fleetclient.AttachmentRoute {
	if !p.workCurrent || !p.candidatePage() || p.latest.Target == nil {
		return nil
	}
	var routes []fleetclient.AttachmentRoute
	for _, operation := range []string{"send", "queue"} {
		if types := p.latest.AttachmentTypes[operation]; len(types) != 0 {
			routes = append(routes, fleetclient.AttachmentRoute{Provider: p.latest.Target.Foreground.Provider, Operation: operation, Types: types})
		}
	}
	return routes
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

func selectedFilePaths(input string) []string {
	var paths []string
	for _, path := range strings.Split(strings.ReplaceAll(input, "\r\n", "\n"), "\n") {
		if path != "" {
			paths = append(paths, path)
		}
	}
	return paths
}

func (p *passageView) pickerAttachmentRoutes(picker *passageAttachmentPicker) []fleetclient.AttachmentRoute {
	if p.latest.Target == nil {
		return nil
	}
	if picker.follow != nil {
		return p.followAttachmentRoutes()
	}
	modes := []string{"direct", "queue"}
	if picker.queue != nil {
		modes = []string{"queue"}
	}
	var routes []fleetclient.AttachmentRoute
	for _, mode := range modes {
		types := p.attachmentTypes(mode)
		if len(types) > 0 {
			routes = append(routes, fleetclient.AttachmentRoute{Provider: p.latest.Target.Foreground.Provider, Operation: api.ReviewAttachmentOperation(mode, p.latest.CurrentRoot, p.freshArm().id != ""), Types: types})
		}
	}
	return routes
}

func (p *passageView) pickerPrevious(picker *passageAttachmentPicker) []api.ReviewAttachment {
	files := p.pickerFiles(picker)
	if picker.question != nil {
		d := p.questionDraft()
		files = d.allFiles()
	}
	if picker.queue != nil {
		files = picker.queue.queueFiles(files)
	}
	return attachmentDescriptors(files)
}

func selectionLabel(a api.ReviewAttachment, source string, fileOnly bool) string {
	return attachmentLabel(a) + preparationLabel(a, source, fileOnly)
}

func preparationLabel(a api.ReviewAttachment, source string, fileOnly bool) string {
	if fileOnly {
		return " · file only"
	}
	if source != "" {
		label := " · prepared as " + strings.TrimPrefix(a.MediaType, "image/")
		if source != a.Name {
			label += " from " + source
		}
		return label
	}
	return ""
}

func (p *passageView) openAttachmentPicker() {
	p.browser.status.begin()
	if child := p.child; child != nil {
		if child.editable() {
			p.attachmentPicker = &passageAttachmentPicker{child: child}
		}
		return
	}
	if p.local.Delivery != nil || p.sending {
		p.fail("check pending delivery before changing attachments")
		return
	}
	types := p.composerAttachmentTypes()
	if len(types) == 0 && len(*p.composerAttachments(p.note)) == 0 && len(p.attachmentRecoveries(p.note)) == 0 {
		p.fail("attachments unavailable in this conversation")
		return
	}
	p.sendAfterEdit = nil

	p.attachmentPicker = &passageAttachmentPicker{note: p.note}
	if len(types) > 0 {
		p.attachmentPicker.choices = []string{"attach"}
		if p.currentPastedFiles() != nil {
			p.attachmentPicker.choices = append([]string{"pasted paths"}, p.attachmentPicker.choices...)
		}
	}
	p.offerWindowCapture(p.attachmentPicker)
}

func (p *passageView) currentFollowClipboardScope() (followClipboardScope, bool) {
	editor := p.latest.Editor
	if !p.visible() || !p.workCurrent || !p.candidatePage() || p.latest.Target == nil || editor == nil ||
		p.journal == "" || p.localUnavailable || p.local.Conflict || p.focus != passageEditor ||
		p.answer != nil || p.work != nil || p.child != nil || p.activeComposer().segments != &p.local.FollowUp ||
		editor.ID == "" || editor.Revision <= 0 ||
		(editor.Pending == "" && p.local.DeliveryID == "" && p.local.WaitRevision == 0) {
		return followClipboardScope{}, false
	}
	return followClipboardScope{
		editor: editor.ID, pending: editor.Pending, delivery: p.local.DeliveryID,
		revision: editor.Revision, waiting: p.local.WaitRevision,
	}, true
}

func (p *passageView) pasteClipboardImage() tea.Cmd {
	reader := viewerImageReader()
	if reader == "" {
		p.fail("paste a clipboard image from a local desktop window")
		return nil
	}
	picker := &passageAttachmentPicker{question: p.answer, note: p.note, imageReader: reader, clipboardOnly: true}
	switch {
	case p.answer == nil && p.activeComposer().segments == &p.local.FollowUp:
		scope, ok := p.currentFollowClipboardScope()
		if !ok || len(p.followAttachmentRoutes()) == 0 {
			p.fail("image attachments unavailable here")
			return nil
		}
		picker.follow = &scope
	case p.latest.Target == nil || p.answer == nil && (p.local.Delivery != nil || p.sending || len(p.composerAttachmentTypes()) == 0) ||
		p.answer != nil && (!p.questionAllowsFiles() || p.answerBusy != ""):
		p.fail("image attachments unavailable here")
		return nil
	}
	if picker.question == nil {
		p.askAttachmentAdd(picker, "clipboard")
		return nil
	}
	p.sendAfterEdit = nil
	p.attachmentPicker = picker
	return p.readPickerImage(picker)
}

func (p *passageView) readPickerImage(picker *passageAttachmentPicker) tea.Cmd {
	if p.latest.Target == nil || len(p.pickerFiles(picker)) >= api.ReviewAttachmentCount {
		p.fail("attachment destination unavailable or full")
		if picker.clipboardOnly {
			p.attachmentPicker = nil
		}
		return nil
	}
	picker.loading = true
	routes, prior := p.pickerAttachmentRoutes(picker), p.pickerPrevious(picker)
	target, epoch := *p.latest.Target, p.latest.Epoch
	return func() tea.Msg { return p.pickClipboardImages(picker, target, epoch, routes, prior) }
}

func (p *passageView) attachmentKey(key tea.KeyPressMsg) tea.Cmd {
	picker := p.attachmentPicker
	if key.String() == "ctrl+c" && picker.loading && len(picker.path.doc) != 0 {
		p.receipt("esc closes")
		return nil
	}
	if picker.mime != "" && !picker.loading {
		switch key.String() {
		case "ctrl+c":
			if picker.path.clear() {
				p.browser.selectField(nil)
				p.receipt("cleared · cmd+z restores")
				return nil
			}
		case "esc":
			if picker.path.collapse() {
				return nil
			}
		}
	}
	if (key.String() == attachmentChord || key.String() == "esc" || key.String() == "ctrl+c") && picker.cancelCapture != nil {
		picker.cancelCapture()
	}
	if key.String() == attachmentChord || key.String() == "ctrl+c" {
		p.attachmentPicker = nil

		return nil
	}
	if key.String() == "esc" {
		if picker.mime != "" && !picker.loading {
			picker.mime, picker.path = "", field{}
		} else {
			p.attachmentPicker = nil
		}

		return nil
	}
	if picker.loading {
		return nil
	}
	if picker.question != nil && (p.answer != picker.question || !p.questionAllowsFiles()) {
		p.fail("question changed · review it again")
		return nil
	}
	files := p.pickerFiles(picker)
	if picker.mime == "" {
		selected := p.selectedPickerFiles(picker)
		recoveries := p.pickerRecoveries(picker)
		firstRecovery := len(picker.choices) + len(selected)
		switch key.String() {
		case "up":
			picker.row = max(0, picker.row-1)
		case "down":
			picker.row = max(0, min(firstRecovery+len(recoveries)-1, picker.row+1))
		case "enter":
			if picker.row < len(picker.choices) && len(files) < api.ReviewAttachmentCount {
				if picker.question == nil {
					p.askAttachmentAdd(picker, picker.choices[picker.row])
					return nil
				}
				if picker.choices[picker.row] == "window" {
					return p.pickWindow(picker)
				}
				if picker.choices[picker.row] == "clipboard" {
					return p.readPickerImage(picker)
				}
				picker.mime = picker.choices[picker.row]
				picker.path = newField("", textedit.Lines, func(s string) bool { return !strings.ContainsRune(s, 0) })
			} else if index := picker.row - len(picker.choices); index >= 0 && index < len(selected) {
				return p.previewAttachment(selected[index])
			} else if index := picker.row - firstRecovery; index >= 0 && index < len(recoveries) {
				p.removeQueuedAttachments(recoveries[index], true)
				picker.row = max(0, min(picker.row, firstRecovery+len(p.pickerRecoveries(picker))-1))
			}
		case "delete", "x":
			index := picker.row - len(picker.choices)
			if index >= 0 && index < len(selected) {
				localIndex := index - (len(selected) - len(files))
				if localIndex < 0 {
					picker.queue.form.set(fmt.Sprintf("keep%d", selected[index].Source.Index), "Remove")
				} else {
					if source := files[localIndex].Source; picker.queue == nil && picker.question == nil && !picker.note && source.Edit != "" {
						cmd, _ := p.saveDraftFiles(nil, &source, nil)
						return cmd
					}
					remaining := slices.Delete(slices.Clone(files), localIndex, localIndex+1)
					if !p.setPickerFiles(picker, remaining) {
						return nil
					}
					p.releaseAttachment(files[localIndex])
				}
				picker.row = max(0, min(picker.row, firstRecovery+len(recoveries)-2))
			} else if index := picker.row - firstRecovery; index >= 0 && index < len(recoveries) {
				p.removeQueuedAttachments(recoveries[index], false)
				picker.row = max(0, min(picker.row, firstRecovery+len(p.pickerRecoveries(picker))-1))
			}
		}
		return nil
	}
	if key.String() == "enter" && picker.path.text() != "" {
		return p.preparePaths(picker, selectedFilePaths(picker.path.text()))
	}
	return p.browser.fieldEffect(&picker.path, picker.path.key(tea.Key(key)))
}

func (p *passageView) preparePaths(picker *passageAttachmentPicker, paths []string) tea.Cmd {
	prior := p.pickerPrevious(picker)
	if len(paths) == 0 || len(prior)+len(paths) > api.ReviewAttachmentCount {
		p.fail("up to 100 attachments per message")
		return nil
	}
	routes := p.pickerAttachmentRoutes(picker)
	if len(routes) == 0 {
		p.fail("attachments unavailable in this conversation")
		return nil
	}
	ctx, cancel := context.WithCancel(p.ctx)
	picker.loading, picker.cancelCapture = true, cancel
	target, epoch, cache := *p.latest.Target, p.latest.Epoch, p.attachmentCache()
	return func() tea.Msg {
		defer cancel()
		picked := passageAttachmentPicked{view: p, picker: picker, captureTarget: &target, epoch: epoch}
		for _, path := range paths {
			if picked.err = ctx.Err(); picked.err != nil {
				break
			}
			file, err := fleetclient.PrepareReviewAttachment(ctx, path, routes, prior)
			if err != nil {
				picked.err = fmt.Errorf("%s · %w", filepath.Base(path), err)
				break
			}
			part := passageAttachment{CacheID: newUUID(), Descriptor: file.Descriptor, SourceName: file.SourceName, FileOnly: file.FileOnly}
			sealed, err := file.Snapshot(filepath.Join(cache, part.CacheID))
			file.Close()
			if err != nil {
				picked.err = fmt.Errorf("could not preserve %s", filepath.Base(path))
				break
			}
			sealed.Close()
			picked.files = append(picked.files, part)
			prior = append(prior, part.Descriptor)
		}
		return picked
	}
}

func (p *passageView) acceptAttachment(event passageAttachmentPicked) tea.Cmd {
	discard := func() {
		for _, file := range event.files {
			event.view.releaseAttachment(file)
		}
	}
	if event.view != p || p.attachmentPicker != event.picker {
		discard()
		return nil
	}
	picker := event.picker
	if picker.clipboardOnly {
		defer func() { p.attachmentPicker = nil }()
	}
	offer := picker.paste
	picker.paste = nil
	picker.loading = false
	picker.cancelCapture = nil
	if add := picker.add; add != nil {
		picker.add = nil
		if p.activeOverlay() != attachmentPickerOverlay || !add.current(p, picker) {
			discard()
			p.fail("attachment destination changed · files kept out of draft")
			return nil
		}
	}
	if event.captureTarget != nil && (p.latest.Target == nil || *p.latest.Target != *event.captureTarget || p.latest.Epoch != event.epoch) {
		discard()
		p.fail("conversation changed during attachment selection")
		return nil
	}
	if picker.follow != nil {
		scope, ok := p.currentFollowClipboardScope()
		if !ok || scope != *picker.follow || event.captureTarget == nil {
			discard()
			p.fail("follow-up changed during clipboard read")
			return nil
		}
	}
	if event.err != nil {
		discard()
		p.fail(event.err.Error())
		return nil
	}
	if len(event.files) == 0 {
		p.fail("no attachments were prepared")
		return nil
	}
	if picker.question != nil {
		if p.answer != picker.question || !p.questionAllowsFiles() {
			discard()
			p.fail("question changed · review it again")
			return nil
		}
		if !p.questionFilesFit(event.files) {
			discard()
			p.fail("question file limit reached")
			return nil
		}
	} else if picker.queue != nil {
		if !p.queueFormCurrent(picker.queue) || !p.attachmentsFit("queue", picker.queue.queueFiles(append(slices.Clone(picker.queue.queue.added), event.files...))) {
			discard()
			p.fail("these files do not fit this queued message")
			return nil
		}
	} else if picker.follow == nil && (p.latest.Target == nil || !slices.Contains(p.composerAttachmentTypes(), event.files[0].Descriptor.MediaType)) {
		discard()
		p.fail("attachment type became unavailable")
		return nil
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
	if picker.follow != nil {
		parts := attachmentDescriptors(files)
		if !slices.ContainsFunc(p.followAttachmentRoutes(), func(route fleetclient.AttachmentRoute) bool {
			return attachmentRouteFits(route, parts)
		}) {
			discard()
			p.fail("clipboard attachments do not fit a follow-up send")
			return nil
		}
		// A failed directory sync can follow the journal rename. Leave the
		// copy for the journal's normal prune to decide whether it owns it.
		p.setPickerFiles(picker, files)
		return nil
	}
	if picker.question == nil && picker.queue == nil {
		problem := api.ReviewAttachmentLimitError(p.latest.Target.Foreground.Provider, attachmentDescriptors(files))
		if problem == "" && !p.attachmentsFit("direct", files) && !p.attachmentsFit("queue", files) {
			problem = "these attachments do not fit an available send mode"
		}
		if problem != "" {
			discard()
			p.fail(problem)
			return nil
		}
	}
	if offer != nil {
		if !p.visible() || p.currentPastedFiles() != offer {
			discard()
			p.attachmentPicker = nil
			p.fail("draft changed · files kept out of draft")
			return nil
		}
	}
	if picker.queue == nil && picker.question == nil && !picker.note && p.child == nil && p.candidatePage() {
		var change *passageEditRange
		if offer != nil {
			change = &offer.change
		}
		cmd, saved := p.saveDraftFiles(files[len(files)-len(event.files):], nil, change)
		if !saved {
			discard()
			return nil
		}
		p.pastedFiles, p.attachmentPicker = nil, nil
		return cmd
	}
	if offer != nil {
		if change := offer.change; change.start != change.end || len(change.segments) > 0 {
			// Journal the prepared files and removal of their literal paths together.
			dest := p.composerAttachments(picker.note)
			previous := *dest
			*dest = files
			cmd, saved := p.replaceEditor(change.start, change.end, change.segments)
			if !saved {
				*dest = previous
				discard()
				return nil
			}
			p.pastedFiles, p.attachmentPicker = nil, nil
			return cmd
		}
	}
	if !p.setPickerFiles(picker, files) {
		discard()
		return nil
	}
	picker.mime, picker.path = "", field{}
	picker.row = len(picker.choices) + len(p.selectedPickerFiles(picker)) - 1

	if offer != nil {
		p.pastedFiles, p.attachmentPicker = nil, nil
	}
	return nil
}

func (p *passageView) saveDraftFiles(files []passageAttachment, remove *api.ReviewAttachmentSource, change *passageEditRange) (tea.Cmd, bool) {
	local, page := &p.local, p.latest
	if page.Editor == nil || page.Target == nil || page.Epoch == "" || page.Editor.Pending != "" ||
		page.Editor.ID != local.ID || page.Editor.Revision != local.Revision ||
		local.Edit != nil || local.Conflict || local.Delivery != nil || p.sending || p.editing {
		p.fail("finish the current draft edit or send before changing files")
		return nil, false
	}
	previous := *local
	if change != nil {
		left, _ := textedit.SplitSegments(local.Draft, change.start)
		_, right := textedit.SplitSegments(local.Draft, change.end)
		left = textedit.JoinSegments(append(left, change.segments...))
		next := textedit.JoinSegments(append(slices.Clone(left), right...))
		if problem := composerProblem(next); problem != "" {
			p.fail(problem)
			return nil, false
		}
		local.Draft, local.Caret = next, textedit.SegmentsSize(left)
	}
	edit := p.newLocalEdit(false)
	edit.Files, edit.Request.RemoveAttachment = files, remove
	if !local.Dirty && change == nil {
		edit.Request.Start, edit.Request.End, edit.Request.Caret = 0, 0, 0
	}
	if len(files) != 0 {
		edit.Request.Attach = &api.ReviewEditorUpload{Upload: newUUID(), Files: attachmentDescriptors(files)}
	}
	local.Edit, local.Dirty = edit, true
	if !p.persist() {
		*local = previous
		return nil, false
	}
	return p.flushEditor(), true
}

func (p *passageView) paintAttachmentPath(stage func(int, string)) {
	picker := p.attachmentPicker
	stage(2, picker.title())
	stage(3, "local file paths · one per line")
	p.paintReaderField(stage, 4, "> ", &picker.path, min(6, max(1, p.height-7)), !picker.loading)
	p.keysPaint.words = "enter attach · esc back"
}

func (picker *passageAttachmentPicker) title() string {
	if picker.question != nil {
		return "question files"
	}
	return "local attachments"
}

func (p *passageView) attachmentPage() (pageContent, string) {
	picker := p.attachmentPicker
	var rows []string
	for _, mime := range picker.choices {
		if mime == "pasted paths" {
			rows = append(rows, "attach pasted files")
		} else if mime == "clipboard" {
			rows = append(rows, "paste clipboard image")
		} else if mime == "window" {
			rows = append(rows, "capture a window")
		} else {
			rows = append(rows, "attach file")
		}
	}
	selected := p.selectedPickerFiles(picker)
	for i, file := range selected {
		rows = append(rows, fmt.Sprintf("%d. %s", i+1, selectionLabel(file.Descriptor, file.SourceName, file.FileOnly)))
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
	help := "enter add · esc back"
	if row := picker.row - len(picker.choices); row >= 0 && row < len(selected) {
		help = "enter preview · x remove · esc back"
	} else if row >= len(selected) && len(rows) > picker.row {
		help = "enter restore · x discard · esc back"
	}
	for i := range rows {
		rows[i] = displaytext.SingleLine(rows[i])
	}
	return pageContent{title: picker.title(), empty: "no attachments", rows: pageTextRows(rows)}, help
}

func (p *passageView) stageAttachments(id string, req *api.ReviewDeliveryRequest, files []passageAttachment) tea.Cmd {
	p.sending = true
	return func() tea.Msg {
		staged, err := p.uploadAttachments(req.Target, req.Epoch, id, files, req.Mode == "queue")
		return passageAttachmentsStaged{view: p, id: id, req: req, files: files, staged: staged, err: err}
	}
}

func (p *passageView) uploadAttachments(target api.ReviewTarget, epoch, id string, files []passageAttachment, queue bool) ([]passageAttachment, error) {
	staged := slices.Clone(files)
	for i, source := range files {
		if source.Source.Action != "" {
			if err := p.client.StageRecalledAttachment(p.ctx, target, epoch, id, i, source.Descriptor, source.Source); err != nil {
				return staged, fmt.Errorf("could not restore %s · %s", source.Descriptor.Name, reviewError(err))
			}
			continue
		}
		file, err := fleetclient.OpenReviewAttachment(p.attachmentPath(source), source.Descriptor.Kind)
		if err != nil || !file.MatchDraft(source.Descriptor, source.CacheID != "") {
			if file != nil {
				_ = file.Close()
			}
			return staged, fmt.Errorf("attachment changed or unavailable · select %s again", source.Descriptor.Name)
		}
		if queue && source.CacheID == "" {
			copy := source
			copy.CacheID = newUUID()
			staged[i] = copy
			sealed, err := file.Snapshot(p.attachmentPath(copy))
			_ = file.Close()
			if err != nil {
				return staged, fmt.Errorf("could not preserve %s for queue recovery", source.Descriptor.Name)
			}
			file = sealed
		}
		err = p.client.UploadReviewAttachment(p.ctx, target, epoch, id, i, file)
		_ = file.Close()
		if err != nil {
			return staged, fmt.Errorf("could not upload %s · %s", source.Descriptor.Name, reviewError(err))
		}
	}
	return staged, nil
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
		p.fail(event.err.Error())
		discardCopies()
		return nil
	}
	req := event.req
	note := req.Scope == "note"
	contract, ready := p.composerContract().(contractReady)
	if !ready || !contract.stillDelivers(req.Mode, req.CompactBeforeSend) ||
		p.note != note || p.deliveryArm != p.freshArm() || p.latest.Target == nil || *p.latest.Target != req.Target ||
		p.latest.Epoch != req.Epoch || p.latest.CurrentRoot != req.ObservedRoot ||
		!slices.Equal(*p.composerAttachments(note), event.files) ||
		note && (!slices.EqualFunc(p.local.Note, req.Segments, textedit.SameSegment) ||
			!slices.Equal(matchingThreadReferences(p.local.Note, p.local.NoteThreads), req.ThreadReferences)) ||
		!note && (p.local.Dirty || p.local.Edit != nil || p.local.Revision != req.EditorRevision ||
			p.latest.Editor == nil || p.latest.Editor.Pending != "" || p.latest.Editor.Revision != req.EditorRevision) {
		p.fail("conversation or draft changed during upload · send again")
		discardCopies()
		return nil
	}
	files := p.composerAttachments(note)
	*files = event.staged
	cmd := p.sendDelivery(event.id, req, p.browser.status.operation)
	if cmd == nil {
		*files = event.files
	}
	return cmd
}
