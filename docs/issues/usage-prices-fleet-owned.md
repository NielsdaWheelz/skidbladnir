# usage prices are kept per machine

problem: each machine keeps its own custom prices in its state directory's
`usage-prices.json`, and applies them to its own records when its history is
read. the usage page's price fold writes the same price to every machine in
the spend filter, one request each, so a save can land on some machines and
fail on others. a model row reads `your price` when every counted machine
holds a price for it and `your price on 2 of 3` when only some do; the fold
shows `mixed` where the machines' values differ.

impact: one decision is stored as copies that drift. a machine left out of
the filter, a partial save or a later edit under a narrower filter leaves a
model priced differently per machine. the page carries `mixed`, a saving
line per machine, partial failure and retry only to manage that.

evidence: `PUT /v1/usage-history/price` (`setUsagePrice`,
`internal/gateway/usage_history.go`) writes the answering machine's file
through `usagehistory.SetPrice`. `spendLines`
(`internal/sessionui/usage_spend.go`) counts each counted machine's
`PriceOverrides` for the model's note. the owner ruled on 2026-12-09 that
prices stay per machine for the usage page.

resolved when the fleet owns one price table, one value per model, written
once and applied by every machine's history read, and the page drops
`mixed`, partial saves and retry.
