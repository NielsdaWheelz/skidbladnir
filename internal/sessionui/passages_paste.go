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
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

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
		p.local.Conflict || p.local.Delivery != nil || p.sending || !slices.EqualFunc(*owner, f.draft, textedit.SameSegment) {
		return nil
	}
	return f
}

// A local file URI list carries the paths, including escaped spaces. An
// ordinary path paste has no drop metadata. Decode quoting, never a shell.
func pastedPaths(text string) (paths []string, kept string) {
	if !strings.Contains(text, "/") || strings.ContainsRune(text, 0) {
		return nil, text
	}
	if strings.HasPrefix(strings.TrimSpace(text), "file://") {
		for line := range strings.SplitSeq(strings.TrimSpace(text), "\n") {
			u, err := url.Parse(strings.TrimSuffix(line, "\r"))
			if err != nil || u.Scheme != "file" || u.Opaque != "" || (u.Host != "" && !strings.EqualFold(u.Host, "localhost")) ||
				u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || !filepath.IsAbs(u.Path) || strings.ContainsRune(u.Path, 0) {
				return nil, text
			}
			paths = append(paths, u.Path)
		}
		return paths, ""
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
					return nil, text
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
			return nil, text
		}
		path := word.String()
		if strings.HasPrefix(path, "~/") {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, text
			}
			path = filepath.Join(home, path[2:])
		}
		if !filepath.IsAbs(path) {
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
	return paths, rest.String()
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

func (p *passageView) pasteComposer(text string) tea.Cmd {
	p.pastedFiles = nil
	if strings.ContainsRune(text, 0) {
		return nil
	}
	current, _ := p.editorText()
	start, end := p.editorRange()
	if p.child != nil && len(text) >= 32<<10 {
		p.fail("this child question cannot attach pasted text · draft kept")
		return nil
	}
	if text == "" || p.child != nil {
		return p.insertText(text)
	}
	left, _ := textedit.SplitSegments(*current, start)
	_, right := textedit.SplitSegments(*current, end)
	if len(text) < 32<<10 && p.latest.Target != nil && p.local.Delivery == nil && !p.sending && !p.local.Conflict &&
		current != &p.local.FollowUp && len(p.composerAttachmentTypes()) > 0 {
		normalized := strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
		if paths, kept := pastedPaths(normalized); len(paths) > 0 {
			offer := &pastedFileOffer{paths: paths, target: *p.latest.Target, epoch: p.latest.Epoch}
			cmd, saved := p.replaceEditor(start, end, []api.ReviewSegment{{Text: &normalized}})
			if saved {
				offer.owner, _ = p.editorText()
				offer.draft = slices.Clone(*offer.owner)
				after := textedit.JoinSegments(slices.Concat(left, []api.ReviewSegment{{Text: &kept}}, right))
				offer.change = passageDelta(*offer.owner, after, nil)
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

	follow := current == &p.local.FollowUp
	files := p.composerAttachments(p.note)
	if follow {
		files = &p.local.FollowAttachments
	}
	priorFiles := *files
	preview := p.historyCycle != nil && p.historyCycle.draft != nil
	if preview {
		priorFiles = nil
	}
	const textFile = "application/octet-stream"
	var available bool
	if follow {
		// The file belongs to a later send, not the running turn.
		available = slices.ContainsFunc(p.followAttachmentRoutes(), func(route fleetclient.AttachmentRoute) bool {
			return slices.Contains(route.Types, textFile)
		})
	} else {
		available = p.local.Delivery == nil && !p.sending &&
			slices.Contains(p.composerAttachmentTypesFor(priorFiles), textFile)
	}
	if !available || p.local.Conflict || len(text) > api.ReviewFileLimit || len(priorFiles) >= api.ReviewAttachmentCount {
		p.fail("pasted text needs an available file attachment · draft kept")
		return nil
	}
	target, names := "main", priorFiles
	if p.note {
		target = "note"
	} else if follow {
		target, names = "follow-up", slices.Concat(p.local.MainAttachments, priorFiles)
	}
	if preview && p.historyCycle.sealed != nil {
		p.fail("finish replacing the parked draft's files before adding a pasted file")
		return nil
	}
	part := p.pastedTextFile(text, target, names)
	if err := privatefile.WriteFile(p.attachmentPath(part), []byte(text)); err != nil {
		p.fail("could not save pasted text · draft kept")
		return nil
	}
	if preview {
		if p.adoptPromptHistory(textedit.JoinSegments(slices.Concat(left, right)), start, []passageAttachment{part}) {
			return p.flushEditor()
		}
		return nil
	}
	awaitingSend := !p.note && !follow && p.sendAfterEdit != nil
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
	p.collapseComposerSelection()
	if awaitingSend {
		p.sendAfterEdit = nil
		p.fail("attached " + part.Descriptor.Name + " · draft changed before sending · send again")
	}
	return cmd
}

func (p *passageView) pasteAnswer(text string) {
	if p.answerForm != nil {
		p.answerForm.insert(p.answerFormOffer(), text)
		return
	}
	message := p.answer.ResponseMode == "message"
	if message && !p.messageQuestionWritable() {
		return
	}
	draft := p.questionDraft()
	value := draft.value(p.answerField)
	f := p.answerEditor()
	from, to := min(f.at.Anchor, f.at.Caret), max(f.at.Anchor, f.at.Caret)
	size := len(f.text()) - len(f.doc[from:to].String(nil))
	if p.questionAllowsFiles() && (message || p.editingAnswerText() && !p.editingChoiceNote()) && text != "" &&
		(len(text) >= 32<<10 || size+len(text) > api.ReviewTextLimit) && len(text) <= api.QuestionFileLimit {
		part := p.pastedTextFile(text, p.answer.ID, draft.allFiles())
		if p.questionFilesFit([]passageAttachment{part}) {
			if err := privatefile.WriteFile(p.attachmentPath(part), []byte(text)); err != nil {
				p.fail("could not save pasted text · answer kept")
				return
			}
			picker := passageAttachmentPicker{question: p.answer}
			p.setPickerFiles(&picker, append(slices.Clone(value.Files), part))
			return
		}
	}
	before, focused := p.answerChoice, p.noteField
	if message || p.focusCallbackText() {
		input := p.editAnswerValue(func(f *field) fieldInput {
			return fieldInput{handled: true, changed: f.paste(text)}
		})
		if input.changed {
			p.browser.selectField(nil)
			return
		}
		p.answerChoice, p.noteField = before, focused
	}
}
