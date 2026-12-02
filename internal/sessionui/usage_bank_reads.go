package sessionui

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// Read demand can disappear while the last accepted facts remain on screen.
// A binding change discards both, including any late reply bearing this owner.
type bankRead struct {
	scope           string
	lane            lane
	wanted          bool
	attemptPoll     uint64
	deadlineChecked bool

	binding                bankObservation
	balance, detailBalance usageProfile
	detail                 *api.UsageDetail
	receivedAt             time.Time
	poll                   uint64
	failed, grantsInvalid  bool
	problem                string
}

type bankReadMsg struct {
	target           quotaTarget
	read             *bankRead
	generation, poll uint64
	detail           api.UsageDetail
	failure          *fleetclient.Failure
	receivedAt       time.Time
}

func (m *model) physicalRead(target quotaTarget, scope string) *bankRead {
	if read := m.bankReads[target]; read != nil {
		if read.scope == scope {
			return read
		}
		m.forgetQuotaTarget(target)
	}
	if m.bankReads == nil {
		m.bankReads = make(map[quotaTarget]*bankRead)
	}
	read := &bankRead{scope: scope}
	m.bankReads[target] = read
	return read
}

func (m *model) forgetQuotaTarget(target quotaTarget) {
	if read := m.bankReads[target]; read != nil {
		read.lane.fence()
		delete(m.bankReads, target)
	}
	if d := &m.quotaDetails; d.target == target {
		d.grant, d.confirmation, d.chooseFirst = nil, nil, false
	}
}

func (m *model) forgetQuotaMachine(machine string) {
	for target := range m.bankReads {
		if target.machine == machine {
			m.forgetQuotaTarget(target)
		}
	}
	if index := m.peerIndex(machine); index >= 0 {
		m.usagePeers[index].profiles = nil
	}
	if m.usageLane.flight != 0 {
		m.usageLane.fence()
		m.usageLane.trailing = true
	}
}

func quotaIdentity(profile api.ProfileUsage) string {
	if profile.Report != nil {
		return profile.Report.Seat
	}
	return profile.ClaudeAccount
}

func quotaBindingChanged(previous, next api.ProfileUsage) bool {
	return quotaIdentity(previous) != quotaIdentity(next) || (previous.ReadState == "no_login") != (next.ReadState == "no_login")
}

func measuredBalance(sample usageProfile) bool {
	r := sample.profile.Report
	return r != nil && r.BankedCount != nil && *r.BankedCount >= 0
}

// The newest successful physical read owns the binding. Missing count fields
// retain only a measurement of that same binding, with its original clocks.
func (m *model) acceptQuotaSummary(target quotaTarget, previous, value usageProfile) usageProfile {
	read := m.physicalRead(target, value.profile.AccountScope)
	incoming := bankObservation{target, value, false}
	changed := quotaBindingChanged(read.binding.sample.profile, value.profile)
	if (bankObservation{target, previous, false}).newerEnvelope(incoming) ||
		changed && read.binding.newerEnvelope(incoming) {
		return previous
	}
	if value.profile.ReadState == "unavailable" {
		read.balance.failed = true
		if target.provider == "Codex" {
			value.profile.Report = previous.profile.Report
			value.observedAt, value.receivedAt, value.poll = previous.observedAt, previous.receivedAt, previous.poll
		}
		return value
	}
	if !read.binding.sample.receivedAt.IsZero() && changed {
		m.forgetQuotaTarget(target)
		read = m.physicalRead(target, value.profile.AccountScope)
	}
	if incoming.newerEnvelope(read.binding) {
		read.binding = incoming
	}
	if measuredBalance(value) && !(bankObservation{target, read.balance, false}).newerThan(incoming) {
		m.invalidateQuotaGrants(quotaChoice{quotaTarget: target, sample: value}, value, false)
		read.balance = value
	}
	return value
}

func (r *bankRead) sample() usageProfile {
	return usageProfile{profile: r.detail.Profile, observedAt: r.detail.ObservedAt, receivedAt: r.receivedAt, poll: r.poll}
}

func (m *model) reconcileQuotaBindings() *quotaChoice {
	choices := m.quotaChoices()
	for target, read := range m.bankReads {
		i := quotaTargetIndex(choices, target)
		if i < 0 || choices[i].scope != read.scope || choices[i].denied {
			m.forgetQuotaTarget(target)
		}
	}
	d := &m.quotaDetails
	if m.fold.kind != foldQuota || d.pending {
		return nil
	}
	if d.target == (quotaTarget{}) && len(choices) != 0 {
		d.target = choices[0].quotaTarget
	}
	i := quotaTargetIndex(choices, d.target)
	if i < 0 || choices[i].denied {
		return nil
	}
	if d.confirmation != nil && !m.currentQuotaGrant(d.confirmation.input) {
		d.confirmation = nil
	}
	return &choices[i]
}

func (m *model) reconcileBankReads(band []quotaChoice, selected *quotaChoice) tea.Cmd {
	wanted := make(map[quotaTarget]quotaChoice)
	bySeat := make(map[string]quotaChoice)
	for _, choice := range band {
		seat := quotaIdentity(choice.sample.profile)
		previous, ok := bySeat[seat]
		if !ok || choice.detail != nil && choice.detail.detail != nil &&
			(previous.detail == nil || previous.detail.detail == nil || choice.detail.receivedAt.After(previous.detail.receivedAt)) {
			bySeat[seat] = choice
		}
	}
	for _, choice := range bySeat {
		wanted[choice.quotaTarget] = choice
	}
	if selected != nil {
		wanted[selected.quotaTarget] = *selected
	}
	d := &m.quotaDetails
	for target, read := range m.bankReads {
		if _, ok := wanted[target]; !ok && read.wanted {
			read.wanted = false
			read.lane.fence()
		}
	}

	var commands []tea.Cmd
	for target, choice := range wanted {
		read := m.physicalRead(target, choice.scope)
		refresh := !read.wanted || read.attemptPoll != m.usagePoll
		if d.target == target && d.refresh {
			refresh, d.refresh = true, false
		}
		if !read.deadlineChecked && !read.failed && !read.grantsInvalid && read.detail != nil && read.detail.Profile.Report != nil {
			hostNow := read.detail.ObservedAt.Add(max(0, m.now.Sub(read.receivedAt)))
			for _, grant := range read.detail.Profile.Report.Grants {
				if t := grant.ExpiresAt; t != nil && t.After(read.detail.ObservedAt) && !t.After(hostNow) {
					refresh, read.deadlineChecked = true, true
					break
				}
			}
		}
		read.wanted = true
		if !refresh && !read.lane.trailing {
			continue
		}
		poll, client := m.usagePoll, m.client
		// Share a flight in the current poll. A newer poll fences the old
		// reply even when another alias supplied its newer balance.
		if read.lane.flight != 0 && read.lane.flight == read.lane.generation && read.attemptPoll != poll {
			read.lane.fence()
		}
		cmd := read.lane.read(m.ctx, read.lane.generation != read.lane.flight, func(ctx context.Context, generation uint64) tea.Msg {
			detail, failure := client.UsageDetail(ctx, target.machine, target.key)
			return bankReadMsg{target, read, generation, poll, detail, failure, time.Now()}
		})
		if cmd != nil {
			read.attemptPoll = poll
			commands = append(commands, cmd)
		}
	}
	return tea.Batch(commands...)
}

func (m *model) acceptBankRead(msg bankReadMsg) {
	r := m.bankReads[msg.target]
	if r == nil || r != msg.read {
		return
	}
	if _, current := r.lane.land(msg.generation); !current {
		return
	}
	if msg.failure != nil {
		r.failed, r.detailBalance.failed, r.problem = true, true, msg.failure.Message
		if r.problem == "" {
			r.problem = msg.failure.Code
		}
		m.invalidateAccess(msg.target.machine, msg.failure)
		return
	}
	value := msg.detail
	choices := m.quotaChoices()
	i := quotaTargetIndex(choices, msg.target)
	if i < 0 || choices[i].denied {
		m.forgetQuotaTarget(msg.target)
		return
	}
	choice := choices[i]
	sample := usageProfile{profile: value.Profile, observedAt: value.ObservedAt, receivedAt: msg.receivedAt, poll: msg.poll}
	incoming := bankObservation{msg.target, sample, true}
	homeChanged := value.Profile.AccountScope != choice.scope || value.Profile.Provider != msg.target.provider
	changed := value.Profile.ReadState != "unavailable" && quotaBindingChanged(choice.sample.profile, value.Profile)
	if (homeChanged || changed) && r.binding.newerEnvelope(incoming) {
		return
	}
	if homeChanged || changed {
		// The detailed observation can discover or change this target's seat.
		// Retire every measurement from the former binding.
		r.binding, r.balance, r.detailBalance, r.detail = bankObservation{}, usageProfile{}, usageProfile{}, nil
		peer := &m.usagePeers[m.peerIndex(msg.target.machine)]
		for i, old := range peer.profiles {
			if old.profile.Key == msg.target.key && old.profile.Provider == msg.target.provider {
				peer.profiles[i] = usageProfile{profile: api.ProfileUsage{Profile: old.profile.Profile}}
			}
		}
		if d := &m.quotaDetails; d.target == msg.target {
			d.grant, d.confirmation = nil, nil
		}
	}
	if homeChanged {
		if m.usageLane.flight != 0 {
			m.usageLane.fence()
			m.usageLane.trailing = true
		}
		r.failed, r.problem = true, "configured profile changed"
		return
	}
	if value.Profile.ReadState == "unavailable" {
		r.failed, r.detailBalance.failed, r.problem = true, true, "native usage unavailable"
		return
	}
	if incoming.newerEnvelope(r.binding) {
		r.binding = incoming
	}
	if r.detail != nil && (bankObservation{msg.target, r.sample(), true}).newerThan(incoming) {
		return
	}
	if r.detail != nil && r.detail.ClaudeUsage != nil && value.Profile.ClaudeAccount == r.detail.ClaudeUsage.Account {
		record := *r.detail.ClaudeUsage
		if value.ClaudeUsage != nil {
			record.Merge(*value.ClaudeUsage)
		}
		value.ClaudeUsage = &record
	}
	if measuredBalance(sample) && !(bankObservation{msg.target, r.detailBalance, true}).newerThan(incoming) {
		choice.sample = sample
		m.invalidateQuotaGrants(choice, sample, true)
		r.detailBalance = sample
	}
	r.detail, r.poll, r.receivedAt = &value, msg.poll, msg.receivedAt
	r.failed, r.problem, r.grantsInvalid, r.deadlineChecked = false, "", false, false
	if measuredBalance(r.balance) && measuredBalance(sample) && *r.balance.profile.Report.BankedCount != *sample.profile.Report.BankedCount {
		r.grantsInvalid = (bankObservation{msg.target, r.balance, false}).newerThan(incoming)
	}
	if d := &m.quotaDetails; m.fold.kind == foldQuota && d.target == msg.target {
		if d.grant != nil && !m.currentQuotaGrant(*d.grant) {
			d.grant, d.confirmation = nil, nil
		}
		if grants := m.selectableQuotaGrants(); d.chooseFirst && len(grants) != 0 {
			d.selectGrant(value.Profile, grants[0])
		}
		d.chooseFirst = false
	}
}
