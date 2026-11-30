package fleetclient

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/group"
)

// Row is one session with its peer's facts: where it is listed, when that
// inventory observed it, and whether the peer is currently available.
type Row struct {
	Label, Machine, ObservedAt string
	Session                    Session
	Available                  bool
}

func (peer Peer) Row(session Session) Row {
	return Row{peer.Label, peer.Machine, peer.ObservedAt.Format(time.RFC3339Nano), session, peer.OK}
}

// ObservedGroups lists each retained label, with unassigned last when present.
func ObservedGroups(peers []Peer) []group.Label {
	labels := map[group.Label]struct{}{}
	for _, peer := range peers {
		for _, session := range peer.Sessions {
			labels[session.Group] = struct{}{}
		}
	}
	return slices.SortedFunc(maps.Keys(labels), group.Compare)
}

// CompareSessions orders sessions by numeric tmux id.
func CompareSessions(a, b Session) int {
	l := strings.TrimLeft(strings.TrimPrefix(a.Ref.TmuxID, "$"), "0")
	r := strings.TrimLeft(strings.TrimPrefix(b.Ref.TmuxID, "$"), "0")
	if order := cmp.Compare(len(l), len(r)); order != 0 {
		return order
	}
	return strings.Compare(l, r)
}
