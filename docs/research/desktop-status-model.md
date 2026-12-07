# desktop status model

bounded companion to the [implementation spec](../desktop-status-bar.md). the two requests reuse one subject so a subject match alone cannot identify a receipt. `here` means the originating view still owns an unanswered question. `leave` includes navigation and loss of skid focus. `fits` is complete question legibility and `room` is raw attachment capacity. a reply can be delivered again after a newer attempt starts. an unknown receipt can add an unresolved issue even when only a newer attempt can publish a foreground result. verify models a later authoritative observation of the exact attempt’s target.

save the blocks as `DesktopStatus.tla` and `DesktopStatus.cfg` in an empty directory. run `java -jar tla2tools.jar -workers 1 DesktopStatus.tla`. tlc 2.19 (tools v1.7.4) checked 2,544 distinct reachable states, seven invariants and three transition properties. shrinking an attached shell restores browser input immediately. growing does not reattach. set `Pin` or `Match` to false separately to reproduce hidden consent and stale-receipt counterexamples. the model checks safety within these bounds. it abstracts host results to receipt identity, terminal layout to fit, and the issue list to one outage. see the live acceptance cases for rendering, timing and partial outcomes.


```tla
---------------------------- MODULE DesktopStatus ----------------------------
EXTENDS Naturals
CONSTANTS Pin, Match
VARIABLE s
Ask(q) == q \in {"one?", "all?"}
Sent(q) == q \in {"send one", "send all"}
Row == CASE s.owner # "skid" -> s.owner
         [] Ask(s.phase) /\ ~s.fits -> "resize"
         [] Ask(s.phase) /\ (Pin \/ ~s.cover) -> s.phase
         [] Ask(s.phase) -> "outage"
         [] s.phase # "idle" -> "pending"
         [] s.result # 0 -> "result"
         [] s.down -> "outage"
         [] s.unresolved # {} -> "close issue"
         [] OTHER -> "quiet"

Init == s = [phase |-> "idle", id |-> 0, result |-> 0, reply |-> 0,
             owner |-> "skid", room |-> TRUE, fits |-> TRUE, here |-> TRUE, down |-> FALSE, cover |-> FALSE,
             blind |-> FALSE, wider |-> FALSE, sent |-> {}, unresolved |-> {}, verified |-> {}]

Start == /\ s.owner = "skid" /\ s.phase = "idle" /\ s.id < 2
         /\ s' = [s EXCEPT !.id = @ + 1, !.phase = "one?", !.here = TRUE, !.cover = FALSE,
                           !.result = 0, !.reply = 0, !.wider = FALSE]
Health == s' = [s EXCEPT !.down = ~@, !.cover = ~s.down /\ Ask(s.phase)]
Resize == s' = [s EXCEPT !.fits = ~@]
Window == s' = [s EXCEPT !.room = ~@,
                        !.owner = IF s.room /\ s.owner = "shell" THEN "skid" ELSE @]
Attach == /\ s.owner = "skid" /\ s.room /\ s.phase = "idle"
          /\ s' = [s EXCEPT !.owner = "shell"]
Escape == /\ s.owner = "shell" /\ s' = [s EXCEPT !.owner = "skid"]
Leave == /\ s.owner = "skid"
         /\ s' = [s EXCEPT !.phase = IF Ask(@) THEN "idle" ELSE @,
                    !.here = FALSE, !.cover = FALSE]
Cancel == /\ s.owner = "skid" /\ Ask(s.phase)
          /\ s' = [s EXCEPT !.phase = "idle", !.cover = FALSE]
Key(k) == /\ s.owner = "skid" /\ s.fits
          /\ \/ /\ s.phase = "one?" /\ k = "y"
                /\ s' = [s EXCEPT !.phase = "check", !.blind = @ \/ Row # "one?"]
             \/ /\ s.phase = "all?" /\ k = "enter"
                /\ s' = [s EXCEPT !.phase = "send all", !.sent = @ \cup {s.id},
                                  !.wider = Row = "all?", !.blind = @ \/ Row # "all?"]
Inspect == /\ s.phase = "check"
           /\ \/ s' = [s EXCEPT !.phase = IF s.here THEN "all?" ELSE "idle", !.cover = FALSE]
              \/ s' = [s EXCEPT !.phase = "send one", !.sent = @ \cup {s.id}]
              \/ s' = [s EXCEPT !.phase = "idle", !.result = s.id, !.reply = s.id]
Receive(i, unknown) ==
    /\ i \in s.sent
    /\ LET publish == Sent(s.phase) /\ (~Match \/ i = s.id)
           unresolved == IF unknown /\ i \notin s.verified THEN s.unresolved \cup {i}
                         ELSE s.unresolved
       IN s' = [s EXCEPT !.phase = IF publish THEN "idle" ELSE @,
                 !.result = IF publish THEN s.id ELSE @, !.reply = IF publish THEN i ELSE @,
                 !.unresolved = unresolved]
Verify(i) == /\ i \in s.unresolved
             /\ s' = [s EXCEPT !.verified = @ \cup {i}, !.unresolved = @ \ {i}]
Command == /\ s.owner = "skid" /\ s.phase = "idle" /\ s.result # 0
           /\ s' = [s EXCEPT !.result = 0, !.reply = 0]
Next == Start \/ Health \/ Resize \/ Window \/ Attach \/ Escape \/ Leave \/ Cancel \/ Key("y") \/ Key("enter")
        \/ Inspect \/ (\E i \in s.sent: Receive(i, TRUE) \/ Receive(i, FALSE) \/ Verify(i)) \/ Command
Spec == Init /\ [][Next]_s

VisibleConsent == ~s.blind
WiderConsent == s.phase # "send all" \/ s.wider
ReceiptMatches == s.result = s.reply
CurrentHealth == (s.owner = "skid" /\ s.phase = "idle" /\ s.result = 0 /\ s.down) => Row = "outage"
NoSmallShell == s.owner = "shell" => s.room
QuestionOwned == Ask(s.phase) => (s.here /\ s.owner = "skid")
ImmediateReturn == [][(s.owner = "shell" /\ ~s'.room) => s'.owner = "skid"]_s
ExplicitReattach == [][(~s.room /\ s'.room) => s'.owner = s.owner]_s
CurrentCloseIssue == (s.owner = "skid" /\ s.phase = "idle" /\ s.result = 0 /\ ~s.down
                      /\ s.unresolved # {}) => Row = "close issue"
KeepUnresolved == [][(s.unresolved \ s'.verified) \subseteq s'.unresolved]_s
=============================================================================
```

```text
SPECIFICATION Spec
CONSTANT Pin = TRUE
CONSTANT Match = TRUE
INVARIANTS VisibleConsent WiderConsent ReceiptMatches CurrentHealth NoSmallShell QuestionOwned CurrentCloseIssue
PROPERTIES ImmediateReturn ExplicitReattach KeepUnresolved
```
