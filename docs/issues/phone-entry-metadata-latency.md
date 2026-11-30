# phone notification entry waits for rich session metadata

problem: a notification click reads the machine's full inventory before entry
(`resolveNotificationOpen` in `SkidbladnirController.kt`) to obtain the
`TmuxSession` that supplies pane-scoped controls, agent, status and display
metadata (`TerminalControl.kt`). a captured lifetime cannot honestly replace those
facts.

impact: notification entry is the only entry path that waits for an inventory
read. card entry is direct, reconnect adopts the machine's latest observed
session, a created terminal attaches on the create response's session, and the
gateway checks the lifetime at attach.

the latest valid notification owns this read until the user changes screen or
edits a form, the phone stops, or the machine leaves. failure preserves the
current terminal or draft and uses the existing dashboard notice or toast.
a notification arriving during a confirmed usage reset reports that the reset
is in progress and leaves its result visible. there is no immediate progress
indicator while a notification read is pending.

the owner held the opening dialog separately (2026-11-29, commit
`65c33142bef5b25dbcafae88a16327f5f3702bd4`). first presentation on the
private emulator took 161 ms on first fleet entry and 1,874 ms on a warm entry
under contention. the latter exceeds the 400 ms interaction budget. a separate
cold process launch took 851 ms to the activity, with no measurement of the
dialog frame in that run. the correctness change ships independently.

decision: the owner deferred splitting the transport lifetime from the
display/control model (2026-10-20).

the [workspace review](workspace-coherence.md) recommends revisiting that decision;
recording the recommendation does not approve the change. start attachment from
the captured machine/session lifetime, keeping rich metadata optional until fresh
facts arrive. the gateway remains the lifetime admission owner. dependent pane and
provider controls stay unavailable until their facts are known; do not manufacture
a `TmuxSession` or reattribute old pane facts merely to remove the read.

ownership: split these responsibilities in the existing controller/attachment
model, with the same separation used by [foreground return](phone-terminal-continuity.md).
socket connectivity, attached lifetime and fresh control metadata are different
states. cost: that distinction becomes explicit in the presentation model. avoid a
parallel cache or observation transport. keep failure and return navigation useful,
and do not open the keyboard or replay input on reconnect. actual attachment can
resize the shared desktop terminal under `window-size latest`; it is not passive.

resolved when: an approved contract separates the transport lifetime from the
display/control model, this read goes without fabricating a session or
reattributing old pane facts, and cold notification clicks, pane or process
replacement, controls and return are verified on the real phone. phone work needs
current-turn approval. the [interaction redesign](phone-interaction-redesign.md)
is separate.
