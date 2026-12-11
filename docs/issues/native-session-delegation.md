# a native claude session cannot delegate

on desktop with v0.41.3, a native claude session marked `inferred from terminal · recovery blocked` ran `skid start … --interface managed --profile work --delegate`. the cli returned `ParentUnavailable` with `dispatch: not_sent`, with and without first input. trying `--parent-ref` with either `session.ref` or `session.closeRef` from `skid info --json` returned `invalid_input`. the observations did not identify which parent or live-target check refused.

the failed delegation leaves supervised workers started with ordinary `skid start` without the parent link. resolve when the native session can delegate using its exact current identity or receives an error that names the missing precondition. verify that the documented `skid info --json` field can be passed as `--parent-ref`.
