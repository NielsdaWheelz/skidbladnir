package sessionui

import (
	"reflect"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type passageModelScope struct {
	target api.ReviewTarget
	epoch  string
}

func (p *passageView) modelScope() passageModelScope {
	t, c := p.latest.Target, p.latest.Conversation
	if t == nil || c == nil || !p.workScope(*t, p.latest.Epoch) || t.Account == "" || t.Thread == "" ||
		t.Thread != c.Thread || !c.MatchesAccount(t.Foreground.Provider, t.Account) {
		return passageModelScope{}
	}
	return passageModelScope{*t, p.latest.Epoch}
}

type passageModelOffers struct {
	model, effort *api.ReviewAvailableAction
}

func modelOffers(page api.ReviewPage) (offers passageModelOffers) {
	if page.Target == nil {
		return
	}
	for _, a := range page.AvailableActions {
		if a.Target != page.Target.Thread {
			continue
		}
		switch page.Target.Foreground.Provider {
		case "Codex":
			if a.Operation == "settings.update" {
				offers.model, offers.effort = &a, &a
			}
		case "Claude":
			switch a.Operation {
			case "model.set":
				offers.model = &a
			case "effort.set":
				offers.effort = &a
			}
		}
	}
	return
}

func modelChoices(offer *api.ReviewAvailableAction, key, model string) []string {
	if offer == nil || offer.Reason != "" || len(offer.Forms) != 1 {
		return nil
	}
	for _, field := range offer.Forms[0].Fields {
		if field.Key == key && field.Kind == "choice" {
			if field.DependsOn == "model" && model != "" {
				return field.ChoicesBy[model]
			}
			return field.Choices
		}
	}
	return nil
}

// A worker frame can poll repeatedly without a settings change. The scope,
// effective values and whole advertised offers are the settings observation.
type modelObservation struct {
	scope         passageModelScope
	model, effort string
	offers        passageModelOffers
}

func (p *passageView) observedModel() modelObservation {
	return modelObservation{p.modelScope(), p.latest.Model, p.latest.Effort, modelOffers(p.latest)}
}

func (p *passageView) openModel() tea.Cmd {
	if r := p.local.WorkReceipt; r != nil {
		switch r.Action.Operation {
		case "settings.update", "model.set", "effort.set":
			return p.workRequest(r, false)
		}
		p.fail("check the previous control result first")
		return nil
	}
	p.browser.status.begin()
	seen := p.observedModel()
	if seen.scope.epoch == "" || seen.model == "" {
		p.fail("live model unavailable")
		return nil
	}
	if next := p.modelNext; next != nil {
		if next.owner.current(p.browser) {
			p.fail("reading effective settings · reopen model when ready")
			return nil
		}
		p.modelNext = nil
	}
	models := modelChoices(seen.offers.model, "model", "")
	if seen.scope.target.Foreground.Provider == "Codex" {
		if len(models) == 0 || seen.offers.model.Current != seen.model {
			p.fail("model or effort changes unavailable")
			return nil
		}
		p.askCodexModel(seen, models)
	} else {
		efforts := modelChoices(seen.offers.effort, "effort", seen.model)
		switch {
		case len(models) != 0 && seen.offers.model.Current == seen.model:
			p.askClaudeModel(seen, models, len(efforts) != 0)
		case len(efforts) != 0:
			p.askClaudeEffort(seen, efforts)
		default:
			p.fail("model or effort changes unavailable")
		}
	}
	return nil
}

func modelOptions(names []string) []barOption {
	options := make([]barOption, len(names))
	for i, name := range names {
		options[i] = barOption{key: name, label: name}
	}
	return options
}

func (p *passageView) modelFacts(seen modelObservation) barFacts {
	if !reflect.DeepEqual(seen, p.observedModel()) {
		return barFacts{ended: statusFailure{"settings changed · reopen model"}}
	}
	if p.local.WorkReceipt != nil || p.workBusy {
		return barFacts{why: "check the previous control result first"}
	}
	return barFacts{grant: seen.scope.epoch}
}

func (p *passageView) askCodexModel(seen modelObservation, models []string) {
	modelSlot := &slot{kind: pickSlot, selected: barOption{key: seen.model}}
	effortSlot := &slot{kind: pickSlot, selected: barOption{key: seen.effort}}
	if !slices.Contains(models, seen.model) {
		models = append([]string{seen.model}, models...)
	}
	modelsShown := modelOptions(models)
	effortModel := seen.model
	q := &question{verb: "use", slots: []*slot{modelSlot, effortSlot}}
	q.check = func(*model) barFacts {
		f := p.modelFacts(seen)
		if f.ended != nil || f.why != "" {
			return f
		}
		name := modelSlot.selected.key
		levels := modelChoices(seen.offers.effort, "effort", name)
		if name == seen.model && len(seen.offers.effort.CurrentEfforts) != 0 {
			levels = seen.offers.effort.CurrentEfforts
		}
		if name != effortModel {
			effortModel = name
			effortSlot.input, effortSlot.query = nil, ""
			if !slices.Contains(levels, effortSlot.selected.key) {
				effortSlot.selected = barOption{}
			}
		}
		effort := effortSlot.selected.key
		if q.slot == modelSlot {
			f.options = modelsShown
			if effort != "" {
				f.evidence = []string{"at " + effort}
			}
		} else {
			f.subject, f.label, f.options = name, "at", modelOptions(levels)
		}
		switch {
		case !slices.Contains(models, name):
			f.why, f.refusalSlot = "choose an offered model", modelSlot
		case effort == "":
			f.why, f.refusalSlot = "choose an effort", effortSlot
		case name == seen.model && effort == seen.effort:
			f.why = "model and effort already in use"
		case !slices.Contains(modelChoices(seen.offers.effort, "effort", name), effort):
			f.why, f.refusalSlot = "choose an offered effort for this model", effortSlot
		}
		return f
	}
	q.perform = func(*model) tea.Cmd {
		return p.applyModelChoice(seen.scope, *seen.offers.model, modelSlot.selected.key, effortSlot.selected.key)
	}
	p.askInBar(q)
}

func (p *passageView) askClaudeModel(seen modelObservation, models []string, canSetEffort bool) {
	pick := &slot{kind: pickSlot}
	if canSetEffort {
		models = append([]string{seen.model}, models...)
		pick.selected = barOption{key: seen.model}
	}
	options := modelOptions(models)
	q := &question{verb: "use", slot: pick}
	q.check = func(*model) barFacts {
		f := p.modelFacts(seen)
		f.options = options
		if f.why == "" && !slices.Contains(models, pick.selected.key) {
			f.why = "choose an offered model"
		}
		if pick.selected.key == seen.model {
			f.evidence = []string{"keep model · choose effort next"}
		}
		return f
	}
	q.perform = func(*model) tea.Cmd {
		name := pick.selected.key
		if name == seen.model {
			p.askClaudeEffort(seen, modelChoices(seen.offers.effort, "effort", name))
			return nil
		}
		cmd := p.applyModelChoice(seen.scope, *seen.offers.model, name, "")
		if cmd != nil {
			p.modelNext = &modelFollow{
				owner: q.place.(readerQuestion), id: p.local.WorkReceipt.ID, was: seen.model, requested: name,
			}
		}
		return cmd
	}
	p.askInBar(q)
}

func (p *passageView) askClaudeEffort(seen modelObservation, efforts []string) {
	if len(efforts) == 0 {
		return
	}
	pick := &slot{kind: pickSlot, label: "at"}
	current := seen.offers.effort.Current
	if slices.Contains(efforts, current) {
		pick.selected = barOption{key: current}
	}
	options := modelOptions(efforts)
	q := &question{verb: "use", slot: pick}
	q.check = func(*model) barFacts {
		f := p.modelFacts(seen)
		f.subject, f.options = seen.model, options
		if f.why == "" {
			switch {
			case !slices.Contains(efforts, pick.selected.key):
				f.why = "choose an offered effort"
			case pick.selected.key == current:
				f.why = "effort already in use"
			}
		}
		return f
	}
	q.perform = func(*model) tea.Cmd {
		return p.applyModelChoice(seen.scope, *seen.offers.effort, "", pick.selected.key)
	}
	p.askInBar(q)
}

func (p *passageView) applyModelChoice(scope passageModelScope, offer api.ReviewAvailableAction, name, effort string) tea.Cmd {
	var form passageActionForm
	if name != "" {
		form.set("model", name)
	}
	if effort != "" {
		form.set("effort", effort)
	}
	args, problem := form.arguments(offer)
	if problem.text != "" {
		p.fail(problem.text)
		return nil
	}
	cmd := p.confirmWork(passageWorkConfirmation{offer: offer, target: scope.target, epoch: scope.epoch}, args)
	if cmd == nil {
		p.fail(p.workNotice)
	}
	return cmd
}

type modelFollowPhase uint8

const (
	modelWriting modelFollowPhase = iota
	modelDrainingRead
	modelReading
)

// A Claude model write never carries an effort. The next bar can only use a
// root read made after the settled receipt, and only in the same reader.
type modelFollow struct {
	owner              readerQuestion
	id, was, requested string
	phase              modelFollowPhase
}

func (p *passageView) observeModelResult(result passageWorkResult) tea.Cmd {
	follow := p.modelNext
	if follow == nil || result.view != p || result.id != follow.id || p.local.WorkReceipt != nil {
		return nil
	}
	if result.refused != "" || result.receipt.State != "applied" || !follow.owner.current(p.browser) || !p.browser.outerFocused() {
		p.modelNext = nil
		return nil
	}
	if p.latestReading {
		follow.phase = modelDrainingRead
		return nil
	}
	follow.phase = modelReading
	return p.read(passageLatest, "", nil)
}

func (p *passageView) refreshModel() tea.Cmd {
	follow := p.modelNext
	if follow == nil || follow.phase == modelWriting {
		return nil
	}
	if !follow.owner.current(p.browser) || !p.browser.outerFocused() || p.browser.bar != nil {
		p.modelNext = nil
		return nil
	}
	if follow.phase == modelDrainingRead {
		follow.phase = modelReading
		return p.read(passageLatest, "", nil)
	}
	p.modelNext = nil
	seen := p.observedModel()
	if seen.scope.epoch == "" || seen.model == "" || seen.model == follow.was ||
		seen.offers.model != nil && seen.offers.model.Current != seen.model ||
		seen.model != follow.requested && (seen.offers.model == nil || slices.Contains(seen.offers.model.Choices, follow.requested)) {
		p.fail("effective model not verified · reopen model")
		return nil
	}
	if options := modelChoices(seen.offers.effort, "effort", seen.model); len(options) != 0 {
		p.askClaudeEffort(seen, options)
	}
	return nil
}
