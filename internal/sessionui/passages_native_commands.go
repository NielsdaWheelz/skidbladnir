package sessionui

import (
	"reflect"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview/identity"
)

// Discovered names provide labels. The corresponding capability or native
// action must independently authorize an invocation on this conversation.
func (p *passageView) providerCommands() []passageCommand {
	provider := "provider"
	if p.latest.Conversation != nil {
		provider = identity.Provider(p.latest.Conversation.Provider).Mark()
	}
	var commands []passageCommand
	known := make(map[string]bool)
	for _, entry := range []struct{ name, cap string }{{"goal", api.ReviewComposerGoalCapability}, {"compact", api.ReviewComposerCompactionCapability}, {"clear", api.ReviewFreshContextCapability}} {
		if (entry.name == "clear" && p.note) || !slices.Contains(p.latest.Capabilities, entry.cap) {
			continue
		}
		known[entry.name] = true
		commands = append(commands, passageCommand{id: "typed:" + entry.name, name: entry.name, label: entry.name, owner: provider, takesArgs: entry.name != "clear", run: func(arg string) tea.Cmd { return p.typedCommand(entry.name, arg) }})
	}
	skills := make(map[string]string)
	for _, w := range p.latest.Work {
		if w.Kind == "skill" {
			skills[w.ID] = w.Label
		}
	}
	offered := make(map[string][]api.ReviewAvailableAction)
	for _, offer := range p.latest.AvailableActions {
		var name string
		switch offer.Operation {
		case "feedback.upload":
			known["feedback"] = true
			commands = append(commands, passageCommand{id: "typed:feedback", name: "feedback", label: "feedback", owner: provider, reason: offer.Reason, offer: &offer, takesArgs: true, run: func(arg string) tea.Cmd { return p.openFeedback(offer, arg, nil) }})
			continue
		case "input.skill":
			name = skills[offer.Target]
			if name == "" {
				name = offer.Target
			}
		case "claude.diagnostics.session_doctor":
			name = "doctor"
		case "claude.diagnostics.session_debug":
			name = "debug"
		default:
			continue
		}
		offered[name] = append(offered[name], offer)
	}
	seen := make(map[string]bool)
	for _, native := range p.latest.Commands {
		name := strings.TrimPrefix(native.Name, "/")
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if len(offered[name]) == 0 && !known[name] {
			commands = append(commands, passageCommand{id: "discovered:" + name, name: name, label: name, owner: provider, reason: "listed by provider · no verified action"})
		}
		for _, offer := range offered[name] {
			label := name
			if path := offer.Target; offer.Operation == "input.skill" && path != name {
				label += " · " + path
			}
			reason := offer.Reason
			if reason == "" && !actionFormSupported(offer) {
				reason = "control details unavailable in this client"
			}
			textField := len(offer.Forms) == 1 && len(offer.Forms[0].Fields) == 1 && offer.Forms[0].Fields[0].Key == "text" && offer.Forms[0].Fields[0].Kind == "text"
			commands = append(commands, passageCommand{id: "native:" + offer.Operation + "\x00" + offer.Target, name: name, label: label, owner: provider, reason: reason, help: strings.TrimSpace(native.Description + " " + native.ArgumentHint), offer: &offer, takesArgs: textField, run: func(arg string) tea.Cmd {
				cmd := p.openOfferedAction(offer)
				if arg != "" && p.work != nil && p.work.confirm != nil && reflect.DeepEqual(p.work.confirm.offer, offer) {
					p.work.confirm.form.values = map[string]string{"text": arg}
					p.work.confirm.form.caret = len(arg)
				}
				return cmd
			}})
		}
	}
	return commands
}
