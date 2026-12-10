package sessionui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/x/ansi"
)

type ledgerSection uint8

const (
	ledgerInput ledgerSection = iota
	ledgerOutput
	ledgerFacts
	ledgerRaw
)

type ledgerInspector struct {
	section ledgerSection
	block   api.ReviewBlock
	output  ledgerOutputWindow
	step    *stepFacts
	scope   transcriptScope
	waiting *api.ReviewInteraction
	target  *api.ReviewTarget
	records []api.ReviewItemDetail
	record  int
	raw     *api.ReviewRawPage
	reading bool
	problem string
}

type ledgerRawRead struct {
	view   *passageView
	detail *ledgerInspector
	page   *api.ReviewRawPage
	text   string
	err    error
}

func (p *passageView) inspectPending() tea.Cmd {
	if p.answer != nil {
		return p.openLedgerDetail(p.answer, ledgerInput)
	}
	choices := p.pageInteractions()
	if p.focus == passageConversation {
		if block := p.selectedLiveBlock(); block != nil && block.Step != nil && block.Step.RequestID != "" {
			for _, q := range choices {
				if q.RequestID == block.Step.RequestID {
					return p.openLedgerDetail(&q, ledgerInput)
				}
			}
		}
	}
	if len(choices) == 1 {
		return p.openLedgerDetail(&choices[0], ledgerInput)
	}
	return p.openWaiting()
}

func (p *passageView) openLedgerDetail(waiting *api.ReviewInteraction, section ledgerSection) tea.Cmd {
	p.browser.status.begin()
	window, _ := p.transcriptScope()
	r := &ledgerInspector{scope: window, waiting: waiting, section: section}
	if waiting != nil {
		if waiting == p.answer {
			t := p.answerTarget
			r.target = &t
			r.scope = transcriptScope{
				conversation: api.ReviewConversation{Provider: t.Foreground.Provider, Account: t.Account, Thread: t.Thread},
				session:      t.Session, epoch: p.answerEpoch,
			}
		} else if page := p.latest; page.Target != nil && page.Conversation != nil {
			r.target = new(*page.Target)
			r.scope = transcriptScope{conversation: *page.Conversation, session: page.Session, work: page.WorkID, epoch: page.Epoch}
		}
	}
	i := -1
	if r.scope == window {
		r.output = ledgerOutputWindow{older: p.window.OlderCursor, newer: p.window.NewerCursor}
		i = p.book.caret.block
		if waiting != nil {
			i = slices.IndexFunc(p.book.page.Blocks, func(b api.ReviewBlock) bool {
				return b.Step != nil && b.Step.RequestID == waiting.RequestID
			})
		}
	}
	if i >= 0 && i < len(p.book.page.Blocks) {
		r.block = p.book.page.Blocks[i]
		e := p.book.entries[i]
		r.step = e.step
		if waiting == nil && e.step != nil && e.step.RequestID != "" {
			for _, q := range p.pageInteractions() {
				if q.RequestID == e.step.RequestID && p.latest.Target != nil && p.latest.Conversation != nil &&
					*p.latest.Conversation == r.scope.conversation && p.latest.Epoch == r.scope.epoch {
					r.waiting = &q
					r.target = new(*p.latest.Target)
					break
				}
			}
		}
		for j, b := range p.book.page.Blocks {
			if j == i || e.step != nil && p.book.entries[j].step == e.step {
				r.output.blocks = append(r.output.blocks, b)
				if b.Step != nil && b.Step.Raw != nil && !slices.Contains(r.records, *b.Step.Raw) {
					r.records = append(r.records, *b.Step.Raw)
				}
			}
		}
	}
	if r.waiting == nil && r.block.ID == "" {
		return nil
	}
	p.detail = &passageDetail{ledger: r, conversation: r.scope.conversation, epoch: r.scope.epoch}
	return nil
}

func ledgerRawPage(ctx context.Context, client *fleetclient.Client, scope transcriptScope, request api.ReviewPageRequest, offset int) (*api.ReviewRawPage, error) {
	request.RawOffset = &offset
	page, err := transcriptRead(ctx, client, scope, request)
	if err != nil {
		return nil, err
	}
	if len(page.Blocks) != 1 || page.Blocks[0].Raw == nil || !page.Blocks[0].Raw.Matches(offset, *request.Detail) {
		return nil, errors.New("raw source changed")
	}
	return page.Blocks[0].Raw, nil
}

func (p *passageView) readLedgerRaw(offset int, copyAll bool) tea.Cmd {
	r := p.detail.ledger
	if r.reading || len(r.records) == 0 || r.scope.epoch == "" {
		return nil
	}
	r.reading, r.problem = true, ""
	request := p.transcriptRequest(r.scope)
	selector := r.records[r.record]
	request.Detail = &selector
	return func() tea.Msg {
		result := ledgerRawRead{view: p, detail: r}
		result.page, result.err = ledgerRawPage(p.ctx, p.client, r.scope, request, offset)
		if result.err != nil || !copyAll {
			return result
		}
		head := result.page
		if head.Status != "present" {
			result.err = errors.New("raw bytes unavailable")
			return result
		}
		var whole bytes.Buffer
		whole.Write(head.Data)
		for at := len(head.Data); at < head.Length; at += api.ReviewPageSize {
			next, err := ledgerRawPage(p.ctx, p.client, r.scope, request, at)
			if err != nil || next.Length != head.Length || next.SHA256 != head.SHA256 {
				result.err = errors.New("raw source changed")
				return result
			}
			whole.Write(next.Data)
		}
		sum := sha256.Sum256(whole.Bytes())
		if hex.EncodeToString(sum[:]) != head.SHA256 {
			result.err = errors.New("raw source changed")
			return result
		}
		result.text = whole.String()
		return result
	}
}

func (p *passageView) ledgerDetailKey(key tea.KeyPressMsg) tea.Cmd {
	d, r := p.detail, p.detail.ledger
	switch key.String() {
	case "esc":
		p.detail = nil
	case "tab", "shift+tab":
		delta := ledgerSection(1)
		if key.String() == "shift+tab" {
			delta = 3
		}
		r.section, r.problem = (r.section+delta)%4, ""
		d.top = 0
		if r.section == ledgerRaw && r.raw == nil {
			return p.readLedgerRaw(0, false)
		}
	case "up":
		d.top = max(0, d.top-1)
	case "down":
		d.top++
	case "pgup":
		d.top = max(0, d.top-max(1, p.height-8))
	case "pgdown":
		d.top += max(1, p.height-8)
	case "left", "right":
		if r.section == ledgerOutput {
			return p.readLedgerOutput(key.String() == "left", false)
		}
		if r.section == ledgerRaw && r.raw != nil && !r.reading {
			offset := r.raw.Offset + api.ReviewPageSize
			if key.String() == "left" {
				offset = r.raw.Offset - api.ReviewPageSize
			}
			if offset >= 0 && offset < r.raw.Length {
				d.top = 0
				return p.readLedgerRaw(offset, false)
			}
		}
	case "[", "]":
		if r.section == ledgerRaw && !r.reading {
			delta := 1
			if key.String() == "[" {
				delta = -1
			}
			if next := r.record + delta; next >= 0 && next < len(r.records) {
				r.record, d.top, r.raw = next, 0, nil
				return p.readLedgerRaw(0, false)
			}
		}
	case "y":
		if r.section == ledgerOutput {
			return p.readLedgerOutput(false, true)
		}
		if r.section == ledgerRaw {
			return p.readLedgerRaw(0, true)
		}
		return p.browser.status.copy(p.ctx, r.text(), "inspector section")
	case "enter", "1", "2", "3", "4", "5", "6", "7", "8", "9":
		if r.waiting == nil || r.target == nil || r.section != ledgerInput || p.detailProblem() != "" {
			return nil
		}
		for _, entry := range p.waitingEntries() {
			if entry.request == nil || entry.request.ID != r.waiting.ID || entry.target != *r.target || entry.epoch != r.scope.epoch {
				continue
			}
			if key.String() == "enter" {
				p.detail = nil
				return p.openActivity(entry)
			}
			choice := int(key.Code - '1')
			if entry.kind == "request" && entry.request.Form == nil && entry.request.ResponseMode != "message" &&
				entry.request.AnswerUnavailableReason == "" && choice >= 0 && choice < len(entry.request.Choices) &&
				slices.Equal(entry.request.Choices, r.waiting.Choices) && p.workScope(entry.target, entry.epoch) {
				p.detail = nil
				p.selectAnswer(*entry.request)
				return p.instantChoice(choice)
			}
		}
	}
	return nil
}

func (r *ledgerInspector) text() string {
	b, s := r.block, r.block.Step
	switch r.section {
	case ledgerInput:
		if r.waiting != nil {
			return strings.TrimSpace(r.waiting.Message + "\n" + questionInstructions(r.waiting))
		}
		if s == nil || b.Role == api.ReviewPrompt {
			return b.VisibleText
		}
		if text := ledgerTextPart(b, s.Input); text != "" {
			var args map[string]any
			if json.Unmarshal([]byte(text), &args) == nil && args != nil {
				var keys []string
				for key := range args {
					keys = append(keys, key)
				}
				slices.Sort(keys)
				var lines []string
				for _, key := range keys {
					lines = append(lines, fmt.Sprint(key, " ", args[key]))
				}
				return strings.Join(lines, "\n")
			}
			return text
		}
		return s.Object
	case ledgerOutput:
		return r.output.text()
	case ledgerFacts:
		facts := []string{"kind " + displaytext.SingleLine(b.Source.ItemKind)}
		if s == nil {
			return strings.Join(facts, "\n")
		}
		if r.step != nil {
			s = &r.step.ReviewStep
		}
		if s.State != "" {
			facts = append(facts, "state "+string(s.State))
		}
		if s.Exit != nil {
			facts = append(facts, fmt.Sprintf("exit %d", *s.Exit))
		}
		if s.At != nil {
			facts = append(facts, fmt.Sprint("at ", s.At.Value, " · ", s.At.Source))
		}
		if s.Took != nil {
			facts = append(facts, fmt.Sprint("time ", s.Took.Millis, " ms · ", s.Took.Source))
		}
		if s.Directory != "" {
			facts = append(facts, "directory "+s.Directory)
		}
		if s.Sandbox != "" {
			facts = append(facts, "sandbox "+s.Sandbox)
		}
		if s.Actor != nil {
			facts = append(facts, fmt.Sprint("actor ", s.Actor.Kind, " ", s.Actor.Name, " ", s.Actor.Device))
		}
		return strings.Join(facts, "\n")
	case ledgerRaw:
		if r.problem != "" {
			return r.problem
		}
		if r.reading && r.raw == nil {
			return "reading exact provider bytes…"
		}
		if r.raw == nil || r.raw.Status == "unavailable" {
			return "exact provider bytes unavailable"
		}
		return string(r.raw.Data)
	}
	return ""
}

func (p *passageView) ledgerSideWidth() int {
	if p.detail != nil && p.detail.ledger != nil && p.textW >= 140 {
		return p.textW / 3
	}
	return 0
}

func (p *passageView) paintLedgerInspector(width, bottom int, stage func(int, string)) {
	r := p.detail.ledger
	names := [4]string{"input", "output", "facts", "raw"}
	stage(2, "inspect · "+names[r.section])
	used := 4
	_, _, before := r.output.edge(true)
	_, _, after := r.output.edge(false)
	if r.section == ledgerOutput {
		status := r.problem
		if r.reading {
			status = "reading output…"
		} else if status == "" && (before || after) {
			status = "partial output · ←→ page"
		}
		if status != "" {
			stage(used, status)
			used++
		}
	}
	if r.section == ledgerInput && r.waiting != nil {
		for i, option := range r.waiting.Choices {
			if i < 9 && r.waiting.Form == nil && r.waiting.ResponseMode != "message" && r.waiting.AnswerUnavailableReason == "" {
				option = fmt.Sprintf("%d  %s", i+1, option)
			}
			stage(used, displaytext.SingleLine(option))
			used++
		}
		used++
	} else if r.section == ledgerRaw && r.raw != nil && r.raw.Status == "present" {
		stage(used, fmt.Sprintf("record %d of %d · bytes %d–%d of %d", r.record+1, len(r.records), r.raw.Offset+1, r.raw.Offset+len(r.raw.Data), r.raw.Length))
		used++
	}
	var lines []string
	for text := range strings.SplitSeq(r.text(), "\n") {
		lines = append(lines, strings.Split(ansi.Wordwrap(displaytext.SingleLine(text), max(1, width-2), ""), "\n")...)
	}
	room := max(1, bottom-used-2)
	p.detail.top = min(p.detail.top, max(0, len(lines)-room))
	for i, text := range lines[p.detail.top:min(len(lines), p.detail.top+room)] {
		stage(used+i, text)
	}
	hint := "tab section · ↑↓ read · y copy · esc back"
	if r.section == ledgerRaw {
		hint = "tab section · ←→ page · [] record · y copy · esc back"
	} else if r.section == ledgerOutput && (before || after) {
		hint = "tab section · ←→ page · ↑↓ read · y copy · esc back"
	} else if r.waiting != nil && r.target != nil && p.detailProblem() == "" {
		hint += " · enter answer"
	}
	p.paintModalFooter(stage, hint)
}
