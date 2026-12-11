package sessionui

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type passageQuestionDraft struct {
	Target api.ReviewTarget    `json:"target"`
	Epoch  string              `json:"epoch"`
	Prompt api.MessageQuestion `json:"prompt"`
	passageQuestionValue
	Fields []passageQuestionValue `json:"fields,omitempty"`
	Field  int                    `json:"field,omitempty"`
}

type passageQuestionValue struct {
	Files  []passageAttachment `json:"files,omitempty"`
	Text   string              `json:"text,omitempty"`
	Choice int                 `json:"choice"`
}

func (p *passageView) questionDraft() passageQuestionDraft {
	d := p.local.MessageDrafts[p.answer.ID]
	if d.Prompt.ID == p.answer.ID && sameAnswerConversation(d.Target, p.answerTarget) {
		d.Target, d.Epoch = p.answerTarget, p.answerEpoch
	} else {
		d = passageQuestionDraft{Target: p.answerTarget, Epoch: p.answerEpoch, Prompt: *p.answer}
		d.Choice = -1
	}
	if len(d.Fields) != len(p.answer.Fields) {
		d.Fields = make([]passageQuestionValue, len(p.answer.Fields))
		for i := range d.Fields {
			d.Fields[i].Choice = -1
		}
		d.Field = 0
	} else {
		d.Fields = slices.Clone(d.Fields)
	}
	return d
}

func (d *passageQuestionDraft) value(field int) *passageQuestionValue {
	if len(d.Fields) > 0 {
		return &d.Fields[field]
	}
	return &d.passageQuestionValue
}

func (d passageQuestionDraft) allFiles() []passageAttachment {
	files := slices.Clone(d.Files)
	for _, field := range d.Fields {
		files = append(files, field.Files...)
	}
	return files
}

func (p *passageView) saveQuestion(d passageQuestionDraft) bool {
	if p.local.MessageDrafts == nil {
		p.local.MessageDrafts = make(map[string]passageQuestionDraft)
	}
	previous, existed := p.local.MessageDrafts[d.Prompt.ID]
	p.local.MessageDrafts[d.Prompt.ID] = d
	if p.persist() {
		return true
	}
	if existed {
		p.local.MessageDrafts[d.Prompt.ID] = previous
	} else {
		delete(p.local.MessageDrafts, d.Prompt.ID)
	}
	return false
}

func (p *passageView) pruneQuestions() {
	if !p.workCurrent || !p.candidatePage() || p.latest.Target == nil || p.latest.Activity == "offline" {
		return
	}
	var expired []passageQuestionDraft
	for id, draft := range p.local.MessageDrafts {
		same := draft.Target == *p.latest.Target && draft.Epoch == p.latest.Epoch
		same = sameAnswerConversation(draft.Target, *p.latest.Target)
		if !same ||
			!slices.ContainsFunc(p.latest.Awaiting.MessageQuestions, func(q api.MessageQuestion) bool { return q.ID == id }) {
			expired = append(expired, draft)
		}
	}
	if len(expired) == 0 {
		return
	}
	previous := p.local.MessageDrafts
	p.local.MessageDrafts = maps.Clone(previous)
	for _, draft := range expired {
		delete(p.local.MessageDrafts, draft.Prompt.ID)
	}
	if !p.persist() {
		p.local.MessageDrafts = previous
		return
	}
	for _, draft := range expired {
		for _, file := range draft.allFiles() {
			p.releaseAttachment(file)
		}
	}
}

func (p *passageView) questionAllowsFiles() bool {
	return p.answer != nil && p.answerField < len(p.answer.Fields) &&
		p.messageQuestionWritable() && p.answer.Fields[p.answerField].AllowsAttachments
}

func (p *passageView) openMessageQuestionFiles() {
	picker := &passageAttachmentPicker{question: p.answer, choices: []string{"attach"}, imageReader: viewerImageReader()}
	if picker.imageReader != "" {
		picker.choices = append(picker.choices, "clipboard")
	}
	p.offerWindowCapture(picker)
	p.attachmentPicker = picker
}

func (p *passageView) questionFilesFit(adding []passageAttachment) bool {
	files, imageBytes := len(adding), 0
	for _, file := range adding {
		if file.Descriptor.Kind == "image" {
			imageBytes += file.Descriptor.Length
		}
	}
	for _, file := range p.questionDraft().allFiles() {
		files++
		if file.Descriptor.Kind == "image" {
			imageBytes += file.Descriptor.Length
		}
	}

	return files <= api.QuestionAttachmentCount && imageBytes <= api.QuestionImagesTotalLimit
}

type passageQuestionStaged struct {
	view    *passageView
	prompt  *api.MessageQuestion
	attempt passageAnswerAttempt
	draft   passageQuestionDraft
	err     error
}

func (p *passageView) stageQuestion(attempt passageAnswerAttempt, draft passageQuestionDraft) tea.Cmd {
	p.answerBusy = attempt.Answer.ActionID
	prompt := p.answer
	return func() tea.Msg {
		result := passageQuestionStaged{p, prompt, attempt, draft, nil}
		for i, part := range draft.allFiles() {
			// A prepared file may contain image bytes intentionally selected
			// as an ordinary file. Reopen with its chosen disposition.
			var file *fleetclient.ReviewAttachmentFile
			var err error
			if part.Descriptor.Kind == "file" {
				file, err = fleetclient.OpenReviewAttachment(p.attachmentPath(part), "file")
			} else {
				file, err = fleetclient.OpenQuestionAttachment(p.attachmentPath(part))
			}
			if err != nil {
				result.err = fmt.Errorf("could not open %s", part.Descriptor.Name)
				break
			}
			if !file.MatchDraft(part.Descriptor, true) {
				err = fmt.Errorf("selected file changed")
			} else {
				err = p.client.UploadAnswerAttachment(p.ctx, draft.Target, draft.Epoch, attempt.Answer.ActionID, i, api.AttachmentQuestion{Kind: api.AttachmentMessageQuestion, MessageQuestion: &api.MessageQuestionFile{ID: draft.Prompt.ID}}, file)
			}
			_ = file.Close()
			if err != nil {
				result.err = fmt.Errorf("could not attach %s · %s", part.Descriptor.Name, reviewError(err))
				break
			}
		}
		return result
	}
}

func (p *passageView) finishQuestionUpload(result passageQuestionStaged) tea.Cmd {
	if p.answerBusy != result.attempt.Answer.ActionID {
		return nil
	}
	p.answerBusy = ""
	if result.err != nil {
		p.fail(result.err.Error())
		return nil
	}
	if p.answer != result.prompt || !p.messageQuestionWritable() || !reflect.DeepEqual(result.draft, p.questionDraft()) {
		p.fail("question or draft changed during upload · review it again")
		return nil
	}
	return p.sendAnswer(result.attempt)
}

func questionFileNames(files []passageAttachment) string {
	names := make([]string, 0, len(files))
	for _, file := range files {
		names = append(names, file.Descriptor.Name+preparationLabel(file.Descriptor, file.SourceName, file.FileOnly))
	}
	return strings.Join(names, " · ")
}
