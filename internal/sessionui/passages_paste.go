package sessionui

import (
	"crypto/sha256"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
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

// A path offered as an attachment still belongs to the literal draft. Only
// replace it after every local file is prepared for that same draft and writer.
type pastedFileOffer struct {
	owner  *[]api.ReviewSegment
	draft  []api.ReviewSegment
	change passageEditRange
	paths  []string
	target api.ReviewTarget
	epoch  string
}

func (p *passageView) currentPastedFiles() *pastedFileOffer {
	f := p.pastedFiles
	if f == nil {
		return nil
	}
	owner, _ := p.editorText()
	if owner != f.owner || p.latest.Target == nil || *p.latest.Target != f.target || p.latest.Epoch != f.epoch ||
		p.local.Conflict || p.local.Delivery != nil || p.sending || !slices.EqualFunc(*owner, f.draft, passageSameSegment) {
		return nil
	}
	return f
}

// A local file URI list carries the paths, including escaped spaces. An
// ordinary path paste has no drop metadata. Decode quoting, never a shell.
func pastedPaths(text string) (paths []string, kept string, uriList bool) {
	if !strings.Contains(text, "/") || strings.ContainsRune(text, 0) {
		return nil, text, false
	}
	if strings.HasPrefix(strings.TrimSpace(text), "file://") {
		for line := range strings.SplitSeq(strings.TrimSpace(text), "\n") {
			u, err := url.Parse(strings.TrimSuffix(line, "\r"))
			if err != nil || u.Scheme != "file" || u.Opaque != "" || (u.Host != "" && !strings.EqualFold(u.Host, "localhost")) ||
				u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || !filepath.IsAbs(u.Path) || strings.ContainsRune(u.Path, 0) {
				return nil, text, false
			}
			paths = append(paths, u.Path)
		}
		// A single URL copied from prose remains a text choice.
		return paths, "", strings.Contains(text, "\n")
	}
	var rest strings.Builder
	last := 0
	for i := 0; i < len(text); {
		if strings.ContainsRune(" \r\n\t", rune(text[i])) {
			i++
			continue
		}
		start := i
		var word strings.Builder
		var quote byte
		for i < len(text) {
			c := text[i]
			if quote == 0 && strings.ContainsRune(" \r\n\t", rune(c)) {
				break
			}
			i++
			switch {
			case c == quote:
				quote = 0
			case quote == 0 && (c == '\'' || c == '"'):
				quote = c
			case c == '\\' && quote != '\'':
				if i == len(text) {
					return nil, text, false
				}
				// In double quotes only shell-special characters lose the backslash.
				if quote == '"' && !strings.ContainsRune("\\\"$`", rune(text[i])) {
					word.WriteByte(c)
				} else {
					word.WriteByte(text[i])
					i++
				}
			default:
				word.WriteByte(c)
			}
		}
		if quote != 0 {
			return nil, text, false
		}
		path := word.String()
		if strings.HasPrefix(path, "~/") {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, text, false
			}
			path = filepath.Join(home, path[2:])
		}
		if !filepath.IsAbs(path) && !strings.HasPrefix(path, "./") && !strings.HasPrefix(path, "../") {
			continue
		}
		// Keep prose and its whitespace on each side of a run of paths.
		if gap := text[last:start]; last == 0 || strings.TrimSpace(gap) != "" {
			rest.WriteString(gap)
		}
		paths = append(paths, path)
		last = i
	}
	rest.WriteString(text[last:])
	return paths, rest.String(), false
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
	p.pastedFiles = nil
	current, _ := p.editorText()
	start, end := p.editorRange()
	if plain || text == "" || p.child != nil {
		return p.insertText(text)
	}
	left, _ := passageSplit(*current, start)
	_, right := passageSplit(*current, end)
	if len(text) < 32<<10 && p.latest.Target != nil && p.local.Delivery == nil && !p.sending && !p.local.Conflict &&
		current != &p.local.FollowUp && len(p.composerAttachmentTypes()) > 0 {
		text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
		if paths, kept, drop := pastedPaths(text); len(paths) > 0 {
			offer := &pastedFileOffer{owner: current, paths: paths, target: *p.latest.Target, epoch: p.latest.Epoch}
			if drop {
				offer.draft = slices.Clone(*current)
				p.pastedFiles = offer
				p.openAttachmentPicker()
				return p.preparePastedFiles()
			}
			cmd, saved := p.replaceEditor(start, end, []api.ReviewSegment{{Text: &text}})
			if saved {
				offer.draft = slices.Clone(*current)
				after := passageJoin(slices.Concat(left, []api.ReviewSegment{{Text: &kept}}, right))
				offer.change = passageDelta(*current, after, nil)
				p.pastedFiles = offer
			}
			return cmd
		}
	}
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
