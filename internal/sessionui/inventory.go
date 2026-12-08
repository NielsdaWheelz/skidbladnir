package sessionui

import (
	"context"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// inventoryLane owns both row-producing reads for one continuous roster membership.
// writing blocks reads during a mutation; settled records the first current reply.
type inventoryLane struct {
	lane
	contextRead      lane
	settled, writing bool
	watch            *currentWatch
	// Exact lifetimes that read ready before the host or hub was fenced.
	ready map[api.SessionRef]bool
}

type currentWatch struct {
	route  string
	ctx    context.Context
	cancel context.CancelFunc
	stream *fleetclient.CurrentWatch
	seen   api.CurrentRevision
}

type currentWatchMsg struct {
	owner    *inventoryLane
	watch    *currentWatch
	stream   *fleetclient.CurrentWatch
	revision api.CurrentRevision
	err      error
}

// observing gates reads when the browser is closing.
func (m *model) observing() bool {
	return m.ctx.Err() == nil
}

func (m *model) peerIndex(machine string) int {
	return slices.IndexFunc(m.peers, func(peer fleetclient.Peer) bool { return peer.Machine == machine })
}

// Ordinary ticks skip occupied lanes. Manual refresh keeps one successor.
func (m *model) refresh(manual bool) tea.Cmd {
	if !m.observing() {
		return nil
	}
	// A manual refresh owes the right sidebar its read too; followSide starts it.
	m.side.lane.trailing = m.side.lane.trailing || manual
	commands := []tea.Cmd{m.refreshNotifications(manual), m.refreshFleet()}
	for index := range m.peers {
		commands = append(commands, m.refreshInventory(index, manual))
	}
	return tea.Batch(commands...)
}

func (m *model) refreshInventory(index int, manual bool) tea.Cmd {
	if !m.observing() {
		return nil
	}
	owner := m.inventoryLanes[index]
	client, machine := m.client, m.peers[index].Machine
	route := client.CurrentRoute(machine)
	if owner.watch == nil || owner.watch.route != route {
		if owner.watch != nil {
			owner.watch.cancel()
			m.fenceInventory(index)
		}
		ctx, cancel := context.WithCancel(m.ctx)
		owner.watch = &currentWatch{route: route, ctx: ctx, cancel: cancel}
		return readCurrentWatch(client, machine, owner)
	}
	if owner.watch.seen.Epoch == "" || owner.settled && !manual {
		return nil
	}
	if owner.writing { // a mutation owns this peer until refreshMutation
		owner.trailing = owner.trailing || manual
		return nil
	}
	return owner.read(m.ctx, manual, func(ctx context.Context, generation uint64) tea.Msg {
		return inventoryMsg{owner: owner, generation: generation, result: client.CurrentPeer(ctx, machine)}
	})
}

func readCurrentWatch(client *fleetclient.Client, machine string, owner *inventoryLane) tea.Cmd {
	watch := owner.watch
	stream := watch.stream
	return func() tea.Msg {
		var err error
		if stream == nil {
			stream, err = client.OpenCurrentWatch(watch.ctx, machine)
		}
		message := currentWatchMsg{owner: owner, watch: watch, stream: stream, err: err}
		if err == nil {
			message.revision, message.err = stream.Next()
			if message.err != nil {
				_ = stream.Close()
			}
		}
		return message
	}
}

func (m *model) acceptCurrentWatch(message currentWatchMsg) tea.Cmd {
	owner := message.owner
	index := slices.Index(m.inventoryLanes, owner)
	if index < 0 || owner.watch != message.watch || !m.observing() {
		message.watch.cancel()
		return nil
	}
	watch, peer := owner.watch, &m.peers[index]
	if message.err != nil {
		watch.cancel()
		owner.watch = nil
		m.fenceInventory(index)
		peer.OK = false
		failure, _ := message.err.(*fleetclient.Failure)
		if failure == nil {
			failure = fleetclient.Failed("unavailable", "not_sent").Error
		}
		peer.Error = failure
		m.afterInventory(peer.Machine)
		return nil
	}
	watch.stream, watch.seen = message.stream, message.revision
	var refresh tea.Cmd
	if !peer.OK || peer.Current == nil || peer.Current.Epoch != message.revision.Epoch || peer.Current.Revision < message.revision.Revision {
		refresh = m.refreshInventory(index, true)
	}
	return tea.Batch(refresh, readCurrentWatch(m.client, peer.Machine, owner))
}

func (m *model) acceptInventory(message inventoryMsg) tea.Cmd {
	owner := message.owner
	index := slices.Index(m.inventoryLanes, owner)
	if index < 0 {
		return nil
	}
	landed, current := owner.land(message.generation)
	if !landed {
		return nil
	}
	var checkout tea.Cmd
	if current && m.observing() {
		if message.result.OK && owner.watch != nil {
			received := message.result.Value.(fleetclient.Peer)
			seen := owner.watch.seen
			if received.Current.Epoch != seen.Epoch {
				return nil // a reconnect starts a fresh subscription and snapshot
			}
			if received.Current.Revision < seen.Revision {
				return m.refreshInventory(index, true)
			}
		}
		machine := m.peers[index].Machine
		owner.settled = true
		m.cancelContext(index)
		if message.result.OK {
			received := message.result.Value.(fleetclient.Peer)
			received.Label = m.peers[index].Label
			previous := m.peers[index]
			for i := range received.Sessions {
				session := &received.Sessions[i]
				if m.rail.client == nil || session.Connection == nil {
					continue
				}
				owner.contextRead.trailing = true
				for j := range previous.Sessions {
					old := &previous.Sessions[j]
					if old.Ref == session.Ref && old.Connection != nil && old.Connection.ID == session.Connection.ID {
						session.Execution = old.Execution
						break
					}
				}
			}
			m.checkoutAfterInventory(previous, received)
			m.reconcileCloses(received)
			m.peers[index] = received
		} else {
			m.peers[index].OK, m.peers[index].Error = false, message.result.Error
			m.forgetContext(index)
		}
		if p := m.managed; p != nil && !m.terminalLent {
			checkout = p.observeCheckoutTarget(m.peers[index])
		}
		owner.ready = nil
		m.afterInventory(machine)
	}
	var trailing tea.Cmd
	if owner.trailing {
		trailing = m.refreshInventory(index, false)
	}
	var browser tea.Cmd
	if current && m.readerTTY == nil && !m.blurred {
		browser = tea.Batch(m.refreshBrowserWork(m.peers[index].Machine), m.refreshSavedBrowser())
	}
	return tea.Batch(checkout, trailing, m.readContext(index), browser)
}

func (m *model) rebuildFromPeers() {
	if m.fold.kind == foldDraft && m.searchState != directorySearchIdle && !m.directoryAvailable() {
		m.clearDirectorySearch()
	}
	m.rebuild()
}

func (m *model) afterInventory(machine string) {
	m.retireSavedMachine(machine)
	m.rebuildFromPeers()
	observed := fleetclient.ObservedGroups(m.peers)
	m.groupSelection.retain(groupChoices(m.form.group, observed))
	// A parent candidate is kept when inventory drops it, and reads unavailable.
	// Parent text that matched nothing starts at the first session that now does.
	if m.field == formParent && m.parentSelection.choice == nil {
		m.startCandidate()
	}
	m.reconcileMetadata(machine, observed)
}

func (m *model) cancelContext(index int) {
	contextRead := &m.inventoryLanes[index].contextRead
	contextRead.fence()
	contextRead.trailing = false
}

func (m *model) forgetContext(index int) {
	for rowIndex := range m.peers[index].Sessions {
		m.peers[index].Sessions[rowIndex].Execution = nil
	}
}

// readContext enriches a snapshot of the peer's current rows.
func (m *model) readContext(index int) tea.Cmd {
	owner := m.inventoryLanes[index]
	if !m.observing() || !owner.contextRead.trailing || owner.contextRead.flight != 0 {
		return nil
	}
	rows := slices.Clone(m.peers[index].Sessions)
	peers, client := slices.Clone(m.peers), m.client
	return owner.contextRead.read(m.ctx, true, func(ctx context.Context, generation uint64) tea.Msg {
		client.EnrichContexts(ctx, rows, peers)
		return contextMsg{owner: owner, generation: generation, rows: rows}
	})
}

// acceptContext adopts the enriched rows, never the peer: reconcileFleet may
// have relabelled it. A current pass means nothing replaced these rows since
// it began, because every row writer fences the lane first.
func (m *model) acceptContext(message contextMsg) tea.Cmd {
	owner := message.owner
	index := slices.Index(m.inventoryLanes, owner)
	if index < 0 {
		return nil
	}
	landed, current := owner.contextRead.land(message.generation)
	if !landed {
		return nil
	}
	if current && m.peers[index].OK && m.observing() {
		m.peers[index].Sessions = message.rows
		m.rebuild()
	}
	return m.readContext(index)
}

func (m *model) fenceInventory(index int) {
	m.inventoryLanes[index].fence()
	m.cancelContext(index)
}

func (m *model) checkInventory(index int) {
	peer := &m.peers[index]
	if peer.OK {
		ready := make(map[api.SessionRef]bool)
		for _, session := range peer.Sessions {
			if m.statusView(peer.Row(session)).Sign == api.SignReady {
				ready[session.Ref.SessionRef()] = true
			}
		}
		m.inventoryLanes[index].ready = ready
		peer.OK = false
	}
	m.fenceInventory(index)
}

func (m *model) refreshMutation(index int) tea.Cmd {
	if index < 0 {
		return nil
	}
	m.fenceInventory(index)
	return m.refreshInventory(index, true)
}

// Fleet reconciliation runs on the inventory cadence.
func (m *model) refreshFleet() tea.Cmd {
	if m.fleetPending {
		return nil
	}
	m.fleetPending = true
	client := m.client
	return func() tea.Msg {
		// An unreadable fleet.json keeps the last adopted roster;
		// direct inventories own visible availability.
		_ = client.Refresh()
		return fleetMsg{}
	}
}

func (m *model) reconcileFleet() bool {
	machines := m.client.Machines()
	if slices.EqualFunc(machines, m.peers, func(machine fleetclient.Machine, peer fleetclient.Peer) bool {
		return machine.Handle == peer.Machine && machine.Label == peer.Label
	}) {
		return false
	}
	peers := make([]fleetclient.Peer, len(machines))
	inventories := make([]*inventoryLane, len(machines))
	// Repeated handles have a lane per occurrence. Labels can change.
	remaining := slices.Clone(m.inventoryLanes)
	for index, machine := range machines {
		if m.form.machine.Handle == machine.Handle {
			m.form.machine = machine
		}
		peers[index] = fleetclient.Peer{Label: machine.Label, Machine: machine.Handle}
		for old, owner := range remaining {
			if owner == nil || m.peers[old].Machine != machine.Handle {
				continue
			}
			peers[index], inventories[index], remaining[old] = m.peers[old], owner, nil
			peers[index].Label = machine.Label
			break
		}
		if inventories[index] == nil {
			inventories[index] = &inventoryLane{}
		}
	}
	for index, owner := range remaining {
		if owner != nil {
			if owner.watch != nil {
				owner.watch.cancel()
			}
			m.fenceInventory(index)
		}
	}
	previous := m.peers
	m.peers, m.inventoryLanes = peers, inventories
	m.uncertainInterrupts = slices.DeleteFunc(m.uncertainInterrupts, func(issue statusIssue) bool { return m.peerIndex(issue.machine) < 0 })
	for _, peer := range previous {
		m.retireSavedMachine(peer.Machine)
	}
	m.rebuildFromPeers()
	return true
}
