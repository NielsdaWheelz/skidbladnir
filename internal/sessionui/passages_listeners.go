package sessionui

import (
	"fmt"
	"net"
	"net/http"
	"strconv"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

func (p *passageView) requestListeners(d *passageTerminal, selection string) tea.Cmd {
	target := d.choice.target
	input := struct {
		IdentityToken string `json:"identityToken"`
		PaneID        string `json:"paneId"`
		Generation    string `json:"generation"`
		Listener      string `json:"listener,omitempty"`
	}{target.IdentityToken, target.PaneID, target.Generation, selection}
	op := "listeners"
	if selection != "" {
		op = "stop-listener"
	}
	d.mode = "listener-wait"
	operation := p.browser.status.begin()
	return func() tea.Msg {
		var result api.TerminalListeners
		err := p.client.Review(d.ctx, target.Machine, http.MethodPost, "/v1/sessions/"+target.TmuxID+"/terminal/"+op, input, &result)
		return passageTerminalEvent{view: p, drawer: d, listenerOperation: operation, listenerStop: selection != "", servers: &result, err: err}
	}
}

func (p *passageView) listenerKey(k string) tea.Cmd {
	d := p.terminalDrawer
	if d.mode == "listener-wait" {
		return nil
	}
	switch k {
	case "esc":
		d.mode = "actions"
	case "r":
		return p.requestListeners(d, "")
	case "up", "down":
		if len(d.servers) > 0 {
			if k == "up" {
				d.row = max(0, d.row-1)
			} else {
				d.row = min(len(d.servers)-1, d.row+1)
			}
		}
	case "enter":
		if len(d.servers) == 0 {
			return nil
		}
		row := d.servers[d.row]
		if row.Refusal != "" {
			p.fail(row.Refusal)
			return nil
		}
		target := d.choice.target
		p.askInBar(&question{verb: "stop", destructive: true, check: func(*model) barFacts {
			if p.terminalDrawer != d || d.mode != "listeners" || d.choice.target != target || d.row >= len(d.servers) || d.servers[d.row] != row || row.Identity == "" {
				return barFacts{ended: statusFailure{"shell or listener changed · refresh and select again"}}
			}
			return barFacts{subject: "‹" + row.Command + "›", evidence: []string{fmt.Sprintf("%s · pid %d", listenerAddress(row), row.PID)}}
		}, perform: func(*model) tea.Cmd { return p.requestListeners(d, row.Identity) }})
	}
	return nil
}

func (p *passageView) acceptListeners(event passageTerminalEvent) {
	d, reply := event.drawer, event.servers
	d.mode = "listeners"
	var result statusResult
	switch {
	case event.err != nil:
		result = statusUnconfirmed{"listener request unconfirmed · r refresh on the local host"}
	case reply.Outcome == api.TerminalListenerRefused && reply.Refusal != "":
		result = statusFailure{reply.Refusal}
	case reply.Outcome == api.TerminalStopRequested && event.listenerStop:
		result = statusReceipt{"stop requested · r refresh"}
	case reply.Outcome == api.TerminalListenersListed && !event.listenerStop:
		d.servers, d.row = reply.Rows, 0
	default:
		result = statusFailure{"invalid listener reply · r refresh"}
	}
	p.browser.status.finish(event.listenerOperation, result)
}

func (p *passageView) listenersPage() pageContent {
	d := p.terminalDrawer
	page := pageContent{title: "local listeners · " + displaytext.SingleLine(d.choice.label)}
	if d.mode == "listener-wait" {
		page.empty = "checking terminal listeners…"
	} else if p.browser.status.result() == nil {
		page.empty = "no local tcp listeners in this shell"
	}
	for _, row := range d.servers {
		page.rows = append(page.rows, line{{text: fmt.Sprintf("%s · %s · pid %d",
			listenerAddress(row), displaytext.SingleLine(row.Command), row.PID)}})
	}
	return page
}

func listenerAddress(row api.TerminalListener) string {
	return net.JoinHostPort(row.Address, strconv.Itoa(row.Port))
}
