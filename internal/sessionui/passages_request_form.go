package sessionui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

type requestEntryKind string

const (
	requestFile      requestEntryKind = "file"
	requestFieldNote requestEntryKind = "note"
	requestOther     requestEntryKind = "other"
)

type requestEntry struct {
	kind  requestEntryKind
	input field
}

type requestForm struct {
	field, choice int
	values        api.FieldAnswers
	files         map[string][]string
	editors       map[string]*field
	entry         *requestEntry
	revision      uint64
}

func (f *requestForm) editor(spec api.Field) *field {
	if f.entry != nil {
		return &f.entry.input
	}
	if spec.Kind != api.FieldText && spec.Kind != api.FieldNumber {
		return nil
	}
	if input := f.editors[spec.ID]; input != nil {
		return input
	}
	value, mode, secret := "", textedit.Line, false
	answer := f.value(spec)
	if spec.Text != nil {
		mode, secret = textedit.Lines, spec.Text.Secret
		if answer.Text != nil {
			value = answer.Text.Value
		}
	} else if answer.Number != nil {
		value = answer.Number.Value
	}
	input := newField(value, mode, validAnswerText)
	input.masked = secret
	f.editors[spec.ID] = &input
	return &input
}

func (f requestForm) value(field api.Field) api.FieldAnswer {
	if v, ok := f.values[field.ID]; ok {
		return v
	}
	if field.Default != nil {
		return *field.Default
	}
	return api.FieldAnswer{}
}

func (f *requestForm) lines(q api.Question, width, height int) (rows []line, focus int) {
	field := q.Fields[f.field]
	add := func(text string, color role) {
		for _, part := range wrapped(text, width) {
			rows = append(rows, line{{text: part, role: color}})
		}
	}
	title := fmt.Sprintf("%d of %d · %s", f.field+1, len(q.Fields), field.Prompt)
	if field.Required {
		title += " · required"
	}
	add(title, inkRole)
	focus = len(rows)
	if f.entry != nil {
		rows = appendAnswerRows(rows, &f.entry.input, string(f.entry.kind)+" · ", width, height, true, nil)
		add("enter keep · esc cancel", quietRole)
		return rows, focus
	}
	value := f.value(field)
	hints := "tab field · enter send · alt+i details · esc draft"
	switch field.Kind {
	case api.FieldChoice:
		choice := value.Choice
		if choice == nil {
			choice = &api.ChoiceAnswer{}
		}
		at := min(f.choice, len(field.Choice.Choices)-1)
		for i, c := range field.Choice.Choices {
			mark, selected := "  ", "○"
			if i == at {
				mark, focus = "› ", len(rows)
			}
			if slices.Contains(choice.Chosen, c.ID) {
				selected = "●"
			}
			add(fmt.Sprintf("%s%s %d %s", mark, selected, i+1, c.Label), inkRole)
		}
		if field.Choice.Other && choice.Other != "" {
			text := choice.Other
			if field.Choice.Secret {
				text = strings.Repeat("•", min(40, utf8.RuneCountInString(text)))
			}
			add("other · "+text, inkRole)
		}
		if choice.Note != "" {
			add("note · "+choice.Note, inkRole)
		}
		hints = "↑↓ option · space choose · " + hints
		if field.Choice.Other {
			hints = "o other · " + hints
		}
		if field.Choice.Note {
			hints = "n note · " + hints
		}
	case api.FieldText, api.FieldNumber:
		rows = appendAnswerRows(rows, f.editor(field), "› ", width, height, true, nil)
	case api.FieldBoolean:
		words := "1 yes · 2 no"
		if b := value.Boolean; b != nil {
			if b.Value {
				words = "› " + words
			} else {
				words = "1 yes · › 2 no"
			}
		}
		add(words, inkRole)
	}
	for _, path := range f.files[field.ID] {
		add("file · "+filepath.Base(path), inkRole)
	}
	if field.Text != nil && field.Text.Attachments || field.Choice != nil && field.Choice.Attachments {
		hints = "ctrl+o attach · alt+o remove file · " + hints
	}
	if len(q.Exits) != 0 {
		hints += " · ctrl+x other actions"
	}
	if at := fieldCaretRow(rows); at >= 0 {
		focus = at
	}
	add(hints, quietRole)
	return rows, focus
}

func (c passageRequestCard) formKey(raw tea.Msg) (cardEffect, bool) {
	key, pressed := raw.(tea.KeyPressMsg)
	_, pasted := raw.(tea.PasteMsg)
	if !pressed && !pasted {
		return nil, false
	}
	f, q := c.form, c.request.Question
	name := key.String()
	input := f.editor(q.Fields[f.field])
	if f.entry == nil && (name == "esc" && (input == nil || input.at.Anchor == input.at.Caret) ||
		name == "ctrl+c" && (input == nil || len(input.doc) == 0)) {
		return nil, false
	}
	return func(p *passageView) tea.Cmd {
		field := q.Fields[f.field]
		value := f.value(field)
		choice := api.ChoiceAnswer{}
		if value.Choice != nil {
			choice = *value.Choice
		}
		putChoice := func() {
			f.values[field.ID] = api.FieldAnswer{Kind: api.FieldChoice, Choice: &choice}
			f.revision++
		}
		if input != nil {
			edit := input.edit(raw)
			if name == "ctrl+c" && len(input.doc) != 0 {
				edit = fieldInput{handled: true, changed: input.clear()}
			}
			if edit.handled {
				if edit.changed {
					f.revision++
					if f.entry == nil {
						if field.Kind == api.FieldText {
							f.values[field.ID] = api.FieldAnswer{Kind: api.FieldText, Text: &api.TextAnswer{Value: input.text()}}
						} else {
							f.values[field.ID] = api.FieldAnswer{Kind: api.FieldNumber, Number: &api.NumberAnswer{Value: input.text()}}
						}
					}
				}
				return p.browser.fieldEffect(input, edit)
			}
		}
		if entry := f.entry; entry != nil {
			switch name {
			case "esc", "ctrl+c":
				f.entry = nil
			case "enter":
				switch entry.kind {
				case requestFile:
					if path := strings.TrimSpace(entry.input.text()); path != "" {
						f.files[field.ID] = append(f.files[field.ID], path)
					}
				case requestFieldNote:
					choice.Note = entry.input.text()
					putChoice()
				case requestOther:
					choice.Other = entry.input.text()
					if !field.Choice.Multi {
						choice.Chosen = nil
					}
					putChoice()
				}
				f.entry = nil
				f.revision++
			}
			return nil
		}
		switch name {
		case "shift+tab", "tab":
			p.browser.selectField(nil)
			next := f.field + 1
			if name == "shift+tab" {
				next = f.field - 1
			}
			f.field, f.choice = max(0, min(len(q.Fields)-1, next)), 0
			return nil
		case "alt+i":
			p.requestEdit = requestCardEdit{owner: c.owner, details: true}
			return nil
		case "alt+o":
			paths := f.files[field.ID]
			if len(paths) != 0 {
				f.files[field.ID] = paths[:len(paths)-1]
				f.revision++
			}
			return nil
		case "ctrl+x":
			if len(q.Exits) != 0 {
				p.requestEdit = requestCardEdit{owner: c.owner, exiting: true}
			}
			return nil
		case "ctrl+o":
			if field.Text != nil && field.Text.Attachments || field.Choice != nil && field.Choice.Attachments {
				f.entry = &requestEntry{requestFile, newField("", textedit.Line, validAnswerText)}
			}
			return nil
		case "enter":
			values := make(api.FieldAnswers)
			for i, item := range q.Fields {
				part := f.value(item)
				if part.Kind == "" && item.Text != nil && len(f.files[item.ID]) != 0 {
					part = api.FieldAnswer{Kind: api.FieldText, Text: &api.TextAnswer{}}
				}
				if part.Kind == "" && !item.Required {
					continue
				}
				if !item.Fits(part) {
					f.field, f.choice = i, 0
					p.fail("not sent · enter a value for " + item.ID)
					return nil
				}
				values[item.ID] = part
			}
			return p.answerCard(c.request, api.Answer{Kind: api.AnswerFields, Fields: &values}, "answers")
		}
		switch field.Kind {
		case api.FieldBoolean:
			if name == "1" || name == "2" {
				f.values[field.ID] = api.FieldAnswer{Kind: api.FieldBoolean, Boolean: &api.BooleanAnswer{Value: name == "1"}}
				f.revision++
			}
		case api.FieldChoice:
			choices := field.Choice.Choices
			switch {
			case name == "n" && field.Choice.Note:
				f.entry = &requestEntry{requestFieldNote, newField(choice.Note, textedit.Line, validAnswerText)}
			case name == "o" && field.Choice.Other:
				input := newField(choice.Other, textedit.Line, validAnswerText)
				input.masked = field.Choice.Secret
				f.entry = &requestEntry{requestOther, input}
			case name == "up":
				f.choice = max(0, f.choice-1)
			case name == "down":
				f.choice = min(len(choices)-1, f.choice+1)
			case name == "space" || len(name) == 1 && name[0] >= '1' && int(name[0]-'1') < min(9, len(choices)):
				if name != "space" {
					f.choice = int(name[0] - '1')
				}
				id := choices[f.choice].ID
				if field.Choice.Multi {
					if slices.Contains(choice.Chosen, id) {
						choice.Chosen = slices.DeleteFunc(slices.Clone(choice.Chosen), func(s string) bool { return s == id })
					} else {
						choice.Chosen = append(slices.Clone(choice.Chosen), id)
						slices.Sort(choice.Chosen)
					}
				} else {
					choice.Chosen, choice.Other = []string{id}, ""
				}
				putChoice()
			}
		}
		return nil
	}, true
}
