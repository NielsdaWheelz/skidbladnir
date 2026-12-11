package sessionui

import (
	"cmp"
	"path/filepath"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (p *passageView) askDrawerShell(d *passageTerminal) {
	m := p.browser
	landing := drawerLanding{p, d}
	for _, f := range m.launches {
		if f.foreground != nil && f.foreground.after == landing {
			p.askInBar(f.foreground.watch)
			return
		}
	}
	if p.live == nil || p.latest.Target == nil || !p.live.Valid() || !filepath.IsAbs(p.latest.WorkspaceCWD) {
		p.fail("reopen the live conversation to start a shell here")
		return
	}
	source, target, workspace := *p.live, *p.latest.Target, p.latest.WorkspaceCWD
	binding, managed := source.Binding.(api.ManagedBinding)
	i := m.peerIndex(source.Address.Host)
	if !managed || source.Address.Host != p.ref.Machine ||
		binding.Epoch != d.epoch || binding.Conversation != target.Thread || binding.Account.Scope() != target.Account ||
		i < 0 || !m.peers[i].OK || m.peers[i].LifecycleAuthority == nil {
		p.fail("shell launch source unavailable")
		return
	}
	host := m.peers[i].LifecycleAuthority.HostIdentity
	route := p.client.CurrentRoute(host.Host)
	key := api.OperationKey{Incarnation: host.StoreIncarnation, ID: newUUID()}
	if host.Host != source.Address.Host || host.Enrollment != source.Address.Enrollment ||
		host.Protocol != api.LifecycleProtocol || route == "" || !key.Valid() {
		p.fail("shell launch host unavailable")
		return
	}
	label := cmp.Or(m.peers[i].Label, host.Host)
	check := func(m *model) barFacts {
		i := m.peerIndex(host.Host)
		if p.terminalDrawer != d || d.mode != "choose" || d.row != len(d.choices) ||
			p.live == nil || *p.live != source || p.latest.Conversation == nil || *p.latest.Conversation != d.origin ||
			p.latest.WorkspaceCWD != workspace || !p.workScope(target, d.epoch) || !p.legacyActionsAllowed() ||
			i < 0 || !m.peers[i].OK || m.peers[i].LifecycleAuthority == nil ||
			m.peers[i].LifecycleAuthority.HostIdentity != host || p.client.CurrentRoute(host.Host) != route {
			return barFacts{ended: statusFailure{"shell launch source changed · reopen host terminal"}}
		}
		return barFacts{evidence: []string{label + ":" + workspace}, grant: key.String()}
	}
	p.askInBar(&question{verb: "new shell", check: func(m *model) barFacts {
		facts := check(m)
		if m.launches == nil {
			facts.why = "checking saved launches · try again when ready"
		}
		return facts
	}, perform: func(m *model) tea.Cmd {
		f := &launchFlight{receipt: launchReceipt{Key: key, Host: host.Host, Enrollment: host.Enrollment,
			Echo: launchEcho{Name: "shell", CWD: workspace, MachineLabel: label}}}
		watch := &question{verb: "check shell", check: func(m *model) barFacts {
			facts := check(m)
			facts.note = f.pending
			if f.busy {
				facts.why, facts.note = "starting shell", "starting shell"
			}
			return facts
		}, perform: func(m *model) tea.Cmd {
			p.askInBar(f.foreground.watch)
			return m.checkLaunch(f, nil)
		}}
		f.foreground = &launchForeground{watch, landing}
		send, err := m.submitLaunchReceipt(f, api.ShellFromCreate{Source: source})
		if err != nil {
			p.fail(err.Error())
			return nil
		}
		p.askInBar(watch)
		return send
	}})
}
