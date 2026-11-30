package sessionui

import "github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"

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
