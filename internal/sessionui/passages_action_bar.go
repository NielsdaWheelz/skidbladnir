package sessionui

import (
	"reflect"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (p *passageView) askAction(c *passageWorkConfirmation) {
	offer, form := c.offer, &c.form
	type actionField struct {
		spec api.ReviewActionField
		slot *slot
	}
	var variants []barOption
	var variant *slot
	if len(offer.Forms) > 1 {
		for i, f := range offer.Forms {
			variants = append(variants, barOption{key: strconv.Itoa(i), label: f.Label})
		}
		variant = &slot{kind: pickSlot, label: "form", selected: variants[0]}
	}
	fields := make([][]actionField, len(offer.Forms))
	steps := make([][]*slot, len(fields))
	for i, f := range offer.Forms {
		form.variant = i
		if variant != nil {
			steps[i] = []*slot{variant}
		}
		for _, spec := range f.Fields {
			s := &slot{kind: pickSlot, label: spec.Label}
			if formTextField(spec) {
				s.kind, s.input = textSlot, &form.textSlot(offer, spec).input
				s.input.format = barValue
				if spec.Required {
					s.placeholder = "required"
				}
			} else {
				s.selected.key = "unset"
				if value := form.text(spec.Key); value != "" {
					s.selected.key = "value:" + value
				}
			}
			s.steps = len(f.Fields) > 1 || variant != nil
			fields[i] = append(fields[i], actionField{spec, s})
			steps[i] = append(steps[i], s)
		}
	}
	form.variant = 0
	q := &question{verb: actionOfferLabel(offer), slots: steps[0]}
	q.check = func(*model) barFacts {
		if !p.workScope(c.target, c.epoch) || !slices.ContainsFunc(p.latest.AvailableActions, func(current api.ReviewAvailableAction) bool {
			return reflect.DeepEqual(current, offer)
		}) {
			return barFacts{ended: statusFailure{"control changed · choose it again"}}
		}
		f := barFacts{subject: offer.Target, grant: offer.Operation}
		if variant != nil {
			if form.variant = variant.index(variants); form.variant < 0 {
				q.slots, variant.steps = []*slot{variant}, false
				f.options, f.why = variants, "choose a form"
				return f
			}
			q.slots = steps[form.variant]
			variant.steps = len(q.slots) > 1
			if q.slot == variant {
				f.options = variants
			}
		}
		var evidence []string
		if offer.Scope != "" {
			evidence = append(evidence, offer.Scope)
		}
		for _, field := range fields[form.variant] {
			s, spec := field.slot, field.spec
			if s.kind == pickSlot {
				options := []barOption{{key: "unset", label: "unset"}}
				for _, value := range form.choices(spec) {
					label := value
					if name := spec.ChoiceLabels[value]; name != "" && name != value {
						label = name + " · " + value
					}
					options = append(options, barOption{key: "value:" + value, label: label})
				}
				if spec.Nullable {
					options = append(options, barOption{key: "null", label: "null"})
				}
				if s.index(options) < 0 {
					s.selected = options[0]
				}
				value, _ := strings.CutPrefix(s.selected.key, "value:")
				v := form.slot(spec.Key)
				if s.selected.key == "null" {
					*v = actionFormValue{empty: formNull}
				} else if s.selected.key == "unset" {
					*v = actionFormValue{}
				} else if value != v.input.text() {
					form.set(spec.Key, value)
				}
				if q.slot == s {
					f.options = options
				}
			}
			value, present := form.value(spec.Key)
			if q.slot != s && present != formUnset {
				if present == formNull {
					value = "(null)"
				}
				evidence = append(evidence, spec.Label+" "+value)
			}
		}
		if variant != nil && q.slot != variant {
			evidence = append([]string{variants[form.variant].label}, evidence...)
		}
		if len(evidence) > 0 {
			f.evidence = []string{strings.Join(evidence, " · ")}
		}
		if p.local.WorkReceipt != nil {
			f.why = "check the previous control result first"
		} else if _, refusal := form.arguments(offer); refusal.text != "" {
			f.why = refusal.text
			for _, field := range fields[form.variant] {
				if field.spec.Key == refusal.field {
					f.refusalSlot = field.slot
					break
				}
			}
		}
		return f
	}
	q.perform = func(*model) tea.Cmd {
		args, _ := form.arguments(offer)
		return p.confirmWork(*c, args)
	}
	p.askInBar(q)
}
