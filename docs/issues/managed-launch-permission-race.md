# a first managed launch can report unconfirmed permission

on december 10, 2026, the first managed launch in two batches returned `state: refused` with `reason: launch_permission_unconfirmed`. an identical retry a few seconds later was admitted in each batch.

this leaves the first attempt apparently unavailable even though the same request can run moments later. resolve when the first attempt consistently uses the confirmed permission, or the refusal identifies the outstanding permission and when it changes.
