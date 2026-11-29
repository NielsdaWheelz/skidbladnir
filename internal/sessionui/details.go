package sessionui

import (
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// current is where the session's work runs: this host, a resolved remote host,
// or an unresolved remote connection.
func (m *model) current(row *fleetclient.Row) fleetclient.ExecutionContext {
	return row.Session.Current(m.peers[m.peerIndex(row.Machine)])
}

// rowFooter discloses observed text only for a fresh local agent. A known agent
// without usable evidence keeps a dash; terminals and unknown remotes stay blank.
func (m *model) rowFooter(row fleetclient.Row) string {
	current := m.current(&row)
	if current.Agent == nil {
		return ""
	}
	if current.Kind == "local" && row.Session.TerminalFooter != nil {
		return string(*row.Session.TerminalFooter)
	}
	return "—"
}

func (m *model) rowForReference(ref fleetclient.Reference) *fleetclient.Row {
	index := m.peerIndex(ref.Machine)
	if index < 0 {
		return nil
	}
	peer := m.peers[index]
	for _, session := range peer.Sessions {
		if session.Ref.SessionEqual(ref) {
			row := peer.Row(session)
			return &row
		}
	}
	return nil
}
