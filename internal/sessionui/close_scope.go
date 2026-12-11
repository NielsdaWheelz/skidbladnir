package sessionui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// A close question predicts the host's scope. Only the host seals participants.
type closeMember struct {
	address              api.SessionAddress
	label, name          string
	session              *fleetclient.Session
	family               *api.CurrentFamily
	available, confirmed bool
}

func (m *model) closeFamily(root api.SessionAddress) ([]closeMember, map[api.SessionAddress]closeMember) {
	rows := make(map[api.SessionAddress]closeMember)
	parents := make(map[api.SessionAddress][]api.FamilyLink)
	for i := range m.peers {
		peer := &m.peers[i]
		if peer.LifecycleAuthority == nil {
			continue
		}
		authority := peer.LifecycleAuthority
		label := cmp.Or(peer.Label, peer.Machine)
		for j := range peer.Sessions {
			session := &peer.Sessions[j]
			if session.Slot == nil {
				continue
			}
			a := api.SessionAddress{Host: authority.Host, Enrollment: authority.Enrollment, SessionID: session.Slot.SessionID}
			rows[a] = closeMember{address: a, label: label, name: session.Name, session: session, family: session.Family,
				available: peer.OK && !peer.TerminalUnavailable && !session.Detached}
			if session.Family != nil && session.Family.Parent != nil {
				link := session.Family.Parent
				parents[link.Session] = append(parents[link.Session], api.FamilyLink{Session: a, Revision: link.Revision})
			}
		}
		for _, pending := range peer.Pending {
			a := api.SessionAddress{Host: authority.Host, Enrollment: authority.Enrollment, SessionID: pending.Slot.SessionID}
			rows[a] = closeMember{address: a, label: label, name: pending.Name}
		}
	}
	self := rows[root]
	self.address, self.confirmed = root, true
	members := []closeMember{self}
	seen := map[api.SessionAddress]bool{root: true}
	for i := 0; i < len(members); i++ {
		parent := members[i]
		var children []api.FamilyLink
		if parent.family != nil {
			children = parent.family.Children
		}
		for _, link := range slices.Concat(children, parents[parent.address]) {
			a := link.Session
			if seen[a] {
				continue
			}
			seen[a] = true
			member := rows[a]
			member.address = a
			if member.label == "" {
				member.label = a.Host
				if i := m.peerIndex(a.Host); i >= 0 {
					member.label = cmp.Or(m.peers[i].Label, a.Host)
				}
			}
			if child := member.family; parent.confirmed && parent.available && member.available && child != nil && child.Parent != nil && child.Parent.Session == parent.address {
				member.confirmed = slices.Contains(children, api.FamilyLink{Session: a, Revision: child.Parent.Revision})
			}
			members = append(members, member)
		}
	}
	return members, rows
}

// Freeze addresses, not program status or open targets. Pending members keep
// their place; a missing member on an answering authority is evidence of loss.
func (m *model) currentCloseFamily(frozen, members []closeMember, rows map[api.SessionAddress]closeMember) ([]closeMember, bool) {
	if slices.ContainsFunc(members, func(got closeMember) bool {
		return !slices.ContainsFunc(frozen, func(want closeMember) bool { return got.address == want.address })
	}) {
		return nil, false
	}
	for _, member := range frozen {
		if slices.ContainsFunc(members, func(current closeMember) bool { return current.address == member.address }) {
			continue
		}
		if i := m.peerIndex(member.address.Host); i >= 0 {
			peer := &m.peers[i]
			if a := peer.LifecycleAuthority; peer.OK && a != nil && a.Enrollment == member.address.Enrollment {
				row, present := rows[member.address]
				if !present || row.family != nil {
					return nil, false
				}
			}
		}
		member.available, member.confirmed = false, false
		members = append(members, member)
	}
	return members, true
}

func closeEvidence(members []closeMember, pane *fleetclient.RawTerminalTarget) ([]string, bool) {
	const (
		working = iota
		needsInput
		running
		unknown
		idle
	)
	var names, counts, hosts []string
	var count [idle]int
	byHost := make(map[string]int)
	warning := false
	for _, member := range members {
		state, description := unknown, "unknown"
		if s := member.session; member.available && member.confirmed && s != nil {
			status, foreground, missing := s.TerminalStatus, s.Foreground, s.ForegroundUnknown
			isAgent := s.Agent != nil && strings.EqualFold(s.Agent.Provider, "codex")
			if pane != nil {
				at := slices.IndexFunc(s.RawPanes, func(p api.RawPane) bool { return p.PaneID == pane.PaneID && p.Generation == pane.Generation })
				if at >= 0 {
					details := s.RawPanes[at]
					foreground, missing = details.Foreground, details.ForegroundUnknown
				} else {
					foreground, missing = "", true
				}
				if pane.PaneID != s.ActivePaneID {
					isAgent = false
					status = api.TerminalStatus{}
				}
			}
			warning = warning || isAgent || foreground == "codex"
			switch {
			case status.Interaction.Request():
				state, description = needsInput, "needs input"
			case status.Activity == api.ActivityWorking:
				state, description = working, "working"
			case missing || pane == nil && s.Open.Kind == "managed" &&
				(status.Activity != api.ActivityIdle || status.Interaction != api.InteractionNone):
			case foreground != "":
				state, description = running, "running "+foreground
			default:
				state, description = idle, ""
			}
		}
		warning = warning || !member.confirmed || !member.available || state == unknown
		if state != idle {
			count[state]++
		}
		if len(members) > 1 {
			if member.address.Host != members[0].address.Host {
				if byHost[member.label] == 0 {
					hosts = append(hosts, member.label)
				}
				byHost[member.label]++
				description = strings.TrimSpace(description + " on " + member.label)
			}
			if description != "" && member.name != "" {
				description = member.name + " " + description
			}
		}
		if description != "" {
			names = append(names, description)
		}
	}
	if len(names) == 0 {
		return nil, warning
	}
	if len(members) == 1 {
		return names, warning
	}
	input := "needs input"
	if count[needsInput] != 1 {
		input = "need input"
	}
	for i, label := range []string{"working", input, "running", "unknown"} {
		if count[i] != 0 {
			counts = append(counts, fmt.Sprintf("%d %s", count[i], label))
		}
	}
	for _, host := range hosts {
		counts = append(counts, fmt.Sprintf("%d on %s", byHost[host], host))
	}
	return []string{strings.Join(names, " · "), strings.Join(counts, " · ")}, warning
}

func (m *model) closingLip(key browserRowKey) bool {
	return slices.Contains(m.barFrame.facts.lips, key)
}

func (m *model) closeLips(members []closeMember, pane *fleetclient.RawTerminalTarget) []browserRowKey {
	var lips []browserRowKey
	if pane != nil {
		for _, row := range m.rows {
			if row.key.kind == browserRaw && row.key.ref == pane.Reference && row.key.id == pane.Generation {
				lips = append(lips, row.key)
			}
		}
		return lips
	}
	for _, row := range m.rows {
		if row.owner == nil || row.owner.Session.Slot == nil || len(row.owner.Session.LiveTargets) != 1 {
			continue
		}
		a := row.owner.Session.LiveTargets[0].Address
		address := api.SessionAddress{Host: a.Host, Enrollment: a.Enrollment, SessionID: row.owner.Session.Slot.SessionID}
		if slices.ContainsFunc(members, func(member closeMember) bool { return member.address == address }) {
			lips = append(lips, row.key)
		}
	}
	return lips
}
