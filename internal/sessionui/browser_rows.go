package sessionui

import (
	"cmp"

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
	browserRecovery
	browserLaunch
	browserCreateDraft
)

// The same displayed name can belong to another account, writer, work item or shell.
// Keep the receiving identity with the painted row, including through a refresh.
type browserRowKey struct {
	kind      browserKind
	ref       fleetclient.Reference
	actor     api.PeerForeground
	scope     retainedScope
	id, epoch string
	slot      api.RecoverySessionID
}

type browserRow struct {
	key                            browserRowKey
	owner                          *fleetclient.Row
	recovery                       *api.CurrentRow
	saved                          *retainedSelection
	target                         api.ReviewTarget
	workID                         string
	title, suffix, detail, section string
	count                          string
	depth                          int
	hasChildren                    bool
	attention                      browserRowKey
}

func sessionBrowserRow(row *fleetclient.Row) browserRow {
	key := browserRowKey{kind: browserSession, ref: row.Session.Ref.Reference}
	if row.Session.Slot != nil {
		key.slot = row.Session.Slot.SessionID
	}
	if managedSession(row.Session) {
		a := row.Session.Agent
		key.actor = api.PeerForeground{Provider: a.Provider, PID: a.PID, StartIdentity: a.StartIdentity}
	} else {
		for _, pane := range row.Session.RawPanes {
			if pane.PaneID == key.ref.PaneID {
				key.id = pane.Generation
				break
			}
		}
	}
	return browserRow{key: key, owner: row}
}

func sessionSurfaceRefusal(row *fleetclient.Row) string {
	switch row.Session.Open.Kind {
	case "external":
		return row.Session.Name + " is an external terminal · use it on " + row.Label
	case "unsupported":
		return "skid can't change " + row.Session.Name + " · unsupported session"
	}
	return ""
}

func (m *model) browserOpenLabel() string {
	if r := m.selectedEntry(); r != nil {
		switch r.key.kind {
		case browserDecision:
			return "review request"
		case browserTask:
			return "inspect"
		case browserLaunch:
			return "check launch"
		case browserCreateDraft:
			return "resume draft"
		case browserSession:
			if r.key.actor.PID != 0 {
				return "open chat"
			}
		}
	}
	return "attach"
}

func (m *model) appendPendingRows(rows []browserRow) []browserRow {
	for _, f := range m.launches {
		if f.settled {
			continue
		}
		r := f.receipt
		key := browserRowKey{kind: browserLaunch, scope: retainedScope{machine: r.Host}, id: r.Key.String()}
		rows = append(rows, browserRow{key: key, section: "pending launches",
			title:  cmp.Or(r.Echo.Name, "session") + " on " + cmp.Or(r.Echo.MachineLabel, r.Host),
			detail: r.Echo.CWD + " · " + cmp.Or(f.pending, "checking launch"), suffix: "#" + shortID(r.Key.ID)})
	}
	for _, saved := range m.parkedCreates {
		form := saved.form
		title := "edit launch draft"
		if form.trust != nil {
			title = "check workspace approval"
		}
		rows = append(rows, browserRow{key: browserRowKey{kind: browserCreateDraft, id: saved.id}, section: "pending launches",
			title: title + " · " + cmp.Or(form.name.text(), "session"), detail: cmp.Or(form.machine.Label, form.machine.Handle) + " · " + form.checkout().path, suffix: "#" + shortID(saved.id)})
	}
	for _, change := range m.savedBrowser.pending {
		q := change.Request
		scope := retainedScope{change.Machine, q.Profile, q.Conversation.Provider, q.Conversation.Account}
		rows = append(rows, browserRow{key: browserRowKey{kind: browserPending, scope: scope, id: change.ID}, section: "pending changes", title: savedChangeLabel(change), detail: "check again · " + m.profileIdentity(scope.machine, scope.provider, scope.profile).Mark() + " on " + scope.machine})
	}
	return rows
}
