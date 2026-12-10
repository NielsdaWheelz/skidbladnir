# owner-home recovery test stops before it checks background sends

the managed python suite on macbook failed on both base `bba0b04e` and session-status candidate `24085de4`. `test_retained_worker_neither_replays_queue_nor_accepts_background_effects` reads `queue_paused` from the retained ledger immediately after observing `blocked/account_unverified` and gets a `KeyError`. the remaining assertions about queue replay and background input did not run. this failure alone gives no observed result for those two effects.

reproduce in `managed` with `uv run --frozen -- python -m unittest discover -s tests -p test_owner_home_restore_tmp.py`. the baseline and candidate logs are in macbook's `skid-session-status-python-baseline-bba0b04e/worker.log` and `skid-session-status-python-24085de4-r2/worker.log` evidence directories.

resolved when the retained-worker fixture reaches the paused-ledger check and proves no queue replay or automatic input. establish whether ledger migration or the test fixture owns the missing field before changing either.
