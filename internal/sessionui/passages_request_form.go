package sessionui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/clipperhouse/uax29/v2/graphemes"
)

type requestForm struct {
	field, choice int
	values        api.FieldAnswers
	files         map[string][]string
	entry         string // file, note, or other
	text          string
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

func (f requestForm) lines(q api.Question) (lines []string, focus int) {
	field := q.Fields[f.field]
	title := fmt.Sprintf("%d of %d · %s", f.field+1, len(q.Fields), field.Prompt)
	if field.Required {
		title += " · required"
	}
	out := []string{title}
	focus = 1
	value := f.value(field)
	hints := "←→ field · enter send · ctrl+d details · esc draft"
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
				mark, focus = "› ", len(out)
			}
			if slices.Contains(choice.Chosen, c.ID) {
				selected = "●"
			}
			out = append(out, fmt.Sprintf("%s%s %d %s", mark, selected, i+1, c.Label))
		}
		if field.Choice.Other && choice.Other != "" {
			text := choice.Other
			if field.Choice.Secret {
				text = strings.Repeat("•", min(40, utf8.RuneCountInString(text)))
			}
			out = append(out, "other · "+text)
		}
		if choice.Note != "" {
			out = append(out, "note · "+choice.Note)
		}
		hints = "↑↓ option · space choose · " + hints
		if field.Choice.Other {
			hints = "o other · " + hints
		}
		if field.Choice.Note {
			hints = "n note · " + hints
		}
	case api.FieldText:
		if t := value.Text; t != nil {
			text := t.Value
			if field.Text.Secret {
				text = strings.Repeat("•", min(40, utf8.RuneCountInString(text)))
			}
			out = append(out, "› "+text)
		} else {
			out = append(out, "› type an answer")
		}
	case api.FieldNumber:
		if n := value.Number; n != nil {
			out = append(out, "› "+n.Value)
		} else {
			out = append(out, "› type a number")
		}
	case api.FieldBoolean:
		words := "1 yes · 2 no"
		if b := value.Boolean; b != nil {
			if b.Value {
				words = "› " + words
			} else {
				words = "1 yes · › 2 no"
			}
		}
		out = append(out, words)
	}
	for _, path := range f.files[field.ID] {
		out = append(out, "file · "+filepath.Base(path))
	}
	if f.entry != "" {
		text := f.text
		if f.entry == "other" && field.Choice.Secret {
			text = strings.Repeat("•", min(40, utf8.RuneCountInString(text)))
		}
		return []string{title, f.entry + " · " + text, "enter keep · esc cancel"}, 1
	}
	if field.Text != nil && field.Text.Attachments || field.Choice != nil && field.Choice.Attachments {
		hints = "ctrl+o attach · ctrl+u remove file · " + hints
	}
	if len(q.Exits) != 0 {
		hints += " · ctrl+x other actions"
	}
	return append(out, hints), focus
}

func (c passageRequestCard) formKey(raw tea.Msg) (cardEffect, bool) {
	key, typed := raw.(tea.KeyPressMsg)
	paste, pasted := raw.(tea.PasteMsg)
	if !typed && !pasted {
		return nil, false
	}
	name, text := key.String(), key.Text
	if pasted {
		text = strings.ReplaceAll(paste.Content, "\x00", "")
	}
	if name == "esc" && c.form.entry == "" {
		return nil, false
	}
	return func(p *passageView) tea.Cmd {
		handle := c.request.Handle
		q := c.request.Question
		if p.requestForms == nil {
			p.requestForms = make(map[string]*requestForm)
		}
		f := p.requestForms[handle]
		if f == nil {
			f = &requestForm{values: make(api.FieldAnswers), files: make(map[string][]string)}
			p.requestForms[handle] = f
		}
		field := q.Fields[f.field]
		value := f.value(field)
		choice := api.ChoiceAnswer{}
		if value.Choice != nil {
			choice = *value.Choice
		}
		putChoice := func() {
			f.values[field.ID] = api.FieldAnswer{Kind: api.FieldChoice, Choice: &choice}
		}
		edit := func(previous string) string {
			if name == "backspace" {
				last := 0
				for g := graphemes.FromString(previous); g.Next(); {
					last = g.End() - len(g.Value())
				}
				return previous[:last]
			}
			return previous + text
		}
		if f.entry != "" {
			switch name {
			case "esc":
				f.entry, f.text = "", ""
			case "enter":
				switch f.entry {
				case "file":
					if path := strings.TrimSpace(f.text); path != "" {
						f.files[field.ID] = append(f.files[field.ID], path)
					}
				case "note":
					choice.Note = f.text
					putChoice()
				case "other":
					choice.Other = f.text
					if !field.Choice.Multi {
						choice.Chosen = nil
					}
					putChoice()
				}
				f.entry, f.text = "", ""
			default:
				f.text = edit(f.text)
			}
			return nil
		}
		switch name {
		case "left":
			f.field, f.choice = max(0, f.field-1), 0
			return nil
		case "right":
			f.field, f.choice = min(len(q.Fields)-1, f.field+1), 0
			return nil
		case "ctrl+d":
			p.requestEdit = requestCardEdit{handle: handle, details: true}
			return nil
		case "ctrl+u":
			paths := f.files[field.ID]
			if len(paths) != 0 {
				f.files[field.ID] = paths[:len(paths)-1]
			}
			return nil
		case "ctrl+x":
			if len(q.Exits) != 0 {
				p.requestEdit = requestCardEdit{handle: handle, exiting: true}
			}
			return nil
		case "ctrl+o":
			if field.Text != nil && field.Text.Attachments || field.Choice != nil && field.Choice.Attachments {
				f.entry = "file"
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
		case api.FieldText:
			before := ""
			if value.Text != nil {
				before = value.Text.Value
			}
			if text != "" || name == "backspace" {
				f.values[field.ID] = api.FieldAnswer{Kind: api.FieldText, Text: &api.TextAnswer{Value: edit(before)}}
			}
		case api.FieldNumber:
			before := ""
			if value.Number != nil {
				before = value.Number.Value
			}
			if text != "" || name == "backspace" {
				f.values[field.ID] = api.FieldAnswer{Kind: api.FieldNumber, Number: &api.NumberAnswer{Value: edit(before)}}
			}
		case api.FieldBoolean:
			if name == "1" || name == "2" {
				f.values[field.ID] = api.FieldAnswer{Kind: api.FieldBoolean, Boolean: &api.BooleanAnswer{Value: name == "1"}}
			}
		case api.FieldChoice:
			choices := field.Choice.Choices
			switch {
			case name == "n" && field.Choice.Note:
				f.entry, f.text = "note", choice.Note
			case name == "o" && field.Choice.Other:
				f.entry, f.text = "other", choice.Other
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
	}, name != "" || text != ""
}
