package sessionui

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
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
	if a := k.offers.effort; a != nil {
		if a.Operation == "effort.set" {
			k.effort = a.Current
		} else if slices.Contains(k.levels(), page.Effort) {
			k.effort = page.Effort
		}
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

func (k *passageModelPicker) levels() []string {
	if a := k.offers.effort; a != nil && a.Operation == "settings.update" && k.model == a.Current {
		return a.CurrentEfforts
	}
	return modelChoices(k.offers.effort, "effort", k.model)
}

func (p *passageView) modelChange(models, levels []string) *api.ReviewAvailableAction {
	k := p.modelPicker
	if p.local.WorkReceipt != nil || p.workBusy {
		return nil
	}
	switch {
	case k.scope.target.Foreground.Provider == "Codex":
		if (k.model != p.latest.Model || k.effort != p.latest.Effort) && slices.Contains(levels, k.effort) &&
			slices.Contains(modelChoices(k.offers.effort, "effort", k.model), k.effort) {
			return k.offers.model
		}
	case k.model != k.base:
		if slices.Contains(models, k.model) {
			return k.offers.model
		}
	case slices.Contains(levels, k.effort) && k.effort != k.offers.effort.Current:
		return k.offers.effort
	}
	return nil
}

func (p *passageView) modelKey(key tea.KeyPressMsg) tea.Cmd {
	k := p.modelPicker
	code := key.String()
	switch code {
	case "esc", "ctrl+c":
		if k.receipt != nil {
			k.dismissed = true
			p.fail(k.outcome("open model to check result"))
		} else {
			p.modelPicker = nil
			if k.applied != "" {
				p.receipt(k.applied)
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
	efforts := k.levels()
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
			levels := k.levels()
			if !slices.Contains(levels, k.effort) {
				k.effort = stepModelChoice(levels, "", 1)
			}
		}
	case "up", "down":
		if len(efforts) > 0 && (codex || k.model == k.base) {
			i := slices.Index(efforts, k.effort)
			if code == "down" {
				i--
			} else if i < 0 {
				i = len(efforts) - 1
			} else {
				i++
			}
			k.effort = efforts[min(len(efforts)-1, max(0, i))]
		}
	case "enter":
		offer := p.modelChange(models, efforts)
		if offer == nil {
			return nil
		}
		form := passageActionForm{values: map[string]string{"model": k.model, "effort": k.effort}}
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

func (p *passageView) modelFoot(width int) [3]line {
	k := p.modelPicker
	models := modelChoices(k.offers.model, "model", "")
	levels := k.levels()
	choosing := !k.stale && !k.waiting && k.receipt == nil
	movable := choosing && k.applied == "" && len(models) > 0
	model := line{{text: "  model   ", role: quietRole}, {text: displaytext.SingleLine(k.model), bold: true}}
	if movable {
		if k.base != "" && !slices.Contains(models, k.base) {
			models = append([]string{k.base}, models...)
		}
		strip := line{model[0]}
		var picked span
		for _, name := range models {
			part := span{text: displaytext.SingleLine(name), role: quietRole}
			if name == k.model {
				part.text, part.role, part.bold = "‹ "+part.text+" ›", goldRole, true
				picked = part
			}
			if len(strip) > 1 {
				strip = append(strip, span{text: "   "})
			}
			strip = append(strip, part)
		}
		model = strip
		if strip.width() > width && picked.text != "" {
			i := max(0, slices.Index(models, k.model))
			label := displaytext.SingleLine(k.model)
			room := width - ansi.StringWidth(model[0].text)
			if room < 5 {
				model[0].text, room = "model ", width-6
			}
			if room < ansi.StringWidth(picked.text) {
				picked.text = "‹" + ansi.Truncate(label, room-2, "…") + "›"
			}
			model = line{model[0], picked}
			for _, name := range models[i+1:] {
				part := "   " + displaytext.SingleLine(name)
				if model.width()+ansi.StringWidth(part) > width {
					break
				}
				model = append(model, span{text: part, role: quietRole})
			}
		}
	}
	effort := line{{text: "  effort  ", role: quietRole}}
	was := ""
	var keys []string
	switch {
	case k.receipt != nil:
		status := defaultLabel(k.status, "checking result…")
		if k.stale {
			status += " · original writer " + p.browser.profileIdentity(p.ref.Machine, k.scope.target.Foreground.Provider, k.scope.target.Profile).Mark()
		}
		effort = append(effort, span{text: displaytext.SingleLine(status), role: quietRole})
		if k.receipt == p.local.WorkReceipt {
			keys = append(keys, "r check result")
		}
	case k.stale || k.waiting:
		effort = append(effort, span{text: displaytext.SingleLine(k.status), role: quietRole})
		if p.local.Switch != nil {
			keys = append(keys, "p check provider handoff")
		}
	default:
		if offer := p.modelChange(models, levels); offer != nil {
			label := "enter apply"
			if offer.Operation == "model.set" {
				label += " model"
			}
			keys = append(keys, label)
		}
		if movable {
			keys = append(keys, "←→ model")
		}
		switch {
		case k.scope.target.Foreground.Provider == "Claude" && k.model != k.base:
			effort = append(effort, span{text: "effort after model change", role: quietRole})
		case len(levels) == 0:
			effort = append(effort, span{text: "effort unavailable", role: quietRole})
		default:
			if effort.width()+len(levels) > width {
				effort = nil
			}
			pick := slices.Index(levels, k.effort)
			bars := []rune("▁▂▃▄▅▆▇█")
			for i := range levels {
				role := quietRole
				if i <= pick {
					role = goldRole
				}
				bar := (8*(i+1)+len(levels)-1)/len(levels) - 1
				effort = append(effort, span{text: string(bars[bar]), role: role})
			}
			if k.effort != "" {
				effort = append(effort, span{text: "  " + displaytext.SingleLine(k.effort), bold: true})
			}
			if current := p.latest.Effort; current != "" && current != k.effort {
				was = "was " + current
			}
			if k.statusFailed && k.status != "" {
				effort = append(effort, span{text: " · " + displaytext.SingleLine(k.status), role: emberRole})
			}
			keys = append(keys, "↑↓ effort")
		}
		if p.local.Switch != nil {
			keys = append(keys, "p check provider handoff")
		} else if len(p.switchOptions()) != 0 {
			keys = append(keys, "p provider…")
		}
	}
	keys = append(keys, "esc close")
	for len(keys) > 2 && ansi.StringWidth(strings.Join(keys, " · ")) > width {
		keys = append(keys[:len(keys)-2], keys[len(keys)-1])
	}
	if len(keys) == 2 && ansi.StringWidth(strings.Join(keys, " · ")) > width {
		keys = keys[:1]
	}
	if ansi.StringWidth(was)+effort.width()+1 > width {
		was = ""
	}
	return [3]line{model, frameLine(effort, was, width), keyWords(strings.Join(keys, " · "))}
}
