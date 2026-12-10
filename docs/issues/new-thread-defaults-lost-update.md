# concurrent new-thread defaults edits can overwrite another field

the desktop edits one line but `PUT /v1/new-thread-defaults` replaces a whole machine or project record. its read revision describes effective defaults and the endpoint accepts no revision precondition. two windows, or a desktop and a phone, can therefore lose a committed edit even if neither touches the other's field. this is the acknowledged d23 boundary.

1. read the same machine preferences in two clients.
2. save permission in one client.
3. change prompt suggestions in the other and save its earlier record.
4. read back the machine preferences. the later request can restore the old permission.

the desktop emits one put and reads back after a successful response. it does not repeat an unconfirmed put. a preflight read would only narrow the race. claude compaction uses a separate revisioned endpoint and is not affected by this whole-record overwrite.

resolve with a revision-aware field update or compare-and-set for each persisted scope, migrated across all writers. repeat the interleaved rehearsal and prove both unrelated edits survive or the stale writer gets an explicit conflict. [bounded counterexample](../models/DefaultsWrite.tla)
