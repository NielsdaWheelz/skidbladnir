---------------------------- MODULE ReaderAsk ----------------------------
EXTENDS Naturals
(* Refines Bar at a mounted reader: Enter may open Ask instead of reaching
   the editor. Its held suffix has no second recipient. *)
CONSTANTS None, Weak
VARIABLE s
vars == <<s>>
Init == s = [reader |-> "a", origin |-> "a", open |-> FALSE, versions |-> 0,
             choice |-> FALSE, frame |-> None, pending |-> None, held |-> FALSE,
             latch |-> FALSE, spill |-> FALSE, effect |-> None]

Open(enter) ==
    /\ ~s.open /\ s.versions < 3 /\ s.pending = None /\ (~enter \/ ~s.latch)
    /\ s' = [s EXCEPT !.origin = s.reader, !.open = TRUE, !.versions = @+1,
                      !.choice = FALSE, !.held = enter,
                      !.latch = enter /\ Weak # "opener"]
Choose ==
    /\ s.open /\ s.versions < 3
    /\ s' = [s EXCEPT !.choice = ~@, !.versions = @+1, !.held = FALSE, !.latch = FALSE]
Frame(visible) ==
    /\ s.open
    /\ s' = [s EXCEPT !.frame = <<s.versions, s.choice, visible>>]
ReaderChange ==
    /\ s' = [s EXCEPT !.reader = IF s.reader = "a" THEN "b" ELSE "a",
                       !.open = s.open /\ Weak = "origin"]

ReadEnter ==
    /\ s.pending = None
    /\ s' = [s EXCEPT !.held = TRUE, !.latch = TRUE,
                       !.pending = IF s.open /\ ~s.latch THEN <<s.frame, s.held>> ELSE None,
                       !.spill = s.spill \/ (~s.open /\ s.held /\ ~s.latch)]
Release == s.held /\ s' = [s EXCEPT !.held = FALSE]
Quiet == s.latch /\ ~s.held /\ s' = [s EXCEPT !.latch = FALSE]
Cancel == s.open /\ s' = [s EXCEPT !.open = FALSE]

Matches(f) == IF f = None THEN FALSE ELSE f[1] = s.versions /\ f[2] = s.choice
Visible(f) == IF f = None THEN FALSE ELSE f[3]
Dispatch ==
    /\ s.pending # None
    /\ LET f == IF Weak = "late" THEN s.frame ELSE s.pending[1]
       IN IF s.open /\ Matches(f) /\ (Visible(f) \/ Weak = "evidence")
          THEN s' = [s EXCEPT !.open = FALSE, !.pending = None,
                              !.effect = [held |-> s.pending[2],
                                          bound |-> s.reader = s.origin,
                                          seen |-> Matches(s.pending[1]) /\ Visible(s.pending[1])]]
          ELSE s' = [s EXCEPT !.pending = None]

Next == \/ \E k \in BOOLEAN: Open(k) \/ Frame(k)
        \/ Choose \/ ReaderChange \/ ReadEnter \/ Release \/ Quiet \/ Cancel \/ Dispatch
Spec == Init /\ [][Next]_vars

ExactReader == s.effect # None => s.effect.bound
PaintedEvidence == s.effect # None => s.effect.seen
NoHeldEffect == s.effect # None => ~s.effect.held
NoReaderSpill == ~s.spill
NeverPerformed == s.effect = None
=============================================================================
