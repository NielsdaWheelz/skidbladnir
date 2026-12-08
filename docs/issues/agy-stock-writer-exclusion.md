# two stock agy acp processes accept input on one exact conversation

owner waiver for this pr applies to proving stock-wide exclusion and reopening the affected stock rows. keep their unproved reopen actions unavailable. the issue remains open until the positive stock journey passes. [waiver](../agy-session-parity.md#waivers-for-this-pr)

session parity requires the second open to attach to the existing writer or refuse before it creates a second writer. skid can serialize its own launch requests. an independent stock process bypasses that claim. a uniquely identified stock conversation can therefore have a known address and unproved write authority. [parity contract](../agy-session-parity.md)

on macbook, both stock builds below admitted a second acp process to the original session id while its original process stayed live. each process then accepted its own prompt on that id, emitted updates bearing that id and returned `end_turn`. prompts ran serially while both processes stayed live. both processes exited normally. fixture app data was removed and owner settings were unchanged.

| agy build | stock sha256 | fixture native thread |
| --- | --- | --- |
| 1.5.25 | `da2e790b0ee453a3ad5f2325afacc88d9fc1ff3136e377113ab2edaf15c3edb5` | `f31cae76-799d-4a8d-ab47-bcf8e4c56b6a` |
| 1.5.26 | `93b6fadddee610cb6f2f2831e561b4f0b5b4c3994776113f53dcb7b963c338a0` | `90fcf77b-5cf9-49b6-bb81-d0c5e66bf7fc` |

to reproduce, initialize and authenticate two isolated stock acp clients with one disposable app-data path, personal oauth and paid credits off. create a new conversation in a and prompt once. keep a alive. resume its exact id in b, then send distinct harmless prompts from b and a. the exclusion assertion expects one writable owner. both builds failed it.

a second 1.5.25 run on `dcfd63ae-ed0f-4fe5-af20-faa2679bd558` kept the hub opt-in unset. only the two acp pids and one other process, attributed to the harness by the runner, held files in the fixture store. the author did not observe the second peer’s prompt in its own live stream. after both acp processes exited, a third stock process loaded the same id and recovered all three test prompts. the last prompt left the maximum native step index unchanged. the shared archive still exposed all three prompts after restart. provider-side arbitration and backend topology remain unverified.

both interactive cross-mode attempts remain unqualified. native-first reached the sign-in screen in the isolated test. the acp-first harness failed during cleanup and left scratch, which was subsequently checked for live holders and removed. opt-in shared-server mode, overlapping in-flight turns, durable readback on 1.5.26 and other fleet hosts were outside the verified runs. google describes duplicate native opens as a nonblocking advisory. its opt-in server can keep shared terminal sessions alive, but default stock clients still run independently. a skid-only lock or presence scan cannot cover a later stock open. a fork creates a different thread and loses exact resume parity. [stock cli changelog](https://antigravity.google/docs/changelog/?tab=cli) · [stock fork behavior](https://antigravity.google/docs/fork/)

receipts in `~/.local/state/dev-server/evidence/agy-parity-catalog.22lvuReH`:

- `stock-race-1.5.25.json` · `c19d4eff2f418cec305066498a07613659173b5dc3658c105d36b8cb7ce385be`
- `stock-race-1.5.26.json` · `1ac300284876fa7aa459063b01ed38b4a439680085640a92908578e3fd3f3d72`
- `stock-durable-race-1.5.25.json` · `6aa2a3a5bce913ea6e067d78621019633c47bba1c68bd071b09358d0e6091d0c`
- `cross-mode-1.5.25-native-first-exact-environment.json` · `05dd367ef7cd0f214559666af10c36bfed68feed268d5612398cb3553ecfa83b`
- `cross-mode-1.5.25-acp-first.json` · `b7c710543d8e8aec28581bfe2e706b17d4bfde8ff41e36499065c88505936e55`
- `cleanup.json` · `d0e7cf51b1e4fddc9aa5621347113729acd4c65c3c2eaa12d468bbdc603199c7`

resolve after a supported stock primitive admits at most one writable process per exact native thread, including independent stock clients outside skid. qualify both native-first and skid-first races, prove exact attach to the winner or refusal before a second write, close the winner, and reopen the same thread. until then, hold the parity cut. keep a uniquely mapped row's identity distinct from its write eligibility.
