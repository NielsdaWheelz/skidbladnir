package sessionui

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

// The anchor belongs to one particular draft. A remote edit expires a local selection.
type composerSelection struct {
	owner        *[]api.ReviewSegment
	segments     []api.ReviewSegment
	anchor, head int
}

func (p *passageView) editorRange() (int, int) {
	current, caret := p.editorText()
	if s := p.selection; s != nil && s.owner == current && s.head == *caret && slices.EqualFunc(s.segments, *current, passageSameSegment) {
		return min(s.anchor, *caret), max(s.anchor, *caret)
	}
	p.selection = nil
	return *caret, *caret
}

func nextPasteName(sequence *int, used func(string) bool) string {
	for {
		*sequence++
		name := "pasted-text.txt"
		if *sequence > 1 {
			name = fmt.Sprintf("pasted-text-%d.txt", *sequence)
		}
		if !used(name) {
			return name
		}
	}
}

func (p *passageView) pastedTextFile(text, target string, existing []passageAttachment) passageAttachment {
	if p.pasteTarget != target {
		p.pasteTarget, p.pasteSequence = target, 0
	}
	name := nextPasteName(&p.pasteSequence, func(name string) bool {
		return slices.ContainsFunc(existing, func(f passageAttachment) bool { return strings.EqualFold(name, f.Descriptor.Name) })
	})
	return passageAttachment{CacheID: api.NewUUID(), Descriptor: api.ReviewAttachment{
		Kind: "file", MediaType: "application/octet-stream", Name: name, Length: len(text),
		SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(text))),
	}}
}

func (p *passageView) pasteComposer(text string, plain bool) tea.Cmd {
	current, _ := p.editorText()
	start, end := p.editorRange()
	if plain || text == "" || p.child != nil {
		return p.insertText(text)
	}
	left, _ := passageSplit(*current, start)
	_, right := passageSplit(*current, end)
	next := slices.Concat(left, []api.ReviewSegment{{Text: &text}}, right)
	authored := 0
	for _, segment := range next {
		if segment.Text != nil {
			authored += api.PromptTextLength(*segment.Text)
		} else {
			authored++ // A citation occupies one selection position.
		}
	}
	overflow := authored > api.PromptTextLimit || composerProblem(next) == promptLengthNotice
	if len(text) < 32<<10 && !overflow {
		return p.insertText(text)
	}

	files := p.composerAttachments(p.note)
	if current == &p.local.FollowUp || p.local.Delivery != nil || p.sending || p.local.Conflict ||
		len(text) > api.ReviewFileLimit || len(*files) >= api.ReviewAttachmentCount ||
		!slices.Contains(p.composerAttachmentTypes(), "application/octet-stream") {
		if overflow {
			p.notice = "pasted text exceeds the message limit · draft kept"
			return nil
		}
		return p.insertText(text)
	}
	target := "main"
	if p.note {
		target = "note"
	}
	part := p.pastedTextFile(text, target, *files)
	if err := privatefile.WriteFile(p.attachmentPath(part), []byte(text)); err != nil {
		p.notice = "could not save pasted text · draft kept"
		return nil
	}
	awaitingSend := !p.note && p.sendAfterEdit != nil
	previous := *files
	*files = append(slices.Clone(previous), part)
	var cmd tea.Cmd
	var saved bool
	if start == end {
		saved = p.persist()
	} else {
		cmd, saved = p.replaceEditor(start, end, nil)
	}
	if !saved {
		*files = previous
		// A directory sync error may follow a committed journal rename.
		// The next journal open prunes files it does not reference.
		return nil
	}
	p.selection = nil
	p.notice = "attached " + part.Descriptor.Name + " · ctrl+v before paste keeps text inline"
	if awaitingSend {
		p.sendAfterEdit = nil
		p.notice = "attached " + part.Descriptor.Name + " · draft changed before sending · send again"
	}
	return cmd
}

func (p *passageView) pasteAnswer(text string, plain bool) {
	if p.answerForm != nil {
		p.answerForm.insert(p.answerFormOffer(), text)
		return
	}
	message := p.answer.ResponseMode == "message"
	draft := p.questionDraft()
	value := draft.value(p.answerField)
	size := len(p.answerText)
	if message {
		size = len(value.Text)
	}
	if !plain && p.questionAllowsFiles() && (message || p.editingAnswerText() && !p.editingChoiceNote()) && text != "" &&
		(len(text) >= 32<<10 || size+len(text) > api.ReviewTextLimit) && len(text) <= api.QuestionFileLimit {
		part := p.pastedTextFile(text, p.answer.ID, draft.allFiles())
		if p.questionFilesFit([]passageAttachment{part}) {
			if err := privatefile.WriteFile(p.attachmentPath(part), []byte(text)); err != nil {
				p.notice = "could not save pasted text · answer kept"
				return
			}
			picker := passageAttachmentPicker{question: p.answer}
			if p.setPickerFiles(&picker, append(slices.Clone(value.Files), part)) {
				p.notice = "attached " + part.Descriptor.Name + " · ctrl+v before paste keeps text inline"
			}
			return
		}
	}
	if message {
		if p.messageQuestionWritable() {
			p.writeMessageQuestionText(draft, text)
		}
		return
	}
	previous := p.answerText
	p.insertAnswerText(text)
	if p.answer.AllowsAttachments && previous != p.answerText {
		d := p.questionDraft()
		d.Text = p.answerText
		if !p.saveQuestion(d) {
			p.answerText = previous
		}
	} else if text != "" && p.editingAnswerText() && previous == p.answerText {
		p.notice = "pasted text does not fit this answer"
	}
}
