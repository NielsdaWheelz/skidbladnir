# new shell disappears on the installed mac fixture

on the clean mac guest, `skid start NAME --terminal --machine-id MACHINE --cwd DIR` returned `creation=created` with `failure=InternalError`. the new pane was already absent from tmux and the gateway’s next inventory. `skid text --ref REF` refused the write. managed sessions remained available.

the signed v2 package reproduced this at `95b4a908`, `d36a70ab` and `06d95d9a`. the exact start, roster, process inventory and write are in `joined-mac-install/journey-06d95d9a/guest/process-loss.json` under `steps.publicRawTerminal`. on that build the separate gateway, worker and tmux recovery checks passed on both providers.

close after identifying what ended shell startup and verifying a public start, exact-reference write and readback on the stock mac installation. preserve the occupied shell across the predecessor and compatible upgrades.
