package sessionui

import (
	"context"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview/identity"
)

// inventoryLane owns both row-producing reads for one continuous roster membership.
// writing blocks reads during a mutation; settled records the first current reply.
type inventoryLane struct {
	lane
	contextRead      lane
	settled, writing bool
	route, epoch     string
	retryAt          time.Time
	backoff          time.Duration
	watch            *currentWatch
	// Exact lifetimes that read ready before the host or hub was fenced.
	ready        map[api.SessionRef]bool
	closeRefresh map[api.SessionAddress]uint64
}

type currentWatch struct {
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

// profileIdentity names a profile key by its machine's current label.
func (m *model) profileIdentity(machine, provider, key string) identity.Identity {
	var profiles []api.Profile
	if i := m.peerIndex(machine); i >= 0 {
		profiles = m.peers[i].Profiles
	}
	return identity.ProfileIdentity(profiles, provider, key)
}

// retainedAuthority lets an explicit gesture ask the host to admit an exact
// operation. The retained observation never qualifies a status or a legacy verb.
func (m *model) retainedAuthority(machine string) *api.HostIdentity {
	i := m.peerIndex(machine)
	if i < 0 || i >= len(m.inventoryLanes) || m.client == nil {
		return nil
	}
	peer, lane := m.peers[i], m.inventoryLanes[i]
	if peer.OK || peer.Error == nil || accessRejected(peer.Error) || peer.Error.Code == "LifecycleProtocolMismatch" || peer.Current == nil || peer.LifecycleAuthority == nil || lane == nil || lane.writing || lane.route != m.client.CurrentRoute(machine) || lane.epoch != peer.Current.Epoch {
		return nil
	}
	return &peer.LifecycleAuthority.HostIdentity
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
	peer := &m.peers[index]
	if owner.route != route {
		if owner.watch != nil {
			owner.watch.cancel()
		}
		m.fenceInventory(index)
		*peer = fleetclient.Peer{Label: peer.Label, Machine: machine}
		owner = &inventoryLane{route: route}
		m.inventoryLanes[index] = owner
		m.afterInventory(machine)
	}
	if accessRejected(peer.Error) || !manual && m.now.Before(owner.retryAt) {
		return nil
	}
	if owner.watch == nil {
		ctx, cancel := context.WithCancel(m.ctx)
		owner.watch = &currentWatch{ctx: ctx, cancel: cancel}
		return readCurrentWatch(client, machine, owner)
	}
	if owner.watch.seen.Epoch == "" || owner.settled && !manual && peer.OK && !owner.trailing {
		return nil
	}
	if owner.writing { // a mutation owns this peer until refreshMutation
		owner.trailing = owner.trailing || manual
		return nil
	}
	seen := owner.watch.seen
	return owner.read(m.ctx, manual, func(ctx context.Context, generation uint64) tea.Msg {
		return inventoryMsg{seen: seen, owner: owner, generation: generation, result: client.CurrentPeer(ctx, machine)}
	})
}

func (owner *inventoryLane) retry(now time.Time) {
	owner.backoff = min(30*time.Second, max(5*time.Second, owner.backoff*2))
	owner.retryAt = now.Add(owner.backoff)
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
	if owner.route != m.client.CurrentRoute(peer.Machine) {
		return m.refreshInventory(index, false)
	}
	if message.err != nil {
		watch.cancel()
		owner.watch = nil
		m.checkInventory(index)
		failure, _ := message.err.(*fleetclient.Failure)
		if failure == nil {
			failure = fleetclient.Failed("unavailable", "not_sent").Error
		}
		peer.Error = failure
		m.invalidateAccess(peer.Machine, failure)
		owner.settled = true
		owner.retry(m.now)
		m.afterInventory(peer.Machine)
		return nil
	}
	owner.epoch = message.revision.Epoch
	previousHint := watch.seen
	watch.stream, watch.seen = message.stream, message.revision
	var refresh tea.Cmd
	if !peer.OK || peer.Current == nil || peer.Current.Epoch != message.revision.Epoch || peer.Current.Revision < message.revision.Revision {
		if peer.OK && peer.Current != nil && peer.Current.Epoch != message.revision.Epoch {
			m.checkInventory(index)
			m.rebuildFromPeers()
		}
		if previousHint.Epoch != message.revision.Epoch || !m.now.Before(owner.retryAt) {
			refresh = m.refreshInventory(index, true)
		}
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
	if owner.route != m.client.CurrentRoute(m.peers[index].Machine) {
		return m.refreshInventory(index, false)
	}
	if current && m.observing() {
		// A late page from a different watch epoch cannot supply this subscription.
		if owner.watch != nil && message.seen.Epoch != "" && message.seen.Epoch != owner.watch.seen.Epoch {
			return m.refreshInventory(index, true)
		}
		machine := m.peers[index].Machine
		owner.settled = true
		m.cancelContext(index)
		if message.result.OK {
			received := message.result.Value.(fleetclient.Peer)
			received.Label = m.peers[index].Label
			previous := m.peers[index]
			if owner.watch != nil {
				seen := owner.watch.seen
				prior := previous.Current
				page := *received.Current
				if page.Epoch != seen.Epoch || prior != nil && prior.Epoch == page.Epoch && prior.Revision > page.Revision {
					owner.trailing = true
					owner.retry(m.now)
					return nil
				}
				// A hint can advance during every read. Publish coherent progress and owe
				// one successor. Bound retries if the host keeps returning the same page.
				if page.Revision < seen.Revision {
					owner.trailing = true
				}
				if page.Revision < seen.Revision && prior != nil && *prior == page {
					owner.retry(m.now)
				} else {
					owner.backoff, owner.retryAt = 0, time.Time{}
				}
			}
			if prev := previous.LifecycleAuthority; prev != nil {
				if prev.Enrollment != received.LifecycleAuthority.Enrollment {
					m.clearHostObservation(index, fleetclient.Failed("MachineIdentityMismatch", "not_sent").Error)
					return nil
				}
				if prev.StoreIncarnation != received.LifecycleAuthority.StoreIncarnation {
					m.clearHostObservation(index, fleetclient.Failed("SessionStoreChanged", "not_sent").Error)
					return m.refreshInventory(index, true)
				}
			}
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
			for address, after := range owner.closeRefresh {
				if message.generation > after {
					delete(owner.closeRefresh, address)
				}
			}
			owner.ready = nil
		} else {
			m.checkInventory(index)
			m.peers[index].OK, m.peers[index].Error = false, message.result.Error
			m.forgetContext(index)
			m.invalidateAccess(machine, message.result.Error)
			owner.retry(m.now)
		}
		if p := m.chat(); p != nil {
			p.observeInventoryCWD(m.peers[index])
		}
		m.afterInventory(machine)
	}
	var trailing tea.Cmd
	if owner.trailing {
		trailing = m.refreshInventory(index, false)
	}
	var browser tea.Cmd
	if current && !m.standalone && !m.blurred {
		browser = tea.Batch(m.refreshBrowserWork(m.peers[index].Machine), m.refreshSavedBrowser())
	}
	return tea.Batch(trailing, m.readContext(index), browser, m.resumeBrowserAt(m.peers[index]))
}

func (m *model) rebuildFromPeers() {

	m.rebuild()
}

func (m *model) afterInventory(machine string) {
	m.syncReaderVisits(machine)
	m.retireSavedMachine(machine)
	m.rebuildFromPeers()
	if m.bar != nil && m.bar.create != nil {
		d := m.bar.create
		if machine == d.machine.Handle && d.reviewed == nil {
			d.pinHost(m)
		}
		d.createForm = d.refreshPick(m.createWorld())
	}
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
		m.syncReaderVisits(peer.Machine)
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
		for _, q := range []*question{m.bar, m.parked} {
			if q != nil && q.create != nil && q.create.machine.Handle == machine.Handle {
				q.create.machine = machine
			}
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
		m.syncReaderVisits(peer.Machine)
		m.retireSavedMachine(peer.Machine)
	}
	m.rebuildFromPeers()
	return true
}
