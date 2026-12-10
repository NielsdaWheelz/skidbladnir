# the `/usage` report and the usage page word one fact two ways

problem: the `/usage` conversation report (`ConversationUsageLines`,
`internal/sessionui/usage_report.go`) was moved unedited when the usage page
was rebuilt. both say `refill`, but the report prints every refill as a full
timestamp with seconds, offset and zone (`quotaLocalTime`) and an age on every
line, as `% left` sentences. the page prints a clock (`refillClock`), a
countdown and one age per account.

impact: one allowance reads differently in the conversation and on the page.
the report's lines are long and repeat the age.

evidence: `quotaLocalTime` and `ConversationUsageLines` in
`internal/sessionui/usage_report.go`; `refillClock` and `quotaGrid.name` in
`internal/sessionui/usage_quota.go`. the page's plan listed the report as out
of scope.

resolved when the report formats times and ages by the page's rules, or the
owner rules that the report's long form is intended.
