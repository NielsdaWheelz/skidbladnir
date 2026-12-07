package sessionui

import (
	"fmt"
	"net"
	"net/http"
	"strconv"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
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
	p.notice = ""
	return func() tea.Msg {
		var result api.TerminalListeners
		err := p.client.Review(d.ctx, target.Machine, http.MethodPost, "/v1/sessions/"+target.TmuxID+"/terminal/"+op, input, &result)
		return passageTerminalEvent{view: p, drawer: d, servers: &result, err: err}
	}
}

func (p *passageView) listenerKey(k string) tea.Cmd {
	d := p.terminalDrawer
	if d.mode == "listener-wait" {
		return nil
	}
	switch k {
	case "esc":
		p.notice = ""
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
				p.notice = reason
				return nil
			}
			d.mode = "listener-confirm"
			p.notice = ""
		}
	case "y":
		if d.mode == "listener-confirm" {
			return p.requestListeners(d.servers[d.row].Identity)
		}
	}
	return nil
}

func (p *passageView) paintListeners(line func(int, string)) {
	d := p.terminalDrawer
	line(1, "local listeners · "+d.choice.label)
	if d.mode == "listener-wait" {
		line(3, "checking selected terminal…")
		return
	}
	if d.mode == "listener-confirm" {
		row := d.servers[d.row]
		line(3, fmt.Sprintf("stop %s · pid %d?", row.Command, row.PID))
		line(4, net.JoinHostPort(row.Address, strconv.Itoa(row.Port)))
		line(p.height-2, "y send TERM · esc cancel")
		return
	}
	room := max(1, p.height-6)
	top := max(0, d.row-room+1)
	for i := top; i < min(len(d.servers), top+room); i++ {
		row := d.servers[i]
		marker := "  "
		if i == d.row {
			marker = "› "
		}
		line(3+i-top, fmt.Sprintf("%s%s · %s · pid %d", marker, net.JoinHostPort(row.Address, strconv.Itoa(row.Port)), row.Command, row.PID))
	}
	if len(d.servers) == 0 && p.notice == "" {
		line(3, "no local TCP listeners in this shell")
	}
	line(p.height-2, "↑↓ choose · enter review stop · r refresh · esc back")
}
