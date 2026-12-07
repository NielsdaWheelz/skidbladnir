package api

import (
	"maps"
	"slices"
	"time"
)

func (e *CodexEvidence) Observe(order QuotaOrder, report *QuotaReport) {
	var sample CodexEvidence
	if report.FiveHour != nil || report.SevenDay != nil {
		sample.Windows = []CodexWindows{{Order: order, FiveHour: report.FiveHour, SevenDay: report.SevenDay}}
	}
	for _, meter := range report.Meters {
		if sample.Meters == nil {
			sample.Meters = make(map[string]CodexMeter)
		}
		sample.Meters[meter.ID] = CodexMeter{Order: order, Meter: meter}
	}
	if report.BankedCount != nil {
		sample.Count = &CodexCount{Order: order, Value: *report.BankedCount}
	}
	if order.Detail {
		sample.Terms = &CodexTerms{Order: order, Count: report.BankedCount, Grants: report.Grants}
	}
	e.Merge(sample)
}

// Merge joins independent facts. The latest count and latest different count
// suffice to invalidate terms across a 2 → 1 → 2 even when 1 arrives last.
func (e *CodexEvidence) Merge(next CodexEvidence) (changed bool) {
	if len(next.Windows) != 0 {
		windows := slices.Concat(e.Windows, next.Windows)
		slices.SortFunc(windows, func(a, b CodexWindows) int { return b.Order.Compare(a.Order) })
		size := 1
		through := windows[0].liveThrough()
		// An older pair can only matter if it stays live after every newer
		// pair expires. Zero live-through means the deadline was omitted.
		for i := 1; i < len(windows) && !through.IsZero(); i++ {
			candidate := windows[i]
			until := candidate.liveThrough()
			if until.IsZero() || until.After(through) {
				windows[size] = candidate
				size++
				through = until
			}
		}
		windows = windows[:size]
		if !slices.EqualFunc(windows, e.Windows, func(a, b CodexWindows) bool { return a.Order.Compare(b.Order) == 0 }) {
			e.Windows = windows
			changed = true
		}
	}
	metersChanged := false
	for id, meter := range next.Meters {
		if old, exists := e.Meters[id]; !exists || meter.Order.Compare(old.Order) > 0 {
			if !metersChanged {
				// Measurements are immutable once published in a view or pulled by a peer.
				e.Meters = maps.Clone(e.Meters)
				if e.Meters == nil {
					e.Meters = make(map[string]CodexMeter)
				}
			}
			e.Meters[id] = meter
			metersChanged = true
		}
	}
	changed = changed || metersChanged
	if next.Count != nil {
		counts := [4]*CodexCount{e.Count, e.Differ, next.Count, next.Differ}
		var count, differ *CodexCount
		for _, candidate := range counts {
			if candidate != nil && (count == nil || candidate.Order.Compare(count.Order) > 0) {
				count = candidate
			}
		}
		for _, candidate := range counts {
			if candidate != nil && candidate.Value != count.Value && (differ == nil || candidate.Order.Compare(differ.Order) > 0) {
				differ = candidate
			}
		}
		changed = changed || count != e.Count || differ != e.Differ
		e.Count, e.Differ = count, differ
	}
	if next.Terms != nil && (e.Terms == nil || next.Terms.Order.Compare(e.Terms.Order) > 0) {
		e.Terms = next.Terms
		changed = true
	}
	return changed
}

func (w CodexWindows) liveThrough() time.Time {
	var through time.Time
	for _, window := range []*QuotaWindow{w.FiveHour, w.SevenDay} {
		if window == nil {
			continue
		}
		if window.ResetsAt == nil {
			return time.Time{}
		}
		if window.ResetsAt.After(through) {
			through = *window.ResetsAt
		}
	}
	return through
}

func (e CodexEvidence) CompactWindows(now time.Time) CodexWindows {
	for _, windows := range e.Windows {
		until := windows.liveThrough()
		if until.IsZero() || until.After(now) {
			return windows
		}
	}
	if len(e.Windows) != 0 {
		return e.Windows[0]
	}
	return CodexWindows{}
}

func (e CodexEvidence) AllowsDetail(order QuotaOrder, count int) bool {
	return order.Detail && !order.At.IsZero() && count > 0 && e.Count != nil && e.Count.Value == count &&
		(e.Differ == nil || order.Compare(e.Differ.Order) > 0)
}

func (e CodexEvidence) AllowsGrant(order QuotaOrder, count int, grant QuotaGrant) bool {
	t := e.Terms
	return e.AllowsDetail(order, count) && t != nil && t.Count != nil && *t.Count == count &&
		len(t.Grants) <= count && t.Order.Compare(order) >= 0 &&
		slices.ContainsFunc(t.Grants, func(current QuotaGrant) bool { return current.Equal(grant) })
}

// MergeAccounts joins restorable account evidence without touching bindings.
func (e *QuotaEvidence) MergeAccounts(next QuotaEvidence) bool {
	changed := false
	for account, sample := range next.Codex {
		record := e.Codex[account]
		if record.Merge(sample) {
			if !changed {
				e.Codex = maps.Clone(e.Codex)
				if e.Codex == nil {
					e.Codex = make(map[string]CodexEvidence)
				}
			}
			e.Codex[account] = record
			changed = true
		}
	}
	claudeChanged := false
	for _, sample := range next.Claude {
		index := slices.IndexFunc(e.Claude, func(r ClaudeUsage) bool { return r.Account == sample.Account })
		record := ClaudeUsage{}
		if index >= 0 {
			record = e.Claude[index]
		}
		before := record
		record.Merge(sample)
		if record == before {
			continue
		}
		if !claudeChanged {
			e.Claude = slices.Clone(e.Claude)
			claudeChanged = true
		}
		if index < 0 {
			e.Claude = append(e.Claude, record)
		} else {
			e.Claude[index] = record
		}
	}
	agyChanged := false
	for account, reading := range next.Antigravity {
		if account == "" || !reading.Valid() || !reading.SnapshotAt.After(e.Antigravity[account].SnapshotAt) {
			continue
		}
		if !agyChanged {
			e.Antigravity = maps.Clone(e.Antigravity)
			if e.Antigravity == nil {
				e.Antigravity = make(map[string]AntigravityUsage)
			}
			agyChanged = true
		}
		e.Antigravity[account] = reading
	}
	return changed || claudeChanged || agyChanged
}
