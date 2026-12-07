package gateway

import (
	"cmp"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/NielsdaWheelz/skidbladnir/internal/usagehistory"
)

func (g *Gateway) readUsageHistory(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, errorInvalidRequest)
		return
	}
	for k, v := range q {
		if len(v) != 1 || (k != "days" && k != "provider" && k != "account" && k != "timeZone" && k != "at") {
			writeError(w, errorInvalidRequest)
			return
		}
	}
	days := 30
	if q.Has("days") {
		days, err = strconv.Atoi(q.Get("days"))
	}
	provider, account := q.Get("provider"), q.Get("account")
	if err != nil || (days != 1 && days != 7 && days != 30 && days != 90) || (provider != "" && provider != "Claude" && provider != "Codex") {
		writeError(w, errorInvalidRequest)
		return
	}
	zone := machine.TimeZone()
	if name := q.Get("timeZone"); name != "" {
		zone, err = time.LoadLocation(name)
		if err != nil {
			writeError(w, errorInvalidRequest)
			return
		}
	}
	profiles := g.sessions.Profiles()
	accounts := []api.UsageHistoryAccount{}
	known := map[string]bool{}
	for _, p := range profiles {
		if p.Provider == "" {
			continue
		}
		id := agentruntime.ConfiguredAccountScope(p)
		if known[id] {
			continue
		}
		known[id] = true
		label := string(p.Key)
		if p.Label != "" && p.Label != label {
			label = p.Label + " (" + label + ")"
		}
		accounts = append(accounts, api.UsageHistoryAccount{ID: id, Provider: p.Provider.String(), Label: displaytext.SingleLine(label)})
	}
	if account != "" && !known[account] {
		writeError(w, errorInvalidRequest)
		return
	}

	now := time.Now().In(zone)
	local, _ := g.fleet.Watch()
	cutoff := local.Settings.UsageHistoryCutoff(now)
	at := now
	if q.Has("at") {
		stamp, err := time.Parse(time.RFC3339, q.Get("at"))
		if err != nil || stamp.Year() < 2 || stamp.Year() > 9998 {
			writeError(w, errorInvalidRequest)
			return
		}
		at = stamp.In(zone)
	}
	page := usageWindow(at, days)
	records, incomplete, err := usagehistory.Read(r.Context(), g.stateDir, profiles, cutoff, page.From, page.Until)
	current, _ := g.fleet.Watch()
	if err != nil || !current.Settings.UsageHistoryCutoff(now).Equal(cutoff) || !slices.Equal(profiles, g.sessions.Profiles()) {
		writeError(w, apiError{api.Error{Code: "UsageHistoryUnavailable", Message: "could not read local usage history."}, http.StatusServiceUnavailable})
		return
	}
	page.PriceOverrides, err = usagehistory.ReadPrices(g.stateDir)
	if err != nil {
		writeError(w, usagePricesUnavailable)
		return
	}
	summarizeUsageHistory(&page, records, provider, account)
	if cutoff.After(page.From) {
		start := cutoff.In(zone)
		if start.After(page.Until) {
			start = page.Until
		}
		page.RetainedFrom = &start
	}
	page.Accounts = accounts
	for _, a := range accounts {
		if (account == "" || a.ID == account) && (provider == "" || a.Provider == provider) && slices.Contains(incomplete, a.ID) {
			page.Incomplete = append(page.Incomplete, a.ID)
		}
	}
	writeJSONWithin(w, http.StatusOK, page, api.ReviewResponseLimit, &errorInternal)
}

type historyBucket struct {
	totals  api.UsageHistoryTotals
	threads map[[3]string]struct{}
}

func (b *historyBucket) add(r usagehistory.Record) {
	t := &b.totals
	t.Records++
	if r.Reported {
		t.Reported++
	}
	t.Input += r.Input
	t.Output += r.Output
	t.CacheRead += r.CacheRead
	t.CacheWrite += r.CacheWrite
	t.Reasoning += r.Reasoning
	t.Tokens += r.Input + r.Output + r.CacheRead + r.CacheWrite
	if r.CostUSD == nil {
		t.Unpriced++
	} else {
		if t.CostUSD == nil {
			t.CostUSD = new(float64)
		}
		*t.CostUSD += *r.CostUSD
		t.PremiumUSD += r.PremiumUSD
	}
	if r.Thread != "" {
		if b.threads == nil {
			b.threads = make(map[[3]string]struct{})
		}
		b.threads[[3]string{r.Provider, r.Account, r.Thread}] = struct{}{}
		t.Sessions = len(b.threads)
	}
}

// usageDayStart returns the first instant of a calendar date in the viewer's
// zone. Some clocks skip midnight or show it twice.
func usageDayStart(date time.Time, zone *time.Location) time.Time {
	for at := date.Add(-24 * time.Hour).In(zone); ; {
		_, offset := at.Zone()
		midnight := date.Add(-time.Duration(offset) * time.Second).In(zone)
		_, next := at.ZoneBounds()
		if midnight.Before(at) {
			return at
		}
		if next.IsZero() || midnight.Before(next) {
			return midnight
		}
		at = next
	}
}

// Stable's 24 hourly buckets start at the same minute as the upper bound.
// Longer windows use local calendar days, including DST changes.
func usageWindow(now time.Time, days int) api.UsageHistory {
	y, m, d := now.Date()
	endDate := time.Date(y, m, d+1, 0, 0, 0, 0, time.UTC)
	firstDate := endDate.AddDate(0, 0, -days)
	from, until := usageDayStart(firstDate, now.Location()), usageDayStart(endDate, now.Location())
	count := days
	if days == 1 {
		until = now.Truncate(time.Minute)
		from = until.Add(-24 * time.Hour)
		count = 24
	}
	page := api.UsageHistory{Days: days, From: from, Until: until, TimeZone: now.Location().String(), Incomplete: []string{}, Models: []api.UsageHistoryRow{}, Periods: make([]api.UsageHistoryRow, count)}
	for i := 0; i < count; i++ {
		var label string
		if days == 1 {
			label = from.Add(time.Duration(i) * time.Hour).Format("2006-01-02 15:04 -07:00")
		} else {
			label = firstDate.AddDate(0, 0, i).Format(time.DateOnly)
		}
		page.Periods[count-1-i].Label = label
	}
	return page
}

func summarizeUsageHistory(page *api.UsageHistory, records []usagehistory.Record, provider, account string) {
	var all historyBucket
	models := map[[2]string]*historyBucket{}
	periods := make([]historyBucket, len(page.Periods))
	dayIndex := map[string]int{}
	for i, period := range page.Periods {
		dayIndex[period.Label] = i
	}
	for _, r := range records {
		if r.At.Before(page.From) || !r.At.Before(page.Until) || provider != "" && provider != r.Provider || account != "" && account != r.Account {
			continue
		}
		if rate, ok := page.PriceOverrides[strings.TrimSpace(r.Model)]; ok {
			usagehistory.ApplyPrice(&r, rate)
		}
		at := r.At.In(page.From.Location())
		i := dayIndex[at.Format(time.DateOnly)]
		if page.Days == 1 {
			i = len(periods) - 1 - int(at.Sub(page.From)/time.Hour)
		}
		periods[i].add(r)
		all.add(r)
		key := [2]string{r.Provider, r.Model}
		if models[key] == nil {
			models[key] = &historyBucket{}
		}
		models[key].add(r)
	}
	page.Totals = all.totals
	for i := range periods {
		page.Periods[i].Totals = periods[i].totals
	}
	for key, b := range models {
		page.Models = append(page.Models, api.UsageHistoryRow{Provider: key[0], Label: displaytext.SingleLine(key[1]), Totals: b.totals})
	}
	slices.SortFunc(page.Models, func(a, b api.UsageHistoryRow) int {
		return cmp.Or(cmp.Compare(b.Totals.Tokens, a.Totals.Tokens), strings.Compare(a.Provider, b.Provider), strings.Compare(a.Label, b.Label))
	})
}

var usagePricesUnavailable = apiError{api.Error{Code: "UsagePricesUnavailable", Message: "could not read or save this machine's usage-prices.json."}, http.StatusServiceUnavailable}

func (g *Gateway) setUsagePrice(w http.ResponseWriter, r *http.Request) {
	// An omitted price is an incomplete edit. Only an explicit null clears it.
	input, ok := decodeJSON[struct {
		Model string          `json:"model"`
		Price json.RawMessage `json:"price"`
	}](w, r)
	if !ok {
		return
	}
	change := api.UsagePriceChange{Model: strings.TrimSpace(input.Model)}
	if change.Model == "" || strings.ContainsFunc(change.Model, displaytext.IsControl) ||
		len(input.Price) == 0 || strictjson.Decode(input.Price, &change.Price) != nil ||
		change.Price != nil && !usagehistory.ValidPrice(*change.Price) {
		writeError(w, errorInvalidRequest)
		return
	}
	if err := usagehistory.SetPrice(r.Context(), g.stateDir, change); err != nil {
		writeError(w, usagePricesUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, change, nil)
}
