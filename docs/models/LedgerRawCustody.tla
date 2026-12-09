--------------------------- MODULE LedgerRawCustody ---------------------------
CONSTANTS CutReadCustody, CutProjection

Bodies == {"original", "changed"}
Live == [origin : {"live"}, body : Bodies, frame : {"live-a", "live-b"}]
Native == [origin : {"archive"}, body : Bodies, frame : {"native-a", "native-b"}]
Empty == [origin |-> "unavailable", body |-> "", frame |-> ""]
VARIABLES live, stored, selection, body
vars == <<live, stored, selection, body>>

Init == /\ live = Empty
        /\ stored = Empty
        /\ selection = Empty
        /\ body = ""

Observe == /\ live' \in Live
           /\ stored' = live'
           /\ UNCHANGED <<selection, body>>

Read ==
    \E record \in Native:
      /\ body' = record.body
      /\ stored' = IF live = Empty \/ CutReadCustody THEN record ELSE stored
      /\ selection' = IF CutProjection \/ stored'.body = body' THEN stored' ELSE Empty
      /\ UNCHANGED live

Next == Observe \/ Read
Spec == Init /\ [][Next]_vars

LiveSurvivesRead == live # Empty => stored = live
SelectionBound == selection # Empty => selection.body = body
=============================================================================
