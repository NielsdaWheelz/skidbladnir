package sessionui

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
	"github.com/charmbracelet/x/ansi"
)

type passageActionForm struct {
	variant int
	field   int
	drafts  map[int]map[string]*actionFormValue
	problem string
}

type formPresence uint8

const (
	formUnset formPresence = iota
	formPresent
	formNull
)

type actionFormValue struct {
	input field
	empty formPresence
}

func (f *passageActionForm) value(key string) (string, formPresence) {
	if v := f.drafts[f.variant][key]; v != nil {
		if len(v.input.doc) != 0 {
			return v.input.text(), formPresent
		}
		return "", v.empty
	}
	return "", formUnset
}

func (f *passageActionForm) text(key string) string {
	value, _ := f.value(key)
	return value
}

func (f *passageActionForm) set(key, value string) {
	v := f.slot(key)
	v.input = newField(value, textedit.Line, nil)
	v.empty = formPresent
}

func (f *passageActionForm) slot(key string) *actionFormValue {
	if f.drafts == nil {
		f.drafts = make(map[int]map[string]*actionFormValue)
	}
	draft := f.drafts[f.variant]
	if draft == nil {
		draft = make(map[string]*actionFormValue)
		f.drafts[f.variant] = draft
	}
	if draft[key] == nil {
		draft[key] = &actionFormValue{}
	}
	return draft[key]
}

func formTextField(spec api.ReviewActionField) bool {
	return spec.Kind != "choice" && spec.Kind != "boolean"
}

func (f *passageActionForm) textSlot(offer api.ReviewAvailableAction, spec api.ReviewActionField) *actionFormValue {
	v := f.slot(spec.Key)
	v.input.masked = isMCPCallback(offer.Operation)
	if offer.Operation == "queue.edit" && spec.Key == "text" {
		v.input.mode = textedit.Lines
		v.input.accept = func(value string) bool {
			f.problem = promptProblem(value)
			return f.problem == ""
		}
	} else {
		v.input.accept = validAnswerText
	}
	return v
}

func (f *passageActionForm) currentTextSlot(offer api.ReviewAvailableAction) *actionFormValue {
	if len(offer.Forms) == 0 {
		return nil
	}
	fields := offer.Forms[f.variant].Fields
	if len(fields) == 0 || !formTextField(fields[f.field]) {
		return nil
	}
	return f.textSlot(offer, fields[f.field])
}

func (f *passageActionForm) hasText(offer api.ReviewAvailableAction) bool {
	for i, form := range offer.Forms {
		for _, spec := range form.Fields {
			if v := f.drafts[i][spec.Key]; formTextField(spec) && v != nil && len(v.input.doc) != 0 {
				return true
			}
		}
	}
	return false
}

func (f *passageActionForm) clearText(offer api.ReviewAvailableAction) bool {
	v := f.currentTextSlot(offer)
	return v != nil && v.input.clear()
}

func actionOfferLabel(offer api.ReviewAvailableAction) string {
	if offer.Operation == "session.interrupt" {
		return "Interrupt current turn"
	}
	if offer.Label != "" {
		return offer.Label
	}
	return offer.Operation
}

func isMCPCallback(operation string) bool {
	return operation == "claude.mcp.oauth.complete" || operation == "codex.mcp.oauth.complete"
}

func signInURL(offer api.ReviewAvailableAction) string {
	if isMCPCallback(offer.Operation) {
		u, err := url.Parse(offer.Current)
		if err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" {
			return offer.Current
		}
	}
	return ""
}

func actionFormSupported(offer api.ReviewAvailableAction) bool {
	if len(offer.Forms) == 0 {
		return false
	}
	for _, form := range offer.Forms {
		for _, field := range form.Fields {
			switch field.Kind {
			case "text", "integer", "boolean", "choice", "json":
			default:
				return false
			}
		}
	}
	return true
}

func (f *passageActionForm) choices(field api.ReviewActionField) []string {
	switch field.Kind {
	case "boolean":
		return []string{"true", "false"}
	case "choice":
		if value := f.text(field.DependsOn); value != "" && field.DependsOn != "" {
			return field.ChoicesBy[value]
		}
		return field.Choices
	}
	return nil
}

func (f *passageActionForm) insert(offer api.ReviewAvailableAction, text string) bool {
	f.problem = ""
	v := f.currentTextSlot(offer)
	return v != nil && v.input.paste(text)
}

func nextFormPresence(offer api.ReviewAvailableAction, spec api.ReviewActionField, current formPresence) (formPresence, string) {
	optionalText := offer.Operation == "" && spec.Kind == "text" && !spec.Required
	switch {
	case optionalText && current == formUnset:
		return formPresent, "set empty string"
	case spec.Nullable && current != formNull:
		return formNull, "set null"
	case optionalText || spec.Nullable:
		return formUnset, "unset"
	default:
		return current, ""
	}
}

func (f *passageActionForm) edit(offer api.ReviewAvailableAction, event tea.KeyPressMsg) (*field, fieldInput) {
	key := event.String()
	f.problem = ""
	if (key == "pgup" || key == "pgdown") && len(offer.Forms) > 1 {
		variant := f.variant
		if key == "pgup" {
			variant = max(0, variant-1)
		} else {
			variant = min(len(offer.Forms)-1, variant+1)
		}
		if variant != f.variant {
			f.variant, f.field = variant, 0
		}
		return nil, fieldInput{}
	}
	fields := offer.Forms[f.variant].Fields
	if len(fields) == 0 {
		return nil, fieldInput{}
	}
	spec := fields[f.field]
	if key == "ctrl+l" {
		_, current := f.value(spec.Key)
		if next, hint := nextFormPresence(offer, spec, current); hint != "" {
			*f.slot(spec.Key) = actionFormValue{empty: next}
			return nil, fieldInput{}
		}
	}
	if formTextField(spec) {
		v := f.textSlot(offer, spec)
		input := v.input.key(tea.Key(event))
		if input.handled && input.edge == 0 {
			return &v.input, input
		}
	}
	switch key {
	case "tab", "shift+tab", "up", "down":
		step := 1
		if key == "shift+tab" || key == "up" {
			step = -1
		}
		f.field = (f.field + step + len(fields)) % len(fields)
	case "left", "right", "space":
		if !formTextField(spec) {
			choices := append([]string{""}, f.choices(spec)...)
			at := max(0, slices.Index(choices, f.text(spec.Key)))
			step := 1
			if key == "left" {
				step = -1
			}
			f.set(spec.Key, choices[(at+step+len(choices))%len(choices)])
			for _, dependent := range fields {
				if dependent.DependsOn == spec.Key && !slices.Contains(f.choices(dependent), f.text(dependent.Key)) {
					delete(f.drafts[f.variant], dependent.Key)
				}
			}
		}
	}
	return nil, fieldInput{}
}

type formRefusal struct{ field, text string }

func (f *passageActionForm) arguments(offer api.ReviewAvailableAction) (api.ReviewArguments, formRefusal) {
	form := offer.Forms[f.variant]
	args := make(api.ReviewArguments)
	for _, field := range form.Fields {
		value, presence := f.value(field.Key)
		if field.Nullable && presence == formNull {
			args[field.Key] = json.RawMessage("null")
			continue
		}
		blank := strings.TrimSpace(value) == ""
		if offer.Operation == "" && field.Kind == "text" && !field.Required {
			blank = presence != formPresent
		}
		if offer.Operation == "queue.edit" && field.Key == "text" {
			if problem := promptProblem(value); problem != "" {
				return nil, formRefusal{field.Key, problem}
			}
			blank = api.TrimPromptText(value) == ""
		}
		if blank {
			if field.Required || field.MustBeTrue {
				return nil, formRefusal{field.Key, "enter " + field.Label}
			}
			continue
		}
		var typed any = value
		switch field.Kind {
		case "choice":
			if !slices.Contains(f.choices(field), value) {
				return nil, formRefusal{field.Key, "choose an offered " + field.Label}
			}
		case "integer":
			number, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if err != nil || field.Min != nil && number < *field.Min {
				if field.Min != nil {
					return nil, formRefusal{field.Key, fmt.Sprintf("%s needs an integer ≥ %d", field.Label, *field.Min)}
				}
				return nil, formRefusal{field.Key, field.Label + " needs a whole number"}
			}
			typed = number
		case "boolean":
			if value != "true" && (value != "false" || field.MustBeTrue) {
				return nil, formRefusal{field.Key, "confirm " + field.Label}
			}
			typed = value == "true"
		case "json":
			if !json.Valid([]byte(value)) {
				return nil, formRefusal{field.Key, field.Label + " needs a valid JSON value"}
			}
			typed = json.RawMessage(value)
		}
		args[field.Key], _ = json.Marshal(typed)
	}
	if form.RequireAny && len(args) == 0 {
		return nil, formRefusal{text: "enter at least one change"}
	}
	return args, formRefusal{}
}

func (f *passageActionForm) panel(offer api.ReviewAvailableAction, width int) *passagePanel {
	heading := actionOfferLabel(offer)
	if offer.Target != "" {
		heading += " · " + offer.Target
	}
	panel := &passagePanel{title: displaytext.SingleLine(heading)}
	add := func(text string) { panel.rows = append(panel.rows, line{{text: displaytext.SingleLine(text)}}) }
	form := offer.Forms[f.variant]
	if offer.Operation == "session.interrupt" {
		add("affects the turn running when the provider receives it")
	}
	if len(offer.Forms) > 1 {
		add(form.Label + " · pgup/pgdn for other forms")
	}
	current := offer.Current
	if isMCPCallback(offer.Operation) {
		current = ""
	} else if current != "" {
		current = "current · " + current
	}
	for _, detail := range []string{offer.Scope, current} {
		if detail != "" {
			add(detail)
		}
	}
	for i, field := range form.Fields {
		focused := i == f.field
		if focused {
			panel.cursor = len(panel.rows)
		}

		value, presence := f.value(field.Key)
		placeholder := ""
		if presence == formNull {
			placeholder = "(null)"
		} else if offer.Operation == "" && field.Kind == "text" && !field.Required && value == "" {
			placeholder = "(unset)"
			if presence == formPresent {
				placeholder = "(empty string)"
			}
		} else if value == "" && field.Required {
			placeholder = "(required)"
		}
		lead := "  "
		if focused {
			lead = "› "
		}
		label := displaytext.SingleLine(field.Label)
		if field.Required && offer.Operation == "" && placeholder != "(required)" {
			label += " (required)"
		}
		prefix := lead + label + " · "
		if !formTextField(field) {
			if title := field.ChoiceLabels[value]; title != "" {
				value = title
			}
			add(prefix + value + placeholder)
			continue
		}
		v := f.textSlot(offer, field)
		rows := appendAnswerRows(nil, &v.input, prefix, width, 3, focused, func() bool { f.field = i; return true })
		for _, row := range rows {
			for _, span := range row {
				if span.field != nil && span.field.caret >= 0 {
					panel.cursor = len(panel.rows)
				}
			}
			if placeholder != "" {
				space := max(0, width-ansi.StringWidth(prefix))
				row = append(row, span{text: ansi.Truncate(placeholder, space, "…"), role: quietRole})
			}
			panel.rows = append(panel.rows, row)
		}
	}
	help := "enter confirms · esc cancels"
	if offer.Operation == "" {
		help = "enter sends form · esc back"
		if f.field < len(form.Fields) && f.problem == "" {
			panel.status = displaytext.SingleLine(form.Fields[f.field].Description)
		}
	}
	if signInURL(offer) != "" {
		help = "ctrl+p copies sign-in link · " + help
	}
	if len(form.Fields) > 0 {
		field := form.Fields[f.field]
		if field.Kind == "choice" || field.Kind == "boolean" {
			help = "←/→ choose · " + help
		}
		_, current := f.value(field.Key)
		if _, hint := nextFormPresence(offer, field, current); hint != "" {
			help = "ctrl+l " + hint + " · " + help
		}
		if len(form.Fields) > 1 {
			help = "tab next field · " + help
		}
	}
	if f.problem != "" {
		panel.status, panel.statusFailed = f.problem, true
	}
	panel.hint = help
	return panel
}
