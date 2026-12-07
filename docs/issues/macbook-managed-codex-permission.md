# managed codex refuses the saved permission on macbook

on 2026-12-07, the macbook `N` form loaded the saved `Full access` setting for `codex-work2` in `~/Documents/code/skidbladnir`. the gateway returned `refused / saved_permission_unavailable` for launch `a107d4c9-ba16-41c8-802b-638979d47d7e`. no session was created. native codex and managed claude opened from the same client.

the worker checks the codex app-server version and the permission presets the provider offers. the receipt does not distinguish those checks. the macbook cli reported 0.174.0 during verification, while the worker checks for 0.171.0. [permission selection](../../managed/src/skid_managed/_codex_worker_controls.py)

resolved when the same enrolled profile can open a managed conversation with its saved permission and the running thread reports the expected permission, or the form identifies the specific incompatible setting before launch.
