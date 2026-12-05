package sessionui

import (
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type browserKind uint8

const (
	browserSession browserKind = iota
	browserRaw
	browserTask
	browserDecision
	browserSaved
	browserPending
	browserSource
	browserReport
)

// The same displayed name can belong to another account, writer, work item or shell.
// Keep the receiving identity with the painted row, including through a refresh.
type browserRowKey struct {
	kind      browserKind
	ref       fleetclient.Reference
	actor     api.PeerForeground
	scope     retainedScope
	id, epoch string
}

type browserRow struct {
	key                    browserRowKey
	owner                  *fleetclient.Row
	raw                    *api.RawPane
	saved                  *retainedSelection
	target                 api.ReviewTarget
	workID                 string
	title, detail, section string
	depth                  int
	hasChildren            bool
	attention              browserRowKey
}

func sessionBrowserRow(row *fleetclient.Row) browserRow {
	key := browserRowKey{kind: browserSession, ref: row.Session.Ref.Reference}
	if a := row.Session.Agent; a != nil {
		key.actor = api.PeerForeground{Provider: a.Provider, PID: a.PID, StartIdentity: a.StartIdentity}
	}
	return browserRow{key: key, owner: row}
}
