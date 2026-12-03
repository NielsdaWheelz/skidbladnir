# jarvis retains a submitted mcp callback address

jarvis stores the full `callbackUrl` argument of `agent.action` in its action record. a later reader of that record can recover the authorization code and state. the successful disposable exchange consumed the code. skid's receipt contained only the action outcome and its bound identities.

the ordinary jarvis rehearsal used jarvis `5755aee1`, skid `68707681`, a registered loopback client and the test account's `fixture.read` scope. after the native client listed the protected tool, the fixture reopened the jarvis action by id and compared its stored payload with the submitted callback in memory. `claude-thread-mcp-oauth/candidate-jarvis-1/public.json` records `jarvisActionStoreRetainsCallbackArgument: true` and `receiptContainsHandoff: false`. the evidence contains neither value.

resolve in the jarvis action and invocation storage paths. repeat the flow with a lost response, reopen the original action and recover the bound receipt without persisting the submitted callback address, code or state.
