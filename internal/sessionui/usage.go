package sessionui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/attention"
	"github.com/NielsdaWheelz/skidbladnir/internal/claudeusage"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/x/ansi"
)

type usageProfile struct {
	profile                fleetclient.ProfileUsage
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
	claude     []fleetclient.ProfileUsage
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
	m.claudeUsage = message.claude
	for _, received := range message.peers {
		index := m.peerIndex(received.Machine)
		if index < 0 {
			continue
		}
		peer := &m.usagePeers[index]
		peer.failure = received.Error
		m.invalidateAccess(received.Machine, received.Error)
		if !received.OK {
			continue
		}
		profiles := make([]usageProfile, len(received.Profiles))
		for profileIndex, profile := range received.Profiles {
			value := usageProfile{profile: profile, observedAt: received.ObservedAt, receivedAt: received.ReceivedAt}
			if profile.Provider == "Codex" && profile.ReadState == "unavailable" {
				for _, previous := range peer.profiles {
					if previous.profile.Profile == profile.Profile && previous.profile.Report != nil {
						value.profile.Report = previous.profile.Report
						value.observedAt, value.receivedAt = previous.observedAt, previous.receivedAt
						break
					}
				}
			}
			profiles[profileIndex] = value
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
			profiles = append(profiles, usageProfile{profile: fleetclient.ProfileUsage{Profile: profile, ReadState: "ok"}})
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

// usageRow is one profile at m.now: the one contract between provider
// selection and drawing.
type usageRow struct {
	profile           fleetclient.Profile
	state             string       // "", "checking", "unavailable"; set only when no window is
	week, fable, five *quotaWindow // nil: no such window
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
func usageLater(receivedAt time.Time, machine string, previous time.Time, previousMachine string) bool {
	return receivedAt.After(previous) || receivedAt.Equal(previous) && machine < previousMachine
}

// nativeUsage projects one native report across hosts: one with a window still
// ahead, fresh before stale, then the later receipt; else the latest whose
// windows have all passed. A host whose access was rejected offers none.
func (m *model) nativeUsage(profile fleetclient.Profile) usageRow {
	var chosen, expired *usageProfile
	var chosenMachine, expiredMachine string
	chosenStale, unavailable, absent := false, false, false
	for index, peer := range m.usagePeers {
		relevant := peer.profiles == nil
		for _, value := range peer.profiles {
			relevant = relevant || value.profile.Key == profile.Key && value.profile.Provider == profile.Provider
		}
		if !relevant {
			continue
		}
		if accessRejected(m.peers[index].Error) {
			unavailable = true
			continue
		}
		failed := peer.failure != nil
		unavailable = unavailable || failed
		for index := range peer.profiles {
			value := &peer.profiles[index]
			if value.profile.Key != profile.Key || value.profile.Provider != profile.Provider {
				continue
			}
			unavailable = unavailable || value.profile.ReadState == "unavailable"
			report := value.profile.Report
			if report == nil {
				absent = absent || !value.receivedAt.IsZero()
				continue
			}
			elapsed := max(0, m.now.Sub(value.receivedAt))
			if !usageWindowAvailable(report.FiveHour, value.observedAt, elapsed) && !usageWindowAvailable(report.SevenDay, value.observedAt, elapsed) {
				absent = true
				if (report.FiveHour != nil || report.SevenDay != nil) && (expired == nil || usageLater(value.receivedAt, peer.machine.Handle, expired.receivedAt, expiredMachine)) {
					expired, expiredMachine = value, peer.machine.Handle
				}
				continue
			}
			stale := failed || value.profile.ReadState == "unavailable" || value.observedAt.Sub(report.ReportedAt)+elapsed >= usageStaleAfter
			if chosen == nil || !stale && chosenStale || stale == chosenStale && usageLater(value.receivedAt, peer.machine.Handle, chosen.receivedAt, chosenMachine) {
				chosen, chosenMachine, chosenStale = value, peer.machine.Handle, stale
			}
		}
	}
	if chosen == nil {
		chosen = expired
	}
	switch {
	case chosen != nil:
		elapsed := max(0, m.now.Sub(chosen.receivedAt))
		window := func(quota *api.QuotaWindow) *quotaWindow {
			if quota == nil {
				return nil
			}
			projected := &quotaWindow{left: percentLeft(quota.UsedPercent), faded: chosenStale}
			if quota.ResetsAt != nil {
				until := quota.ResetsAt.Sub(chosen.observedAt.Add(elapsed))
				projected.until, projected.faded = &until, chosenStale || until <= 0
			}
			return projected
		}
		return usageRow{profile: profile, week: window(chosen.profile.Report.SevenDay), five: window(chosen.profile.Report.FiveHour)}
	case unavailable:
		return usageRow{profile: profile, state: "unavailable"}
	case absent:
		return usageRow{profile: profile}
	default:
		return usageRow{profile: profile, state: "checking"}
	}
}
func (m *model) codexTerminalUsage(profile fleetclient.Profile) usageRow {
	var terminal *fleetclient.Session
	var machine string
	var receivedAt time.Time
	unavailable, absent := false, false
	for _, peer := range m.peers {
		declared := false
		for _, local := range peer.Profiles {
			declared = declared || local.Key == profile.Key && local.Provider == profile.Provider
		}
		if !declared {
			unavailable = unavailable || peer.Profiles == nil && peer.Error != nil
			continue
		}
		if peer.Error != nil {
			unavailable = true
			continue
		}
		absent = true
		candidate, unknown := codexTerminalSample(peer, profile.Key, profile.Provider)
		unavailable = unavailable || unknown
		if candidate != nil && (terminal == nil || usageLater(peer.ReceivedAt, peer.Machine, receivedAt, machine)) {
			terminal, machine, receivedAt = candidate, peer.Machine, peer.ReceivedAt
		}
	}
	switch {
	case terminal != nil:
		faded := m.now.Sub(receivedAt) >= usageStaleAfter
		window := func(quota *api.QuotaWindow) *quotaWindow {
			if quota == nil {
				return nil
			}
			return &quotaWindow{left: percentLeft(quota.UsedPercent), estimate: true, faded: faded}
		}
		return usageRow{profile: profile, week: window(terminal.TerminalUsage.SevenDay), five: window(terminal.TerminalUsage.FiveHour)}
	case unavailable:
		return usageRow{profile: profile, state: "unavailable"}
	case absent:
		return usageRow{profile: profile}
	default:
		return usageRow{profile: profile, state: "checking"}
	}
}

// codexTerminalSample chooses the most complete attributable local reading on one host.
func codexTerminalSample(peer fleetclient.Peer, key, provider string) (*fleetclient.Session, bool) {
	unavailable := false
	var candidate *fleetclient.Session
	count := 0
	for index := range peer.Sessions {
		session := &peer.Sessions[index]
		if session.Agent == nil {
			unavailable = unavailable || session.TerminalStatus.Source == api.SourceUnavailable
			continue
		}
		if session.Agent.Provider != provider || session.Agent.Profile != key || session.Connection != nil {
			continue
		}
		unavailable = unavailable || session.TerminalStatus.Source == api.SourceUnavailable
		usage := session.TerminalUsage
		if usage == nil {
			continue
		}
		known := 0
		if usage.FiveHour != nil {
			known++
		}
		if usage.SevenDay != nil {
			known++
		}
		if candidate == nil || known > count || known == count && fleetclient.CompareSessions(*session, *candidate) < 0 {
			candidate, count = session, known
		}
	}
	return candidate, unavailable
}

func (m *model) usageProfiles() []fleetclient.Profile {
	profiles := []fleetclient.Profile{}
	add := func(profile fleetclient.Profile) {
		for _, present := range profiles {
			if present.Key == profile.Key {
				return
			}
		}
		profiles = append(profiles, profile)
	}
	for _, peer := range m.peers {
		for _, profile := range peer.Profiles {
			add(profile)
		}
	}
	for _, peer := range m.usagePeers {
		for _, profile := range peer.profiles {
			add(profile.profile.Profile)
		}
	}
	for _, known := range m.claudeUsage {
		add(known.Profile)
	}
	return profiles
}

func (m *model) usageRows(profiles []fleetclient.Profile) []usageRow {
	rows := make([]usageRow, len(profiles))
	for index, profile := range profiles {
		switch profile.Provider {
		case "Codex":
			native, terminal := m.nativeUsage(profile), m.codexTerminalUsage(profile)
			nativeSome, nativeUnfaded := native.windows()
			terminalSome, terminalUnfaded := terminal.windows()
			switch {
			case nativeUnfaded:
				rows[index] = native
			case terminalUnfaded:
				rows[index] = terminal
			case nativeSome:
				rows[index] = native
			case terminalSome:
				rows[index] = terminal
			default:
				rows[index] = native
			}
		case "Claude":
			rows[index] = m.claudeUsageRow(profile)
		default:
			rows[index] = usageRow{profile: profile}
		}
	}
	return rows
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
func (m *model) selectedProfile() string {
	if row := m.selectedRow(); row != nil {
		if agent := m.current(row).Agent; agent != nil {
			return agent.Profile
		}
	}
	return ""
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
	rows := m.usageRows(m.usageProfiles())
	if len(rows) == 0 {
		if state := m.usageDeclarationState(); ansi.StringWidth(state) <= room {
			return line{{text: state}}
		}
		return nil
	}
	selectedProfile := m.selectedProfile()
	all := line{{text: "7d quota left"}}
	var selected line
	for _, row := range rows {
		name, amount := span{text: attention.SingleLine(row.profile.Key)}, span{text: "—", role: quietRole}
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
		if row.profile.Key == selectedProfile {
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
func usageGrid(profiles []fleetclient.Profile) int {
	for _, profile := range profiles {
		if profile.Provider == "Claude" {
			return usageWidth + usageFable + 2
		}
	}
	return usageWidth
}

func (m *model) usageBand(limit, width int) ([]line, []quotaChoice) {
	if limit < usageMinLines || width < usageWidth {
		return nil, nil
	}
	profiles := m.usageProfiles()
	grid := usageGrid(profiles)
	if width < grid {
		return nil, nil
	}
	fableColumn := grid > usageWidth
	head := line{{text: cell("usage", usageName) + "  ", role: quietRole, bold: true}}
	if len(profiles) == 0 {
		return []line{append(head, span{text: m.usageDeclarationState(), role: mutedRole, italic: true})}, nil
	}
	cut := 0
	if len(profiles)+1 > limit {
		cut = len(profiles) - (limit - 2)
		profiles = profiles[:limit-2]
	}
	var banked map[string]bankedUsage
	var wanted []quotaChoice
	bankedWidth, gauge := 0, usageGauge
	expiryColumn := false
	visibleCodex := make(map[string]bool)
	for _, profile := range profiles {
		if profile.Provider == "Codex" {
			visibleCodex[profile.Key] = true
		}
	}
	if len(visibleCodex) > 0 {
		choices := slices.DeleteFunc(m.quotaChoices(), func(choice quotaChoice) bool { return !visibleCodex[choice.key] })
		banked = compactBanked(choices, m.bankReads, m.now)
		bankedWidth = usageBanked
		for key := range visibleCodex {
			if count := banked[key].count; count != nil {
				bankedWidth = max(bankedWidth, len(strconv.Itoa(*count)))
			}
		}
		gauge = min(usageGauge, width-grid+usageGauge-bankedWidth-1)
		expiryColumn = width >= grid+bankedWidth+1+usageExpiry+2
	}
	baseWidth := grid - usageGauge + gauge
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
	head = append(head, span{text: "┴"}, span{text: cell(" reset", usageCountdown-1), role: quietRole}, span{text: "   "},
		span{text: fmt.Sprintf("%*s", usagePercent, "5h"), role: quietRole}, span{text: "  "}, span{text: cell("reset", usageCountdown), role: quietRole})
	if bankedWidth > 0 {
		head = append(head, span{text: fmt.Sprintf(" %*s", bankedWidth, "banked"), role: quietRole})
		if expiryColumn {
			head = append(head, span{text: "  " + cell("next expiry", usageExpiry), role: quietRole})
		}
	}
	lines := []line{head}
	selected := m.selectedProfile()
	frame := -1
	if !m.reveal.IsZero() {
		frame = int(m.now.Sub(m.reveal) / revealFrame)
	}
	for _, row := range m.usageRows(profiles) {
		name := span{text: cell(row.profile.Key, usageName) + "  ", bold: row.profile.Key == selected}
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
			entry = append(line{name}, m.weekGauge(row, frame, gauge)...)
			entry = append(entry, span{text: " "}, percentCell(row.week, usagePercent), span{text: "  "})
			if fableColumn {
				entry = append(entry, percentCell(row.fable, usageFable), span{text: "  "})
			}
			entry = append(entry, m.countdownCell(row.week), span{text: "   "},
				percentCell(row.five, usagePercent), span{text: "  "}, m.countdownCell(row.five))
		}
		if bankedWidth > 0 {
			entry = append(entry, span{text: cell("", baseWidth-entry.width())})
			count, expiry, ink := "", "", quietRole
			if row.profile.Provider == "Codex" {
				sample := banked[row.profile.Key]
				count, expiry, ink = compactBankedText(sample)
				source := sample.source
				if expiryColumn && sample.count != nil && *sample.count > 0 && !sample.varies && !sample.stale &&
					source.scope != "" && source.sample.profile.Report != nil && source.sample.profile.Report.Seat != "" {
					wanted = append(wanted, source)
				}
			}
			entry = append(entry, span{text: fmt.Sprintf(" %*s", bankedWidth, count), role: ink})
			if expiryColumn {
				entry = append(entry, span{text: "  " + cell(expiry, usageExpiry), role: quietRole})
			}
		}
		lines = append(lines, entry)
	}
	if cut > 0 {
		lines = append(lines, line{{text: fmt.Sprintf("… %d more profiles in a taller window", cut), role: quietRole}})
	}
	return lines, wanted
}

func compactBankedText(sample bankedUsage) (count, expiry string, ink role) {
	ink = quietRole
	switch {
	case sample.varies:
		return "varies", "", ink
	case sample.count == nil:
		return "?", "?", ink
	}
	count = strconv.Itoa(*sample.count)
	if !sample.stale {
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

func (m *model) countdownCell(window *quotaWindow) span {
	text, role := "", quietRole
	if window != nil && window.until != nil {
		text = countdown(*window.until, m.now)
		if window.left == 0 && !window.faded {
			role = inkRole
		}
	}
	return span{text: cell(text, usageCountdown), role: role}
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
