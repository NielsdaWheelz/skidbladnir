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
)

type passageActionForm struct {
	variant int
	field   int
	values  map[string]string
	nulls   map[string]bool
	caret   int
	problem string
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
		if value := f.values[field.DependsOn]; value != "" && field.DependsOn != "" {
			return field.ChoicesBy[value]
		}
		return field.Choices
	}
	return nil
}

func (f *passageActionForm) insert(offer api.ReviewAvailableAction, text string) {
	if text == "" {
		return
	}
	fields := offer.Forms[f.variant].Fields
	if len(fields) == 0 {
		return
	}
	field := fields[f.field]
	if field.Kind == "choice" || field.Kind == "boolean" {
		return
	}
	current := f.values[field.Key]
	next := current[:f.caret] + text + current[f.caret:]
	if offer.Operation == "queue.edit" && field.Key == "text" {
		if problem := promptProblem(next); problem != "" {
			f.problem = problem
			return
		}
	} else if len(next) > api.ReviewTextLimit {
		return
	}
	if f.values == nil {
		f.values = make(map[string]string)
	}
	f.values[field.Key] = next
	delete(f.nulls, field.Key)
	f.caret += len(text)
	f.problem = ""
}

func (f *passageActionForm) edit(offer api.ReviewAvailableAction, event tea.KeyPressMsg) {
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
			*f = passageActionForm{variant: variant}
		}
		return
	}
	fields := offer.Forms[f.variant].Fields
	if len(fields) == 0 {
		return
	}
	if key == "tab" || key == "shift+tab" || key == "up" || key == "down" {
		step := 1
		if key == "shift+tab" || key == "up" {
			step = -1
		}
		f.field = (f.field + step + len(fields)) % len(fields)
		f.caret = len(f.values[fields[f.field].Key])
		return
	}
	if f.values == nil {
		f.values = make(map[string]string)
	}
	field := fields[f.field]
	value := f.values[field.Key]
	if key == "ctrl+l" && field.Nullable {
		if f.nulls == nil {
			f.nulls = make(map[string]bool)
		}
		f.nulls[field.Key] = !f.nulls[field.Key]
		f.values[field.Key], f.caret = "", 0
		return
	}
	if field.Kind == "choice" || field.Kind == "boolean" {
		if key == "left" || key == "right" || key == "space" {
			choices := append([]string{""}, f.choices(field)...)
			at := max(0, slices.Index(choices, value))
			step := 1
			if key == "left" {
				step = -1
			}
			f.values[field.Key] = choices[(at+step+len(choices))%len(choices)]
			delete(f.nulls, field.Key)
			for _, dependent := range fields {
				if dependent.DependsOn == field.Key && !slices.Contains(f.choices(dependent), f.values[dependent.Key]) {
					delete(f.values, dependent.Key)
				}
			}
		}
		return
	}
	switch key {
	case "left":
		f.caret = prevByte(value, f.caret)
	case "right":
		f.caret = nextByte(value, f.caret)
	case "home", "ctrl+a":
		f.caret = 0
	case "end", "ctrl+e":
		f.caret = len(value)
	case "backspace":
		at := prevByte(value, f.caret)
		f.values[field.Key] = value[:at] + value[f.caret:]
		f.caret = at
	case "delete":
		f.values[field.Key] = value[:f.caret] + value[nextByte(value, f.caret):]
	case "ctrl+u":
		delete(f.values, field.Key)
		f.caret = 0
		delete(f.nulls, field.Key)
	default:
		f.insert(offer, event.Text)
	}
}

func (f *passageActionForm) arguments(offer api.ReviewAvailableAction) (api.ReviewArguments, string) {
	form := offer.Forms[f.variant]
	args := make(api.ReviewArguments)
	for _, field := range form.Fields {
		if field.Nullable && f.nulls[field.Key] {
			args[field.Key] = json.RawMessage("null")
			continue
		}
		value, present := f.values[field.Key]
		blank := strings.TrimSpace(value) == ""
		if offer.Operation == "" && field.Kind == "text" && !field.Required {
			blank = !present
		}
		if offer.Operation == "queue.edit" && field.Key == "text" {
			if problem := promptProblem(value); problem != "" {
				return nil, problem
			}
			blank = api.TrimPromptText(value) == ""
		}
		if blank {
			if field.Required || field.MustBeTrue {
				return nil, "enter " + field.Label
			}
			continue
		}
		var typed any = value
		switch field.Kind {
		case "choice":
			if !slices.Contains(f.choices(field), value) {
				return nil, "choose an offered " + field.Label
			}
		case "integer":
			number, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if err != nil || field.Min != nil && number < *field.Min {
				if field.Min != nil {
					return nil, fmt.Sprintf("%s needs an integer ≥ %d", field.Label, *field.Min)
				}
				return nil, field.Label + " needs a whole number"
			}
			typed = number
		case "boolean":
			if value != "true" && (value != "false" || field.MustBeTrue) {
				return nil, "confirm " + field.Label
			}
			typed = value == "true"
		case "json":
			if !json.Valid([]byte(value)) {
				return nil, field.Label + " needs a valid JSON value"
			}
			typed = json.RawMessage(value)
		}
		args[field.Key], _ = json.Marshal(typed)
	}
	if form.RequireAny && len(args) == 0 {
		return nil, "enter at least one change"
	}
	return args, ""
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

		value := f.values[field.Key]
		if _, present := f.values[field.Key]; offer.Operation == "" && field.Kind == "text" && !field.Required && value == "" && present {
			value = "(empty string)"
		} else if f.nulls[field.Key] {
			value = "(clear)"
		} else if value == "" && field.Required {
			value = "(required)"
		}
		marker := "  "
		if focused {
			marker = "› "
		}
		if focused && value == f.values[field.Key] && field.Kind != "choice" && field.Kind != "boolean" {
			// Keep the caret visible when a long value scrolls horizontally.
			start := f.caret
			for n := max(0, width-len(field.Label)-8); n > 0 && start > 0; n-- {
				start = prevByte(value, start)
			}
			value = value[start:f.caret] + "▏" + value[f.caret:]
		}
		label := field.Label
		if field.Required && offer.Operation == "" && value != "(required)" {
			label += " (required)"
		}
		if title := field.ChoiceLabels[f.values[field.Key]]; field.Kind == "choice" && title != "" {
			value = title
		}
		if isMCPCallback(offer.Operation) && f.values[field.Key] != "" {
			value = "(address entered)"
		}
		add(marker + label + " · " + value)
	}
	panel.status = displaytext.SingleLine(f.problem)
	help := "enter confirms · esc cancels"
	if offer.Operation == "" {
		help = "enter sends form · esc back"
		if f.field < len(form.Fields) && f.problem == "" {
			panel.status = displaytext.SingleLine(form.Fields[f.field].Description)
		}
	}
	if signInURL(offer) != "" {
		help = "ctrl+y copies sign-in link · " + help
	}
	if len(form.Fields) > 0 {
		field := form.Fields[f.field]
		if field.Kind == "choice" || field.Kind == "boolean" {
			help = "←/→ choose · " + help
		}
		if field.Nullable {
			help = "ctrl+l clear · " + help
		}
		if len(form.Fields) > 1 {
			help = "tab next field · " + help
		}
	}
	if offer.Operation == "" && len(form.Fields) > 0 && form.Fields[f.field].Kind == "text" {
		help = "ctrl+u unset · " + help
	}
	panel.hint = help
	return panel
}

// Work confirmations occupy their existing full screen. Native conversation
// decisions use the same form, with the transcript above its bottom panel.
func (f *passageActionForm) paint(offer api.ReviewAvailableAction, stage func(int, string), end, width int) {
	panel := f.panel(offer, width)
	stage(2, panel.title)
	room := max(0, end-4)
	start := max(0, panel.cursor-room+1)
	for i, row := range panel.rows[start:min(len(panel.rows), start+room)] {
		stage(3+i, row[0].text)
	}
	stage(end-1, panel.status)
	stage(end, panel.hint)
}
