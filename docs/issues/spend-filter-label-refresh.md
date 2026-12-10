# an open spend filter can keep a previous account label

`internal/sessionui/usage_spend.go` renders the account filter from the selected account snapshot. `acceptSpend` accepts the refreshed account list without refreshing that snapshot. after a hub label change, a browser already filtered to that account can still show the old label. reselect the account or reopen the browser during the provider marks cutover.

resolved when a read that returns the selected machine and account id refreshes the displayed label, while the filter continues to query the same id.
