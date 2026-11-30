# retrieve work on the phone, and keep a working set

status: improvement proposal from the [workspace review](workspace-coherence.md).
the desktop browser has [search](../architecture.md#browser): `/` lists every
session whose name, group, machine, profile or directory holds the typed words.
what remains is the phone, and pins on either client.

problem: on the phone, locating a particular session still depends on navigating
groups and needs-input. neither client can keep a small intentional working set.

impact: many simultaneous sessions become a recognition and navigation burden on
the phone. activity-driven rearrangement can destroy the owner's spatial memory.

evidence: `Groups.kt` (`observedGroups`, `dashboardViews`, `dashboardItems`) and
`DashboardEntryState.kt`. the phone already uses stable item keys and an adaptive
lazy grid; it does not need a new card framework or a duplicate grouping
projection. the desktop's matcher is `buildTree` in
`internal/sessionui/navigation.go`.
