package usagehistory

import (
	_ "embed"
	"encoding/json"
	"math"
	"strings"
)

// First-party text prices in USD per million tokens. See NOTICE for the
// pinned offline catalogue. No credentials or billing service participate.
//
//go:embed rates.json
var catalog []byte

type channelRate struct {
	channelOverride
	Overrides []struct {
		When struct{ Context struct{ GT int64 } }
		channelOverride
	}
}

type channelOverride struct {
	Price float64
	Cache struct {
		Read  *float64
		Write map[string]float64
	}
}

type modelRates struct {
	Text        struct{ Input, Output channelRate }
	Multipliers []struct {
		When struct {
			Tier struct{ Equals string } `json:"service_tier"`
			Date struct{ LT, GTE string }
		}
		Factor struct{ Text float64 }
	}
}

var rates = func() map[string]modelRates {
	var m map[string]modelRates
	if err := json.Unmarshal(catalog, &m); err != nil {
		panic(err)
	}
	return m
}()

func (ch channelRate) at(prompt int64) channelOverride {
	rate := channelOverride{ch.Price, ch.Cache}
	var threshold int64
	for _, t := range ch.Overrides {
		if t.When.Context.GT > threshold && prompt > t.When.Context.GT {
			threshold, rate = t.When.Context.GT, t.channelOverride
		}
	}
	return rate
}

func price(r *event) {
	name, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(r.Model)), "[")
	m, ok := rates[name]
	if !ok {
		return
	}
	prompt := r.Input + r.CacheRead + r.CacheWrite
	input := m.Text.Input.at(prompt)
	read, write := input.Price, input.Price
	if input.Cache.Read != nil {
		read = *input.Cache.Read
	}
	if v, ok := input.Cache.Write["5m"]; ok {
		write = v
	} else if v, ok := input.Cache.Write["30m"]; ok {
		write = v
	}
	long := write
	if v, ok := input.Cache.Write["1h"]; ok {
		long = v
	}
	hour := min(r.HourWrite, r.CacheWrite)
	standard := (float64(r.Input)*input.Price + float64(r.CacheRead)*read +
		float64(r.CacheWrite-hour)*write + float64(hour)*long + float64(r.Output)*m.Text.Output.at(prompt).Price) / 1e6
	multiple := 1.0
	date := r.At.UTC().Format("2006-01-02")
	for _, speed := range m.Multipliers {
		w := speed.When
		if w.Tier.Equals == r.Speed && (w.Date.LT == "" || date < w.Date.LT) && (w.Date.GTE == "" || date >= w.Date.GTE) {
			multiple = speed.Factor.Text
		}
	}
	total := standard * multiple
	if r.CostUSD == nil {
		r.CostUSD = &total
	}
	if total > 0 {
		r.PremiumUSD = math.Max(0, *r.CostUSD*(1-1/multiple))
	}
}
