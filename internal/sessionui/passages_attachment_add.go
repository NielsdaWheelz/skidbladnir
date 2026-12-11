package sessionui

import (
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

// The same destination admits local file preparation and adopts its result.
type attachmentAdd struct {
	composer                                            *composerPin
	queueBase, queueText, queueModel, root, environment string
	prior                                               []passageAttachment
	routes                                              []fleetclient.AttachmentRoute
}

func (a attachmentAdd) current(p *passageView, picker *passageAttachmentPicker) bool {
	if !p.visible() || p.localUnavailable || p.local.Conflict || p.answer != nil {
		return false
	}
	if c := picker.queue; c != nil {
		if !p.queueFormCurrent(c) || c.queue.staging || c.queueBase != a.queueBase || c.form.text("text") != a.queueText ||
			c.form.text("model") != a.queueModel || p.latest.WorkspaceCWD != a.root || p.latest.EnvironmentID != a.environment {
			return false
		}
	} else if !a.composer.current(p) || p.work != nil || p.sending || picker.follow == nil && p.local.Delivery != nil {
		return false
	}
	if picker.follow != nil {
		scope, ok := p.currentFollowClipboardScope()
		if !ok || scope != *picker.follow {
			return false
		}
	}
	return slices.Equal(a.prior, p.selectedPickerFiles(picker)) &&
		slices.EqualFunc(a.routes, p.pickerAttachmentRoutes(picker), func(x, y fleetclient.AttachmentRoute) bool {
			return x.Provider == y.Provider && x.Operation == y.Operation && slices.Equal(x.Types, y.Types)
		})
}

func (p *passageView) askAttachmentAdd(picker *passageAttachmentPicker, kind string) {
	chooser := p.attachmentPicker
	routes := p.pickerAttachmentRoutes(picker)
	if len(routes) == 0 || p.latest.Epoch == "" || p.localUnavailable {
		p.fail("attachment destination unavailable")
		return
	}
	add := attachmentAdd{prior: slices.Clone(p.selectedPickerFiles(picker)), routes: routes}
	if c := picker.queue; c != nil {
		add.queueBase, add.queueText, add.queueModel = c.queueBase, c.form.text("text"), c.form.text("model")
		add.root, add.environment = p.latest.WorkspaceCWD, p.latest.EnvironmentID
	} else {
		pin := p.pinComposer()
		add.composer = &pin
	}
	var input *field
	var offer *pastedFileOffer
	var subject string
	var evidence []string
	q := &question{verb: "attach"}
	switch kind {
	case "attach":
		subject = "file"
		input = newBarField("")
		input.mode = textedit.Lines
		input.accept = func(s string) bool { return !strings.ContainsRune(s, 0) }
		q.slot = &slot{kind: textSlot, input: input, placeholder: "local path", hints: []key{{show: "ctrl+j", label: "another path"}}}
	case "pasted paths":
		offer = p.currentPastedFiles()
		if offer == nil {
			p.fail("draft changed · paste the paths again")
			return
		}
		paths := make([]string, len(offer.paths))
		for i, path := range offer.paths {
			paths[i] = strconv.Quote(path)
		}
		subject, evidence = "pasted files", []string{strings.Join(paths, " · ")}
	case "clipboard":
		subject = "clipboard image"
	case "window":
		subject = "window image"
	default:
		return
	}
	q.check = func(*model) barFacts {
		if p.attachmentPicker != chooser || picker.loading || !add.current(p, picker) ||
			offer != nil && p.currentPastedFiles() != offer {
			return barFacts{ended: statusFailure{"attachment destination changed · choose again"}}
		}
		facts := barFacts{subject: subject, evidence: evidence, grant: p.latest.Epoch}
		count := 1
		if input != nil {
			count = len(selectedFilePaths(input.text()))
		} else if offer != nil {
			count = len(offer.paths)
		}
		if count == 0 {
			facts.why = "enter a local file path"
		} else if len(add.prior)+count > api.ReviewAttachmentCount {
			facts.why = "up to 100 attachments per message"
		}
		return facts
	}
	q.perform = func(m *model) tea.Cmd {
		m.status.begin()
		p.sendAfterEdit = nil
		p.attachmentPicker, picker.add, picker.paste = picker, &add, offer
		switch kind {
		case "attach":
			return p.preparePaths(picker, selectedFilePaths(input.text()))
		case "pasted paths":
			return p.preparePaths(picker, offer.paths)
		case "clipboard":
			return p.readPickerImage(picker)
		case "window":
			return p.pickWindow(picker)
		}
		return nil
	}
	p.askInBar(q)
}
