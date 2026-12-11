# over-limit native approvals cannot be answered

an approval carries the canonical command once and wraps it in the focused card. the 256 kib request limit and 4 kib option-label limit still bound what can open. for example, a claude bash request with `command = "printf " + "x" * 262144` already exceeds the request limit before encoding other fields. a nonempty acp option name containing 4,097 ascii characters exceeds the label limit. neither can be shown in full by the current wire.

the adapters refuse over-limit requests instead of sending an unshown approval or shortening its scope. the earlier 65,543-byte claude command and 1,025-byte antigravity label now survive the native adapter round trip, with exactly one response each. see macbook `p2p4-native-envelope/check.log` (`ebeab949fc3134691ed736204119094db5918321a411064256ccbf3730582e8b`).

resolve by making the provider's full accepted range answerable and preserving exact authority text, or by amending the spec to explicitly permit refusing an oversized request. normal small approvals should retain the current response-time and page-size bounds.
