# app history writes can block the worker loop

owner is `AppHistory` in `managed/src/skid_managed/_app_history.py`. its sqlite connection uses the default five-second busy timeout. every synchronous write through that connection can stall the worker loop, including request triage, question-file custody, queued-work projection, and native-history updates. a stall delays socket replies and native input.

the p1 socket fixture opened a second connection, held `BEGIN IMMEDIATE`, and sent a native question answer. the temporary zero-timeout retry covered triage alone. reproducing the contention against other writes exercises the same connection policy.

resolved when a socket test holds the competing transaction while each affected write class is exercised, confirms the worker stays responsive within 400 ms, and verifies the exact writes after the lock clears.
