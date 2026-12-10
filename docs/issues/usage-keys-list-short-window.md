# the usage page's key list cannot scroll

problem: `?` on the usage page replaces the view with its key list, one key
a line under the title. when the list is taller than the body the page
marks `↓ n more`, but no key scrolls it: while the list shows, the page
binds only escape, `?`, left, right, `U` and `q`, and the list always starts
at its first line. `pgup` and `pgdown` belong to the view.

impact: in a short window the keys below the fold cannot be read without
enlarging the window. quota lists up to six keys and spend up to ten, under
the title and a blank line, so quota overflows a body under eight lines and
spend one under twelve; wrapped labels in a narrow body need more.

evidence: in `internal/sessionui/usage_page.go` (`usage_quota.go` at `3c0449d8`), `usageKeys`
gives the shown list no scroll key and `usageLines` draws the list from its
first line. source reading.

resolved when every key on the list can be read in the shortest window the
page opens in, by scrolling or by fitting.
