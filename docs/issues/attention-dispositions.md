# Separate attention, organization and execution effects

Product proposal from the [workspace review](workspace-coherence.md).

Needs input is a flat list ordered by sign: request, error, ready, interrupted.
The owner chose this order. Sections, shelving, pinning and snoozing remain
open decisions. The list mixes decisions and results, and broader lifecycle
verbs could make organizing the list change running work.

Ready is an attributable hub verdict. Requests, notices and ready each have a
typed cause. The sources are `internal/fleetview/fleetview.go`, phone
`ProductModel.kt`, `Groups.kt` and `NotificationOwner.kt`, and the hub's
`internal/notifier` and `internal/attention`. See the
needs-input contract.
