# a held managed root can lack a closeable family observation

an unresolved predecessor can make current inventory omit `Family` for a managed root. if no live child identifies the root either, the bar refuses close without sending a leaf that the host cannot verify. the refusal persists while the historical hold persists. a native exact single close does not need family evidence.

`lifecycle/family_membership.go` includes predecessor holds in the current view. the verified group walk can independently find live descendants without that predecessor check. a missing `Family` cannot mean no family, and the desktop must not infer that fact or add a larger scope silently.

resolved when the host reports the same available verified family edges under the held root that its group walk could seal, or provides an owner operation that resolves the hold, and a live journey proves the bar can then ask and settle the exact managed close without guessing.
