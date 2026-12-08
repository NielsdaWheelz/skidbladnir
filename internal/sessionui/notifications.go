package sessionui

import (
	"context"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/attention"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview"
)

type notificationHint struct{}

func (m *model) waitForNotificationHint() tea.Cmd {
	ctx, hints := m.ctx, m.notificationHints
	return func() tea.Msg {
		select {
		case <-ctx.Done():
			return nil
		case <-hints:
			return notificationHint{}
		}
	}
}

func (m *model) refreshNotifications(manual bool) tea.Cmd {
	if !m.observing() {
		return nil
	}
	client := m.client
	return m.notificationLane.read(m.ctx, manual, func(ctx context.Context, generation uint64) tea.Msg {
		state, err := client.NotificationState(ctx)
		return notificationMsg{generation: generation, state: state, err: err}
	})
}

func (m *model) acceptNotifications(message notificationMsg) tea.Cmd {
	landed, current := m.notificationLane.land(message.generation)
	if !landed {
		return nil
	}
	if current && m.observing() {
		m.notificationFailed = message.err != nil
		m.pendingReadyByPaneRef = make(map[fleetclient.Reference]*attention.Foreground)
		for _, machine := range message.state.Machines {
			for _, row := range machine.Sessions {
				if row.ReadyGeneration != 0 {
					if ref, err := fleetclient.DecodeReference(row.Ref); err == nil {
						m.pendingReadyByPaneRef[ref] = row.Foreground
					}
				}
			}
		}
		for index, peer := range m.peers {
			if peer.OK || m.notificationFailed {
				m.inventoryLanes[index].ready = nil
			}
		}
		m.rebuild()
	}
	if m.notificationLane.trailing {
		return m.refreshNotifications(false)
	}
	return nil
}

// A fresh root qualifies a hub ready for this exact pane and agent. While a
// mutation checks its host, the root keeps only the readiness it had at the fence.
func (m *model) statusView(row fleetclient.Row) fleetview.StatusView {
	ready := false
	if session := row.Session; session.Parent == nil && !session.ParentUnresolved {
		if row.Available {
			foreground, pending := m.pendingReadyByPaneRef[session.Ref.Reference]
			ready = pending && attention.SameForeground(foreground, fleetclient.NotificationForeground(session))
		} else if index := m.peerIndex(row.Machine); index >= 0 {
			ready = m.inventoryLanes[index].ready[session.Ref.SessionRef()]
		}
	}
	return fleetview.ProjectStatus(row.Session, m.rowAttachable(row), ready, m.now)
}
