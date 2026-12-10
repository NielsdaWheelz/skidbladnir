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

func (p *passageView) requestListeners(selection string) tea.Cmd {
	d := p.terminalDrawer
	target := d.choice.target
	input := map[string]string{"identityToken": target.IdentityToken, "paneId": target.PaneID, "generation": target.Generation}
	op := "listeners"
	if selection != "" {
		op = "stop-listener"
		input["listener"] = selection
	}
	d.mode = "listener-wait"
	operation := p.browser.status.begin()
	return func() tea.Msg {
		var result api.TerminalListeners
		err := p.client.Review(d.ctx, target.Machine, http.MethodPost, "/v1/sessions/"+target.TmuxID+"/terminal/"+op, input, &result)
		return passageTerminalEvent{view: p, drawer: d, listenerOperation: operation, servers: &result, err: err}
	}
}

func (p *passageView) listenerKey(k string) tea.Cmd {
	d := p.terminalDrawer
	if d.mode == "listener-wait" {
		return nil
	}
	switch k {
	case "n", "esc":
		if k == "n" && d.mode != "listener-confirm" {
			return nil
		}

		if d.mode == "listener-confirm" {
			d.mode = "listeners"
		} else {
			d.mode = "actions"
		}
	case "r":
		return p.requestListeners("")
	case "up", "down":
		if d.mode == "listeners" && len(d.servers) > 0 {
			if k == "up" {
				d.row = max(0, d.row-1)
			} else {
				d.row = min(len(d.servers)-1, d.row+1)
			}
		}
	case "enter":
		if d.mode == "listeners" && len(d.servers) > 0 {
			if reason := d.servers[d.row].Refusal; reason != "" {
				p.fail(reason)
				return nil
			}
			d.mode = "listener-confirm"

		}
	case "y":
		if d.mode == "listener-confirm" && p.browser.statusCanConfirm() {
			return p.requestListeners(d.servers[d.row].Identity)
		}
	}
	return nil
}

func (p *passageView) listenersPage() pageContent {
	d := p.terminalDrawer
	page := pageContent{title: "local listeners · " + displaytext.SingleLine(d.choice.label)}
	if d.mode == "listener-wait" {
		page.empty = "reading local listeners…"
		return page
	}
	if p.browser.status.result() == nil {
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
