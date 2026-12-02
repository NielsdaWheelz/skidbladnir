package sessionui

import (
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type bankedUsage struct {
	count                           *int
	source                          quotaChoice
	age, expiryAge                  time.Duration
	stale, expiryStale, expiryKnown bool
	nextExpiry                      *time.Time
}

type bankObservation struct {
	target   quotaTarget
	sample   usageProfile
	detailed bool
}

// Native measurements may predate the read that observed the current login.
func (a bankObservation) newerThan(b bankObservation) bool {
	ar, br := a.sample.profile.Report, b.sample.profile.Report
	if a.target == b.target && ar != nil && br != nil && !ar.ReportedAt.Equal(br.ReportedAt) {
		return ar.ReportedAt.After(br.ReportedAt)
	}
	return a.newerEnvelope(b)
}

func (a bankObservation) newerEnvelope(b bankObservation) bool {
	// Host clocks need only agree with themselves. Poll order spans machines.
	if a.target == b.target && !a.sample.observedAt.Equal(b.sample.observedAt) {
		return a.sample.observedAt.After(b.sample.observedAt)
	}
	if a.sample.poll != b.sample.poll {
		return a.sample.poll > b.sample.poll
	}
	if a.detailed != b.detailed {
		return a.detailed
	}
	if !a.sample.receivedAt.Equal(b.sample.receivedAt) {
		return a.sample.receivedAt.After(b.sample.receivedAt)
	}
	if a.target.machine != b.target.machine {
		return a.target.machine < b.target.machine
	}
	return a.target.key < b.target.key
}

func (sample usageProfile) age(now time.Time) time.Duration {
	return max(0, sample.observedAt.Sub(sample.profile.Report.ReportedAt)+max(0, now.Sub(sample.receivedAt)))
}

// A different measured count retires earlier lists, even if the seat later
// returns to its old count. Other targets' retained native windows survive.
func (m *model) invalidateQuotaGrants(choice quotaChoice, sample usageProfile, detailed bool) {
	report := sample.profile.Report
	if report == nil || report.Seat == "" || report.BankedCount == nil || *report.BankedCount < 0 {
		return
	}
	incoming := bankObservation{choice.quotaTarget, sample, detailed}
	for target, read := range m.bankReads {
		if read.detail == nil {
			continue
		}
		old := read.detail.Profile.Report
		if old != nil && old.Seat == report.Seat && old.BankedCount != nil && *old.BankedCount != *report.BankedCount &&
			incoming.newerThan(bankObservation{target, read.sample(), true}) {
			read.grantsInvalid = true
		}
	}
}

// Compare balance observations independently of the source of grant terms.
func (a bankObservation) preferredBalance(b bankObservation, now time.Time) bool {
	if !measuredBalance(a.sample) {
		return false
	}
	if !measuredBalance(b.sample) {
		return true
	}
	aStale := a.sample.failed || a.sample.age(now) >= usageStaleAfter
	bStale := b.sample.failed || b.sample.age(now) >= usageStaleAfter
	if aStale != bStale {
		return !aStale
	}
	return a.newerThan(b)
}

func (m *model) accountBank(choices []quotaChoice) bankedUsage {
	var row bankedUsage
	var winner, terms bankObservation
	var termsRead *bankRead
	for _, choice := range choices {
		count := bankObservation{choice.quotaTarget, choice.balance, false}
		count.sample.failed = count.sample.failed || choice.balanceFailed
		if read := choice.detail; read != nil {
			detail := bankObservation{choice.quotaTarget, read.detailBalance, true}
			if detail.preferredBalance(count, m.now) {
				count = detail
			}
			if read.detail != nil && read.detail.Profile.Report != nil {
				candidate := bankObservation{choice.quotaTarget, read.sample(), true}
				if termsRead == nil || candidate.newerThan(terms) {
					terms, termsRead = candidate, read
				}
			}
		}
		if count.preferredBalance(winner, m.now) {
			winner = count
			row.count, row.source = count.sample.profile.Report.BankedCount, choice
			row.age = count.sample.age(m.now)
			row.stale = count.sample.failed || row.age >= usageStaleAfter
		}
	}
	if row.count == nil || *row.count == 0 || termsRead == nil || termsRead.grantsInvalid {
		return row
	}
	sample := terms.sample
	report := sample.profile.Report
	if report.Seat == "" || report.BankedCount == nil || *report.BankedCount != *row.count {
		return row
	}
	hostNow := sample.observedAt.Add(max(0, m.now.Sub(sample.receivedAt)))
	row.nextExpiry, row.expiryKnown = bankedExpiry(report, hostNow)
	row.expiryAge = sample.age(m.now)
	row.expiryStale = termsRead.failed || row.expiryAge >= usageStaleAfter
	return row
}

// The client admits distinct, recognized grants with valid terms. An expiry
// may pass after receipt, while only the provider can change the count.
func bankedExpiry(report *api.QuotaReport, hostNow time.Time) (*time.Time, bool) {
	if report.BankedCount == nil || *report.BankedCount != len(report.Grants) || report.Grants == nil {
		return nil, false
	}
	var next *time.Time
	for _, grant := range report.Grants {
		if expiry := grant.ExpiresAt; expiry != nil {
			if !expiry.After(hostNow) {
				return nil, false
			}
			if next == nil || expiry.Before(*next) {
				next = expiry
			}
		}
	}
	return next, true
}
