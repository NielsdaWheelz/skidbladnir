package fleetclient

import (
	"maps"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
)

// Row is one session with its owning machine and availability.
type Row struct {
	Label, Machine string
	Session        Session
	Available      bool
}

func (peer Peer) Row(session Session) Row {
	return Row{peer.Label, peer.Machine, session, peer.OK}
}

// ObservedGroups lists each retained label, with unassigned last when present.
func ObservedGroups(peers []Peer) []group.Label {
	labels := map[group.Label]struct{}{}
	for _, peer := range peers {
		for _, row := range peer.Pending {
			if label, err := group.Parse(row.Group); err == nil {
				labels[label] = struct{}{}
			}
		}
		for _, session := range peer.Sessions {
			labels[session.Group] = struct{}{}
		}
	}
	return slices.SortedFunc(maps.Keys(labels), group.Compare)
}

// CompareSessions uses the ordering shared by the inventory's producers and readers.
func CompareSessions(a, b Session) int {
	return api.CompareSessionAddresses(a.Ref.Target(), b.Ref.Target())
}
