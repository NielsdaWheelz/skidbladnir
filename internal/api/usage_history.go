package api

import "time"

const UsageHistoryPath = "/v1/usage-history"
const UsagePricePath = UsageHistoryPath + "/price"

// Rates are USD per million tokens. Missing cache rates use the input rate.
type UsagePrice struct {
	Input      *float64 `json:"inputCostPerMillionTokens"`
	Output     *float64 `json:"outputCostPerMillionTokens"`
	CacheRead  *float64 `json:"cacheReadCostPerMillionTokens,omitempty"`
	CacheWrite *float64 `json:"cacheWriteCostPerMillionTokens,omitempty"`
}
type UsagePriceChange struct {
	Model string      `json:"model"`
	Price *UsagePrice `json:"price"`
}

// Input, output, cache read and cache write are disjoint. Reasoning is part
// of output. CostUSD is the priced subtotal, nil if no record has a price.
type UsageHistoryTotals struct {
	Input      int64    `json:"input"`
	Output     int64    `json:"output"`
	CacheRead  int64    `json:"cacheRead"`
	CacheWrite int64    `json:"cacheWrite"`
	Reasoning  int64    `json:"reasoning"`
	Tokens     int64    `json:"tokens"`
	Sessions   int      `json:"sessions"`
	Records    int      `json:"records"`
	Reported   int      `json:"reported"` // records with usable provider-reported cost
	Unpriced   int      `json:"unpriced"`
	CostUSD    *float64 `json:"costUsd"`
	PremiumUSD float64  `json:"premiumUsd"`
}

type UsageHistoryAccount struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Label    string `json:"label"`
}

type UsageHistoryRow struct {
	Label    string             `json:"label"`
	Provider string             `json:"provider,omitempty"`
	Totals   UsageHistoryTotals `json:"totals"`
}

type UsageHistory struct {
	PriceOverrides map[string]UsagePrice `json:"priceOverrides,omitempty"`
	Days           int                   `json:"days"`
	From           time.Time             `json:"from"`
	Until          time.Time             `json:"until"`                  // exclusive
	RetainedFrom   *time.Time            `json:"retainedFrom,omitempty"` // only when retention cuts into the requested window
	TimeZone       string                `json:"timeZone"`
	Accounts       []UsageHistoryAccount `json:"accounts"`
	Incomplete     []string              `json:"incomplete"`
	Totals         UsageHistoryTotals    `json:"totals"`
	Models         []UsageHistoryRow     `json:"models"`
	Periods        []UsageHistoryRow     `json:"periods"` // newest first, including empty buckets
}
