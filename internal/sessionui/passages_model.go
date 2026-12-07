package sessionui

import (
	"encoding/json"
	"reflect"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

type passageModelScope struct {
	target api.ReviewTarget
	epoch  string
}

func (p *passageView) modelScope() passageModelScope {
	t, c := p.latest.Target, p.latest.Conversation
	if !p.workCurrent || t == nil || c == nil || p.latest.Epoch == "" || t.Account == "" || t.Thread == "" ||
		t.Session != p.ref.SessionRef() || t.PaneID != p.ref.PaneID || t.Thread != c.Thread || !c.MatchesAccount(t.Foreground.Provider, t.Account) {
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
	for i := range page.AvailableActions {
		a := &page.AvailableActions[i]
		if a.Target != page.Target.Thread {
			continue
		}
		switch page.Target.Foreground.Provider {
		case "Codex":
			if a.Operation == "settings.update" {
				offers.model, offers.effort = a, a
			}
		case "Claude":
			switch a.Operation {
			case "model.set":
				offers.model = a
			case "effort.set":
				offers.effort = a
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
			form := passageActionForm{values: map[string]string{"model": model}}
			return form.choices(field)
		}
	}
	return nil
}

type passageModelPicker struct {
	scope                                passageModelScope
	offers                               passageModelOffers
	base, model, effort                  string
	receipt                              *passageWorkReceipt // the editor journal owns the sole outstanding action
	applied, status                      string
	waiting, priorRead, stale, dismissed bool
	statusFailed                         bool
}

func (p *passageView) modelOpen() bool {
	return p.modelPicker != nil && !p.modelPicker.dismissed
}

func (k *passageModelPicker) load(page api.ReviewPage) {
	k.offers = modelOffers(page)
	k.base, k.model, k.effort = page.Model, page.Model, ""
	if a := k.offers.effort; a != nil && a.Operation == "effort.set" {
		k.effort = a.Current
	}
}

func (p *passageView) openModel() tea.Cmd {
	p.browser.status.begin()
	if k := p.modelPicker; k != nil {
		k.dismissed = false
		return nil
	}
	k := &passageModelPicker{scope: p.modelScope()}
	k.load(p.latest)
	if r := p.local.WorkReceipt; r != nil {
		switch r.Action.Operation {
		case "settings.update", "model.set", "effort.set":
			k.receipt = r
			k.scope = passageModelScope{r.Target, r.Epoch}
			// A reopened journal has the original action, but no retained pre-change model.
			k.base = ""
		}
	}
	p.modelPicker = k
	if k.scope.epoch == "" {
		k.stale, k.status = true, "live model unavailable"
	} else if p.modelScope() != k.scope {
		k.stale, k.status = true, "writer changed"
	}
	return nil
}

func (k *passageModelPicker) outcome(message string) string {
	if k.applied == "" {
		return message
	}
	return k.applied + " · " + message
}

// Only an accepted root page can supply the effort offer after a Claude model change.
// A read already in flight at settlement may still describe the previous model.
func (p *passageView) refreshModel() tea.Cmd {
	k := p.modelPicker
	if k == nil || k.stale {
		return nil
	}
	switch {
	case k.scope.epoch == "" || p.modelScope() != k.scope:
		k.stale, k.status = true, "writer changed · reopen model"
	case k.receipt != nil:
		return nil
	case k.waiting:
		if k.priorRead {
			k.priorRead = false
			return p.read(passageLatest, "", nil)
		}
		offers := modelOffers(p.latest)
		// Claude offers aliases only for models other than its effective model.
		// Always show the actual effective name before accepting a second enter.
		if p.latest.Model == "" || p.latest.Model == k.base || offers.model != nil && offers.model.Current != p.latest.Model ||
			p.latest.Model != k.model && (offers.model == nil || slices.Contains(offers.model.Choices, k.model)) {
			k.stale, k.status = true, "model changed again · reopen model"
			return nil
		}
		k.waiting = false
		k.load(p.latest)
		if len(modelChoices(k.offers.effort, "effort", k.model)) == 0 {
			k.stale, k.status = true, "effort unavailable for this model"
		} else {
			k.status, k.statusFailed = "choose effort", false
		}
	case p.latest.Model != k.base || !reflect.DeepEqual(k.offers, modelOffers(p.latest)):
		k.stale, k.status = true, "choices changed · reopen model"
	}
	return nil
}

func stepModelChoice(choices []string, current string, step int) string {
	if len(choices) == 0 {
		return current
	}
	i := slices.Index(choices, current)
	if i < 0 && step < 0 {
		i = 0
	}
	return choices[(i+step+len(choices))%len(choices)]
}

func (p *passageView) modelKey(key tea.KeyPressMsg) tea.Cmd {
	k := p.modelPicker
	code := key.String()
	switch code {
	case "esc", "ctrl+c":
		if k.receipt != nil {
			k.dismissed = true
			p.inform(k.outcome("open model to check result"))
		} else {
			p.modelPicker = nil
			if k.applied != "" {
				p.inform(k.applied)
			}
		}
		return nil
	case "r":
		if k.receipt != nil && k.receipt == p.local.WorkReceipt {
			return p.workRequest(k.receipt, false)
		}
	case "p":
		if k.receipt == nil && (p.local.Switch != nil || !k.stale && !k.waiting && p.modelScope() == k.scope && len(p.switchOptions()) > 0) {
			p.modelPicker = nil
			return p.openSwitch()
		}
	}
	if k.stale || k.receipt != nil || k.waiting {
		return nil
	}
	p.refreshModel()
	if k.stale {
		return nil
	}
	codex := k.scope.target.Foreground.Provider == "Codex"
	models := modelChoices(k.offers.model, "model", "")
	efforts := modelChoices(k.offers.effort, "effort", k.model)
	switch code {
	case "left", "right":
		if len(models) == 0 || k.applied != "" {
			return nil
		}
		if k.base != "" && !slices.Contains(models, k.base) {
			models = append([]string{k.base}, models...)
		}
		step := 1
		if code == "left" {
			step = -1
		}
		k.model = stepModelChoice(models, k.model, step)
		if codex {
			levels := modelChoices(k.offers.effort, "effort", k.model)
			if !slices.Contains(levels, k.effort) {
				k.effort = stepModelChoice(levels, "", 1)
			}
		}
	case "up", "down":
		if codex || k.model == k.base {
			step := 1
			if code == "up" {
				step = -1
			}
			k.effort = stepModelChoice(efforts, k.effort, step)
		}
	case "enter":
		if p.local.WorkReceipt != nil || p.workBusy {
			k.status, k.statusFailed = "another control is pending", true
			return nil
		}
		var offer *api.ReviewAvailableAction
		values := make(map[string]string)
		switch {
		case codex && slices.Contains(efforts, k.effort):
			offer = k.offers.model
			values["model"], values["effort"] = k.model, k.effort
		case !codex && k.model != k.base && slices.Contains(models, k.model):
			offer = k.offers.model
			values["model"] = k.model
		case !codex && k.model == k.base && slices.Contains(efforts, k.effort) && k.effort != k.offers.effort.Current:
			offer = k.offers.effort
			values["effort"] = k.effort
		default:
			return nil
		}
		form := passageActionForm{values: values}
		args, problem := form.arguments(*offer)
		if problem != "" {
			k.status, k.statusFailed = problem, true
			return nil
		}
		cmd := p.confirmWork(passageWorkConfirmation{offer: *offer, target: k.scope.target, epoch: k.scope.epoch}, args)
		if cmd == nil {
			k.status, k.statusFailed = p.workNotice, p.workNoticeFailed
		} else {
			k.receipt, k.status = p.local.WorkReceipt, ""
		}
		return cmd
	}
	return nil
}

func (p *passageView) observeModelResult(result passageWorkResult) {
	k := p.modelPicker
	if k == nil || k.receipt == nil || result.view != p || result.id != k.receipt.ID {
		return
	}
	r := k.receipt
	scope := passageModelScope{r.Target, r.Epoch}
	var model, effort string
	_ = json.Unmarshal(r.Action.Arguments["model"], &model)
	_ = json.Unmarshal(r.Action.Arguments["effort"], &effort)
	label := "model " + model
	switch r.Action.Operation {
	case "effort.set":
		label = "effort " + effort
	case "settings.update":
		label += " · effort " + effort
	}
	if result.refused != "" && p.local.WorkReceipt == nil {
		p.fail(k.outcome(label + " refused · " + displaytext.SingleLine(result.refused)))
		p.modelPicker = nil
		return
	}
	got := result.receipt
	matched := result.err == nil && got.ActionID == r.ID && got.Target == r.Target && got.Epoch == r.Epoch
	if !matched || p.local.WorkReceipt != nil {
		k.status, k.statusFailed = label+" · result unknown", true
		if matched {
			k.status = label + " " + got.State
		}
		if k.dismissed {
			p.fail(k.outcome(k.status + " · check result in model"))
		}
		return
	}
	k.receipt = nil
	message := label + " " + got.State
	if got.Reason != "" {
		message += " · " + displaytext.NativeActionReason(got.Reason)
	}
	if r.Action.Operation == "model.set" && got.State == "applied" && !k.dismissed && !k.stale && p.modelScope() == scope {
		k.applied, k.model, k.status, k.statusFailed = message, model, "reading allowed efforts…", false
		k.waiting, k.priorRead = true, p.latestReading
		return
	}
	p.result(k.outcome(message), got.State != "applied")
	if k.stale || p.modelScope() != scope {
		p.appendResult(" · original writer")
	}
	p.modelPicker = nil
}

func (p *passageView) modelPanel() *passagePanel {
	if !p.modelOpen() {
		return nil
	}
	k := p.modelPicker
	panel := &passagePanel{title: "model", fill: p.ground.raise, hint: "esc close", status: k.status, statusFailed: k.statusFailed || k.stale}
	add := func(label string) {
		panel.rows = append(panel.rows, line{{text: "  " + displaytext.SingleLine(label)}})
	}
	if k.applied != "" {
		add(k.applied)
	}
	if k.receipt != nil {
		if k.stale {
			add("original writer · " + k.scope.target.Profile)
		}
		panel.status = defaultLabel(k.status, "checking result…")
		add("r  check result")
		return panel
	}
	if k.stale || k.waiting {
		if p.local.Switch != nil {
			add("p  check provider handoff")
		}
		return panel
	}
	movable := len(modelChoices(k.offers.model, "model", "")) > 0 && k.applied == ""
	label := "model  "
	if movable {
		label = "←→ " + label
	}
	add(label + defaultLabel(k.model, "unavailable"))
	levels := modelChoices(k.offers.effort, "effort", k.model)
	selection := defaultLabel(k.effort, "choose")
	switch {
	case k.scope.target.Foreground.Provider == "Claude" && k.model != k.base:
		add("effort after model change")
		panel.hint = "enter apply model · esc close"
	case len(levels) != 0:
		add("↑↓ effort  " + selection)
		if slices.Contains(levels, k.effort) && (k.scope.target.Foreground.Provider == "Codex" || k.effort != k.offers.effort.Current) {
			panel.hint = "enter apply · esc close"
		}
	case !movable:
		add("no model changes offered")
	default:
		add("effort unavailable")
	}
	if p.local.Switch != nil {
		add("p  check provider handoff")
	} else if len(p.switchOptions()) > 0 {
		add("p  change provider…")
	}
	return panel
}
