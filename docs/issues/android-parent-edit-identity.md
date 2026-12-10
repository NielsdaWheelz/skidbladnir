# android parent edits persist the hub advertisement

the android parent editor can retain an attempt for which the hub has no grant. on a paired handset, choose a new parent and submit. `ParentEditor.kt` commits the request to the fleet's entry in `parent-edits-v2` shared preferences before the first put.

`LifecycleParent.kt` reads the capabilities response into `LifecycleAuthority`. its serializer includes non-null `checkout` and nonempty `launchProfiles` in the saved and transmitted hub. before the go identity fix, checkout alone caused a 409 at grant admission, and an unknown `launchProfiles` field caused a 400 at decoding. after the fix, the gateway rejects either field with 400 `InvalidRequest`. the handset can still decode the saved attempt. reopening checks the original key, finds no receipt and retains it. with the same advertised authority, continuing resends the rejected request and the editor offers no dismissal as an old change.

resolution requires an android identity-only parent request and receipt, plus a hard-cut disposition for existing handset attempts. verify a handset with a saved refused attempt can open a fresh edit, complete the move and read back its parent. this case was traced in source. no installed handset was inspected.
