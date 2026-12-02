package sessionui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/claudeusage"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/x/ansi"
)

type usageProfile struct {
	profile                api.ProfileUsage
	poll                   uint64
	failed                 bool // A failed refresh of this retained measurement.
	observedAt, receivedAt time.Time
}
type usagePeer struct {
	machine  fleetclient.Machine
	failure  *fleetclient.Failure
	profiles []usageProfile
}
type usageMsg struct {
	generation uint64
	peers      []fleetclient.ProfileUsagePeer
	claude     []fleetclient.ClaudeProfile
}

// Explicit reads coalesce to one successor while a read holds the lane.
func (m *model) refreshUsage(manual bool) tea.Cmd {
	now := time.Now()
	if !m.observing() || !manual && !m.usageLane.trailing && now.Before(m.usageNext) {
		return nil
	}
	client := m.client
	command := m.usageLane.read(m.ctx, manual, func(ctx context.Context, generation uint64) tea.Msg {
		peers := client.ProfileUsage(ctx)
		return usageMsg{generation: generation, peers: peers, claude: client.KnownClaudeUsage(peers...)}
	})
	if command != nil {
		// The existing browser tick reads the full native quota scope every
		// minute from attempt start while the browser owns the screen.
		m.usageNext = now.Add(time.Minute)
	}
	return command
}
func (m *model) acceptUsage(message usageMsg) tea.Cmd {
	landed, current := m.usageLane.land(message.generation)
	if !landed {
		return nil
	}
	if !current || !m.observing() {
		if m.usageLane.trailing { // a fence retired this read and asked for its successor
			return m.refreshUsage(false)
		}
		return nil
	}
	m.usagePoll = message.generation
	m.claudeUsage = message.claude
	for _, received := range message.peers {
		index := m.peerIndex(received.Machine)
		if index < 0 {
			continue
		}
		peer := &m.usagePeers[index]
		peer.failure = received.Error
		m.invalidateAccess(received.Machine, received.Error)
		if received.Error != nil || accessRejected(m.peers[index].Error) {
			for target, r := range m.bankReads {
				if target.machine == received.Machine {
					r.balance.failed = true
				}
			}
			continue
		}
		profiles := make([]usageProfile, 0, len(received.Profiles))
		for _, profile := range received.Profiles {
			target := quotaTarget{received.Machine, profile.Key, profile.Provider}
			if inventory := m.peers[index].Profiles; inventory != nil {
				at := slices.IndexFunc(inventory, func(p api.Profile) bool { return p.Key == target.key && p.Provider == target.provider })
				if at < 0 {
					continue
				}
				if scope := inventory[at].AccountScope; scope != profile.AccountScope {
					m.forgetQuotaTarget(target)
					continue // A later inventory must confirm this configured home.
				}
				profile.Profile = inventory[at]
			}
			value := usageProfile{profile: profile, observedAt: received.ObservedAt, receivedAt: received.ReceivedAt, poll: message.generation}
			var previous usageProfile
			for _, old := range peer.profiles {
				if old.profile.Profile == profile.Profile {
					previous = old
					break
				}
			}
			profiles = append(profiles, m.acceptQuotaSummary(target, previous, value))
		}
		peer.profiles = profiles
	}
	if m.usageLane.trailing {
		return m.refreshUsage(false)
	}
	return nil
}

// Full inventories own current descriptors. A change clears only that host's
// changed native reports and retires any whole-fleet read of the preceding table.
func (m *model) reconcileUsageProfiles(index int, received fleetclient.Peer) bool {
	peer := &m.usagePeers[index]
	known := peer.profiles != nil
	changed := false
	profiles := make([]usageProfile, 0, len(received.Profiles))
	for _, profile := range received.Profiles {
		if profile.Provider != "Codex" && profile.Provider != "Claude" {
			continue
		}
		found := slices.IndexFunc(peer.profiles, func(old usageProfile) bool { return old.profile.Profile == profile })
		if found >= 0 {
			profiles = append(profiles, peer.profiles[found])
		} else {
			profiles = append(profiles, usageProfile{profile: api.ProfileUsage{Profile: profile, ReadState: "ok"}})
			changed = true
		}
	}
	changed = changed || len(peer.profiles) != len(profiles)
	peer.profiles = profiles
	if known && !changed {
		return false
	}
	if known || m.usageLane.flight != 0 {
		m.usageLane.fence()
		m.usageLane.trailing = true
		m.usageNext = time.Time{}
		return true
	}
	return false
}

const usageStaleAfter = time.Hour

// A row groups verified Codex aliases, one physical Codex target, or the
// existing Claude account projection. sources retain configured order.
type usageRow struct {
	profile               api.Profile
	name, shortName, seat string
	sources               []quotaChoice
	banked                bankedUsage
	state                 string       // "", "checking", "unavailable"; set only when no window is
	week, fable, five     *quotaWindow // nil: no such window
}

// quotaWindow is a window as the band draws it.
type quotaWindow struct {
	left                int            // printed percent left; -1 unknown
	estimate            bool           // read from a terminal: printed with ~
	until               *time.Duration // to its reset; ≤ 0 passed; nil: none
	faded               bool
	amountAge, resetAge time.Duration // Claude measures the two fields independently.
}

func (w quotaWindow) percent() string {
	switch {
	case w.left < 0:
		return "—"
	case w.estimate:
		return "~" + strconv.Itoa(w.left) + "%"
	default:
		return strconv.Itoa(w.left) + "%"
	}
}

func (row usageRow) windows() (some, unfaded bool) {
	for _, window := range []*quotaWindow{row.week, row.fable, row.five} {
		if window != nil {
			some, unfaded = true, unfaded || !window.faded
		}
	}
	return some, unfaded
}

// A used percent can exceed 100; left saturates at 0.
func percentLeft(used float64) int {
	return 100 - int(min(100, used))
}
func usageWindowAvailable(window *api.QuotaWindow, observedAt time.Time, elapsed time.Duration) bool {
	return window != nil && (window.ResetsAt == nil || window.ResetsAt.Sub(observedAt) > elapsed)
}

// Allowance ranks consider only the two windows drawn in the compact gauge.
type quotaRank struct {
	ahead, stale bool
	receivedAt   time.Time
	machine      string
}

func (rank quotaRank) preferredTo(other quotaRank) bool {
	switch {
	case rank.ahead != other.ahead:
		return rank.ahead
	case rank.ahead && rank.stale != other.stale:
		return !rank.stale
	default:
		return rank.receivedAt.After(other.receivedAt) || rank.receivedAt.Equal(other.receivedAt) && rank.machine < other.machine
	}
}

// Keep the compact window pair from one observation, with its own clock.
// Named meters also count as measurements when only details can display them.
func (m *model) nativeWindows(row *usageRow) bool {
	var measured bool
	var chosen usageProfile
	var rank quotaRank
	for _, choice := range row.sources {
		consider := func(sample usageProfile, failed bool) {
			report := sample.profile.Report
			if report == nil || report.Seat != quotaIdentity(choice.sample.profile) {
				return
			}
			for _, meter := range report.Meters {
				measured = measured || len(meter.Windows) > 0
			}
			if report.FiveHour == nil && report.SevenDay == nil {
				return
			}
			elapsed := max(0, m.now.Sub(sample.receivedAt))
			ahead := usageWindowAvailable(report.FiveHour, sample.observedAt, elapsed) || usageWindowAvailable(report.SevenDay, sample.observedAt, elapsed)
			candidate := quotaRank{ahead, failed || sample.age(m.now) >= usageStaleAfter, sample.receivedAt, choice.machine}
			if chosen.profile.Report == nil || candidate.preferredTo(rank) {
				chosen, rank = sample, candidate
			}
		}
		consider(choice.summary, m.usagePeers[m.peerIndex(choice.machine)].failure != nil || choice.summary.profile.ReadState == "unavailable")
		if read := choice.detail; read != nil && read.detail != nil {
			consider(read.sample(), read.failed)
		}
	}
	if report := chosen.profile.Report; report != nil {
		hostNow := chosen.observedAt.Add(max(0, m.now.Sub(chosen.receivedAt)))
		window := func(quota *api.QuotaWindow) *quotaWindow {
			if quota == nil {
				return nil
			}
			projected := &quotaWindow{left: percentLeft(quota.UsedPercent), faded: rank.stale}
			if quota.ResetsAt != nil {
				until := quota.ResetsAt.Sub(hostNow)
				projected.until, projected.faded = &until, rank.stale || until <= 0
			}
			return projected
		}
		row.five, row.week = window(report.FiveHour), window(report.SevenDay)
		measured = true
	}
	return measured
}

// Sessions arrive in numeric id order. The first sample with both windows wins.
func codexTerminalSample(peer fleetclient.Peer, key, provider string) *api.TerminalUsage {
	var candidate *api.TerminalUsage
	for i := range peer.Sessions {
		session := &peer.Sessions[i]
		usage := session.TerminalUsage
		if usage == nil || session.Connection != nil || session.Agent == nil ||
			session.Agent.Provider != provider || session.Agent.Profile != key {
			continue
		}
		if usage.FiveHour != nil && usage.SevenDay != nil {
			return usage
		}
		if candidate == nil || candidate.FiveHour == nil && candidate.SevenDay == nil {
			candidate = usage
		}
	}
	return candidate
}

// Terminal history can predate a login switch. A verified source can offer
// a separate physical estimate when it has no usable native windows.
func (m *model) physicalUsage(choice quotaChoice, profile api.Profile, verified bool) (usageRow, bool) {
	row := usageRow{profile: profile, sources: []quotaChoice{choice}}
	peer := m.peers[m.peerIndex(choice.machine)]
	var terminal *api.TerminalUsage
	if peer.Error == nil {
		terminal = codexTerminalSample(peer, choice.key, choice.provider)
	}
	if verified && terminal == nil {
		return row, false
	}

	measured := m.nativeWindows(&row)
	if !verified {
		row.banked = m.accountBank(row.sources)
	}
	native, fresh := row.windows()
	faded := m.now.Sub(peer.ReceivedAt) >= usageStaleAfter
	if terminal != nil && (terminal.FiveHour != nil || terminal.SevenDay != nil) && !fresh && (!faded || !native) {
		window := func(quota *api.QuotaWindow) *quotaWindow {
			if quota == nil {
				return nil
			}
			return &quotaWindow{left: percentLeft(quota.UsedPercent), estimate: true, faded: faded}
		}
		row.five, row.week = window(terminal.FiveHour), window(terminal.SevenDay)
		return row, true
	}
	return row, !verified && (measured || row.banked.count != nil)
}

func (m *model) usageRows() []usageRow {
	var rows, physical []usageRow
	seats := make(map[string]int)
	claude := make(map[string]int)
	for _, choice := range m.quotaChoices() {
		profile := choice.summary.profile.Profile
		if profile.Key == "" {
			profile = api.Profile{Key: choice.key, Provider: choice.provider, Label: choice.label, AccountScope: choice.scope}
		}
		if choice.provider == "Claude" {
			index, exists := claude[choice.key]
			if !exists {
				index = len(rows)
				claude[choice.key] = index
				rows = append(rows, m.claudeUsageRow(profile))
			}
			rows[index].sources = append(rows[index].sources, choice)
			continue
		}
		if choice.denied {
			continue
		}
		seat := quotaIdentity(choice.sample.profile)
		if seat != "" {
			index, exists := seats[seat]
			if !exists {
				index = len(rows)
				seats[seat] = index
				rows = append(rows, usageRow{profile: profile, seat: seat})
			}
			rows[index].sources = append(rows[index].sources, choice)
		}
		if row, measured := m.physicalUsage(choice, profile, seat != ""); measured {
			physical = append(physical, row)
		}
	}
	visible := rows[:0]
	for _, row := range rows {
		if row.seat != "" {
			row.banked = m.accountBank(row.sources)
			if !m.nativeWindows(&row) && row.banked.count == nil {
				continue
			}
		}
		visible = append(visible, row)
	}
	for _, known := range m.claudeUsage {
		if _, exists := claude[known.Key]; !exists {
			visible = append(visible, m.claudeUsageRow(known.Profile))
		}
	}
	// Apply height limits after aliases merge and measured accounts come first.
	rows = append(visible, physical...)
	usageNames(rows)
	return rows
}

func usageNames(rows []usageRow) {
	accounts := make(map[string]int)
	for _, row := range rows {
		if row.seat != "" || row.profile.Provider != "Codex" {
			accounts[row.profile.Key]++
		}
	}
	names, shortNames := make(map[string]bool), make(map[string]bool)
	for i := range rows {
		row := &rows[i]
		name := displaytext.SingleLine(row.profile.Key)
		qualifier := ""
		switch {
		case row.profile.Provider == "Codex" && row.seat == "":
			name = "@" + name
			qualifier = row.sources[0].host
		case accounts[row.profile.Key] > 1:
			qualifier = row.profile.Provider
			if row.seat != "" {
				qualifier = row.sources[0].host
			}
		}
		row.name = name
		row.shortName = ansi.Truncate(name, usageName, "…")
		if qualifier != "" {
			qualifier = displaytext.SingleLine(qualifier)
			row.name += "/" + qualifier
			// Reserve cells for both the profile and the distinguishing host.
			left := ansi.Truncate(name, max(usageName/2, usageName-1-ansi.StringWidth(qualifier)), "…")
			right := usageName - 1 - ansi.StringWidth(left)
			if w := ansi.StringWidth(qualifier); w > right {
				qualifier = "…" + ansi.Cut(qualifier, w-right+1, w)
			}
			row.shortName = left + "/" + qualifier
		}
		if names[row.name] && len(row.sources) != 0 {
			row.name += " (" + row.sources[0].machine + ")"
		}
		names[row.name] = true
		base := row.shortName
		for n := 2; shortNames[row.shortName]; n++ {
			suffix := "#" + strconv.Itoa(n)
			row.shortName = ansi.Truncate(base, usageName-len(suffix), "…") + suffix
		}
		shortNames[row.shortName] = true
	}
}

// Verified rows precede fallback estimates from the same physical target.
func usageRowFor(rows []usageRow, target quotaTarget) *usageRow {
	for i := range rows {
		if quotaTargetIndex(rows[i].sources, target) >= 0 {
			return &rows[i]
		}
	}
	return nil
}

func (m *model) usageRowFor(target quotaTarget) *usageRow {
	return usageRowFor(m.usageRows(), target)
}
func (m *model) usageDeclarationState() string {
	full, completed, failed, pending := true, false, false, false
	for index, peer := range m.peers {
		lane := m.inventoryLanes[index]
		pending = pending || lane.flight != 0 || lane.writing || lane.trailing
		full = full && peer.Profiles != nil
		completed = completed || peer.Profiles != nil || peer.Error != nil
		failed = failed || peer.Error != nil
	}
	choices := m.quotaChoices()
	for _, choice := range choices {
		if choice.reachable && choice.sample.receivedAt.IsZero() && choice.sample.profile.ReadState != "unavailable" {
			return "checking usage"
		}
	}
	if len(choices) > 0 {
		return "usage unavailable"
	}
	if full {
		return "no agent profiles"
	}
	for _, peer := range m.usagePeers {
		completed = completed || peer.profiles != nil || peer.failure != nil
	}
	if !completed || pending && !failed {
		return "checking usage"
	}
	return "profile declarations unavailable"
}
func (m *model) selectedUsageTarget() quotaTarget {
	if row := m.selectedRow(); row != nil {
		current := row.Current()
		if agent := current.Agent; agent != nil {
			return quotaTarget{current.Machine, agent.Profile, agent.Provider}
		}
	}
	return quotaTarget{}
}

func countdown(until time.Duration, now time.Time) string {
	if until > 0 {
		switch minutes := int(until / time.Minute); {
		case minutes >= 24*60:
			return fmt.Sprintf("%dd %dh", minutes/(24*60), minutes/60%24)
		case minutes >= 60:
			return fmt.Sprintf("%dh %dm", minutes/60, minutes%60)
		case minutes > 0:
			return strconv.Itoa(minutes) + "m"
		default:
			return "<1m"
		}
	}
	switch {
	case until > -time.Minute:
		return "<1m ago"
	case until > -time.Hour:
		return fmt.Sprintf("%dm ago", -until/time.Minute)
	case until > -24*time.Hour:
		return fmt.Sprintf("%dh ago", -until/time.Hour)
	case until > -7*24*time.Hour:
		return fmt.Sprintf("%dd ago", -until/(24*time.Hour))
	case until > -365*24*time.Hour:
		return fmt.Sprintf("%dw ago", -until/(7*24*time.Hour))
	default:
		return now.Add(until).UTC().Format("2006-01") // in UTC, as resets are reported
	}
}

func (m *model) weeklyQuota(room int) line {
	if room <= 0 {
		return nil
	}
	rows := m.usageRows()
	if len(rows) == 0 {
		if state := m.usageDeclarationState(); ansi.StringWidth(state) <= room {
			return line{{text: state}}
		}
		return nil
	}
	focused := usageRowFor(rows, m.selectedUsageTarget())
	all := line{{text: "7d quota left"}}
	var selected line
	for i := range rows {
		row := &rows[i]
		name, amount := span{text: row.name}, span{text: "—", role: quietRole}
		if row.week != nil {
			amount = percentCell(row.week, 0)
			if row.week.faded {
				name.role = quietRole
			}
		}
		item := line{name, {text: " "}, amount}
		one := line{name, {text: " 7d ", role: name.role}, amount}
		switch {
		case row.state != "":
			item = append(item, span{text: " "}, span{text: row.state, role: mutedRole, italic: true})
			one = item
		case row.week != nil && row.week.left >= 0:
			one = append(one, span{text: " left", role: name.role})
			if age := claudeusage.StaleAge(row.week.amountAge); age != "" {
				label := span{text: " (" + age + " old)", role: quietRole}
				item = append(item, label)
				one = append(one, label)
				if one.width() > room {
					one = line{{text: "7d "}, amount, {text: " left", role: name.role}, label}
				}
			}
		}
		all = append(append(all, span{text: "  "}), item...)
		if row == focused {
			if one.width() > room && one[0].text == row.name {
				one[0].text = row.shortName
			}
			selected = one
		}
	}
	if all.width() <= room {
		return all
	}
	if selected != nil && selected.width() <= room {
		return selected
	}
	return nil
}

// Preserve the original minimum grid width. Where space is tight the weekly
// gauge yields cells for the banked count; the expiry column only uses extra room.
const (
	usageName      = 11
	usageGauge     = 24
	usagePercent   = 5
	usageFable     = 7
	usageCountdown = 7
	usageMinLines  = 3
	usageBanked    = len("banked")
	usageExpiry    = len("next expiry")
	usageWidth     = usageName + 2 + usageGauge + 1 + usagePercent + 2 + usageCountdown + 3 + usagePercent + 2 + usageCountdown
)

// usageGrid includes the Fable column and its gap when a Claude profile is known.
func usageGrid(rows []usageRow) int {
	for _, row := range rows {
		if row.profile.Provider == "Claude" {
			return usageWidth + usageFable + 2
		}
	}
	return usageWidth
}

func (m *model) usageBand(limit, width int) ([]line, []quotaChoice) {
	if limit < usageMinLines || width < usageWidth {
		return nil, nil
	}
	rows := m.usageRows()
	grid := usageGrid(rows)
	if width < grid {
		return nil, nil
	}
	fableColumn := grid > usageWidth
	head := line{{text: cell("usage", usageName) + "  ", role: quietRole, bold: true}}
	if len(rows) == 0 {
		return []line{append(head, span{text: m.usageDeclarationState(), role: mutedRole, italic: true})}, nil
	}
	focused := usageRowFor(rows, m.selectedUsageTarget())
	cut := 0
	if len(rows)+1 > limit {
		cut = len(rows) - (limit - 2)
		rows = rows[:limit-2]
	}
	var wanted []quotaChoice
	bankedWidth, expiryWidth, gauge := 0, usageExpiry, usageGauge
	for _, row := range rows {
		if row.profile.Provider != "Codex" {
			continue
		}
		count, expiry, _ := compactBankedText(row.banked)
		bankedWidth = max(usageBanked, bankedWidth, len(count))
		expiryWidth = max(expiryWidth, len(expiry))
	}
	// The date needs both its ordinary opening width and enough space for
	// the actual values after a retained count or date acquired an age.
	minDate := grid - usageGauge + 1 + bankedWidth + 1 + expiryWidth + 2
	expiryColumn := bankedWidth > 0 && width >= max(grid+usageBanked+1+usageExpiry+2, minDate)
	resetWidth := usageCountdown
	if bankedWidth > 0 {
		room := width - grid + usageGauge - bankedWidth - 1
		if expiryColumn {
			room -= expiryWidth + 2
		}
		if room < 1 {
			// Very large counts retain every digit. Shorten the two refill
			// cells equally when even a single gauge cell would not fit.
			reduction := (2 - room) / 2
			resetWidth -= reduction
			room += 2 * reduction
		}
		gauge = min(usageGauge, room)
	}
	baseWidth := grid - usageGauge + gauge - 2*(usageCountdown-resetWidth)
	heavy := "━"
	if m.ground.raise == nil {
		heavy = "═"
	}
	// Titles align as their columns' cells do; a sample is one cell.
	head = append(head, span{text: cell("", gauge)}, span{text: " "},
		span{text: fmt.Sprintf("%*s", usagePercent-len(" 7d"), heavy)}, span{text: " 7d", role: quietRole}, span{text: "  "})
	if fableColumn {
		head = append(head, span{text: " ", under: ansi.UnderlineSingle, underRole: goldRole},
			span{text: " fable", role: quietRole}, span{text: "  "})
	}
	head = append(head, span{text: "┴"}, span{text: cell(" reset", resetWidth-1), role: quietRole}, span{text: "   "},
		span{text: fmt.Sprintf("%*s", usagePercent, "5h"), role: quietRole}, span{text: "  "}, span{text: cell("reset", resetWidth), role: quietRole})
	if bankedWidth > 0 {
		head = append(head, span{text: fmt.Sprintf(" %*s", bankedWidth, "banked"), role: quietRole})
		if expiryColumn {
			head = append(head, span{text: "  " + cell("next expiry", expiryWidth), role: quietRole})
		}
	}
	lines := []line{head}
	frame := -1
	if !m.reveal.IsZero() {
		frame = int(m.now.Sub(m.reveal) / revealFrame)
	}
	for i := range rows {
		row := &rows[i]
		name := span{text: cell(row.shortName, usageName) + "  ", bold: row == focused}
		var entry line
		switch some, unfaded := row.windows(); {
		case row.state != "":
			entry = line{name, {text: row.state, role: mutedRole, italic: true}}
		case !some:
			entry = line{name, {text: "—", role: quietRole}}
		default:
			if !unfaded {
				name.role = quietRole
			}
			entry = append(line{name}, m.weekGauge(*row, frame, gauge)...)
			entry = append(entry, span{text: " "}, percentCell(row.week, usagePercent), span{text: "  "})
			if fableColumn {
				entry = append(entry, percentCell(row.fable, usageFable), span{text: "  "})
			}
			entry = append(entry, m.countdownCell(row.week, resetWidth), span{text: "   "},
				percentCell(row.five, usagePercent), span{text: "  "}, m.countdownCell(row.five, resetWidth))
		}
		if bankedWidth > 0 {
			entry = append(entry, span{text: cell("", baseWidth-entry.width())})
			count, expiry, ink := "", "", quietRole
			if row.profile.Provider == "Codex" {
				count, expiry, ink = compactBankedText(row.banked)
				if expiryColumn && row.seat != "" {
					for _, source := range row.sources {
						if source.reachable && source.scope != "" {
							wanted = append(wanted, source)
						}
					}
				}
			}
			entry = append(entry, span{text: fmt.Sprintf(" %*s", bankedWidth, count), role: ink})
			if expiryColumn {
				entry = append(entry, span{text: "  " + cell(expiry, expiryWidth), role: quietRole})
			}
		}
		lines = append(lines, entry)
	}
	if cut > 0 {
		lines = append(lines, line{{text: fmt.Sprintf("… %d more usage rows in a taller window", cut), role: quietRole}})
	}
	return lines, wanted
}

func compactBankedText(sample bankedUsage) (count, expiry string, ink role) {
	ink = quietRole
	if sample.count == nil {
		return "?", "?", ink
	}
	ageText := func(age time.Duration) string {
		if unit := claudeusage.StaleAge(age); unit != "" {
			return " (" + unit + " old)"
		}
		return " (" + quotaAge(age) + ")"
	}
	count = strconv.Itoa(*sample.count)
	if sample.stale {
		count += ageText(sample.age)
	} else {
		ink = inkRole
	}
	switch {
	case *sample.count == 0:
	case !sample.expiryKnown:
		expiry = "?"
	case sample.nextExpiry == nil:
		expiry = "no expiry"
	default:
		expiry = sample.nextExpiry.Local().Format("2006-01-02")
	}
	if expiry != "" && expiry != "?" && sample.expiryStale {
		expiry += ageText(sample.expiryAge)
	}
	return count, expiry, ink
}

func percentCell(window *quotaWindow, width int) span {
	if window == nil {
		return span{text: cell("", width)}
	}
	role := inkRole
	if window.faded || window.left < 0 {
		role = quietRole
	}
	return span{text: fmt.Sprintf("%*s", width, window.percent()), role: role}
}

func (m *model) countdownCell(window *quotaWindow, width int) span {
	text, role := "", quietRole
	if window != nil && window.until != nil {
		text = countdown(*window.until, m.now)
		if window.left == 0 && !window.faded {
			role = inkRole
		}
	}
	return span{text: cell(text, width), role: role}
}

// Empty and full are reserved for exactly 0 and 100 percent.
func scaled(left, cells int) int {
	n := (left*cells + 50) / 100
	if left > 0 && left < 100 {
		n = min(max(n, 1), cells-1)
	}
	return n
}

func (m *model) weekGauge(row usageRow, frame, gaugeWidth int) line {
	var oldest time.Duration
	for _, window := range []*quotaWindow{row.week, row.five} {
		if window != nil {
			oldest = max(oldest, window.amountAge, window.resetAge)
		}
	}
	if row.fable != nil {
		oldest = max(oldest, row.fable.amountAge)
	}
	if age := claudeusage.StaleAge(oldest); age != "" {
		label := "oldest sample " + age + " ago"
		if len(label) > gaugeWidth {
			label = age + " old"
		}
		return line{{text: cell(label, gaugeWidth), role: quietRole}}
	}
	heavy, heavyStem, scale := "━", "┷", 2*gaugeWidth
	if m.ground.raise == nil {
		heavy, heavyStem, scale = "═", "╧", gaugeWidth
	}
	known := row.week != nil && row.week.left >= 0
	halves := 0
	if known {
		halves = scaled(row.week.left, scale) * 2 * gaugeWidth / scale
	}
	touched := (halves + 1) / 2

	fable, funded, fableRole := 0, 0, goldRole
	if row.fable != nil && row.fable.left >= 0 {
		fable = scaled(row.fable.left, gaugeWidth)
		funded = fable
		if known && row.fable.left > 2*row.week.left {
			// Keep at least one dotted cell when rounding erases the excess.
			funded = min(scaled(2*row.week.left, gaugeWidth), fable-1)
		}
		if row.fable.faded {
			fableRole = quietRole
		}
	}

	stem := -1
	if row.week != nil && row.week.until != nil && *row.week.until > 0 {
		// For until > 0, (until − 1) / cell is ⌈until / cell⌉ − 1.
		stem = min(int((*row.week.until-1)/(7*24*time.Hour/time.Duration(gaugeWidth))), gaugeWidth-1)
	}
	chomper := -1
	if known && frame >= 0 {
		chomper = gaugeWidth - 1 - frame/2
	}
	generalRole := inkRole
	if row.week != nil && row.week.faded {
		generalRole = quietRole
	}
	var gauge line
	for index := range gaugeWidth {
		glyph, stemGlyph, role := "─", "┴", quietRole
		switch {
		case !known:
			glyph = " "
		case index < halves/2:
			glyph, stemGlyph, role = heavy, heavyStem, generalRole
		case index < touched:
			glyph, stemGlyph, role = "╾", "┵", generalRole
		}
		switch {
		case index == chomper && index >= touched:
			glyph, role = "◕", goldRole
			if frame%2 == 1 && index > touched {
				glyph = "●"
			}
		case index == stem:
			glyph, role = stemGlyph, generalRole
		case index >= touched && index < chomper:
			glyph, role = "╍", quietRole
		}
		under := ansi.UnderlineNone
		switch {
		case index < funded:
			under = ansi.UnderlineSingle
		case index < fable:
			under = ansi.UnderlineDotted
		}
		if last := len(gauge) - 1; last >= 0 && gauge[last].role == role && gauge[last].under == under {
			gauge[last].text += glyph
		} else {
			gauge = append(gauge, span{text: glyph, role: role, under: under, underRole: fableRole})
		}
	}
	return gauge
}
