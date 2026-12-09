----------------------------- MODULE ManagedHistory ----------------------------
EXTENDS Integers, TLC

CONSTANTS Turns, Records, Verbs, LegacyVerbs, CutFold, CutTravel, CutAdmission, CutClose
NoRow == "none"
Rows == Records \cup {NoRow}
Settled == {"done", "failed", "declined", "stopped", "unknown"}
Stages == Settled \cup {"running"}
Folds == 1..4

VARIABLES ledger, route, received, closed, depth, cursor, sent
vars == <<ledger, route, received, closed, depth, cursor, sent>>

Init == /\ ledger = <<>>
        /\ route = <<>>
        /\ received = {}
        /\ closed = {}
        /\ depth = 2
        /\ cursor = NoRow
        /\ sent = {}

HasRow(r) == r \in DOMAIN ledger
Visible(r) == HasRow(r) /\ (depth >= 3 \/ ledger[r].state \in {"running", "failed"} \/ r = cursor)

Observe ==
    \E e \in Records \ received, t \in Turns \ closed:
      /\ received' = received \cup {e}
      /\ \/ \E verb \in Verbs, public \in BOOLEAN, state \in {"running", "done"}:
              /\ ledger' = ledger @@ (e :> [turn |-> t, verb |-> verb, public |-> public, state |-> state])
              /\ route' = route @@ (e :> e)
              /\ UNCHANGED <<closed, depth, cursor, sent>>
        \/ \E r \in DOMAIN ledger:
              /\ ledger[r].turn = t /\ ledger[r].state = "running"
              /\ route' = route @@ (e :> r)
              /\ UNCHANGED <<ledger, closed, depth, cursor, sent>>
        \/ /\ route' = route @@ (e :> NoRow) \* a declared provider exclusion
           /\ UNCHANGED <<ledger, closed, depth, cursor, sent>>
        \/ /\ CutAdmission
           /\ UNCHANGED <<ledger, route, closed, depth, cursor, sent>>

Settle ==
    \E r \in DOMAIN ledger, state \in Settled:
        /\ ledger[r].state = "running"
        /\ ledger' = [ledger EXCEPT ![r].state = state]
        /\ UNCHANGED <<route, received, closed, depth, cursor, sent>>

Close ==
    \E t \in Turns \ closed:
        /\ closed' = closed \cup {t}
        /\ ledger' = [r \in DOMAIN ledger |->
            IF ~CutClose /\ ledger[r].turn = t /\ ledger[r].state = "running"
            THEN [ledger[r] EXCEPT !.state = "unknown"] ELSE ledger[r]]
        /\ UNCHANGED <<route, received, depth, cursor, sent>>

Move ==
    /\ \E r \in DOMAIN ledger: Visible(r) /\ cursor' = r
    /\ UNCHANGED <<ledger, route, received, closed, depth, sent>>

Fold ==
    /\ depth' \in Folds
    /\ cursor' = IF CutFold THEN NoRow ELSE cursor
    /\ UNCHANGED <<ledger, route, received, closed, sent>>

Travel ==
    /\ \E r \in DOMAIN ledger \ sent:
          /\ ledger[r].verb \in LegacyVerbs
          /\ CutTravel \/ ledger[r].public
          /\ ledger[r].state \in Settled
          /\ sent' = sent \cup {r}
    /\ UNCHANGED <<ledger, route, received, closed, depth, cursor>>

Next == Observe \/ Settle \/ Close \/ Move \/ Fold \/ Travel
Spec == Init /\ [][Next]_vars

Typed ==
    /\ DOMAIN ledger \subseteq Records
    /\ ledger \in [DOMAIN ledger -> [turn: Turns, verb: Verbs, public: BOOLEAN, state: Stages]]
    /\ route \in [DOMAIN route -> Rows]
    /\ DOMAIN route \subseteq Records
    /\ received \subseteq Records
    /\ depth \in Folds
    /\ cursor \in Rows
    /\ closed \subseteq Turns
    /\ sent \subseteq DOMAIN ledger

Total == /\ DOMAIN route = received
         /\ \A e \in DOMAIN route: route[e] = NoRow \/ HasRow(route[e])
         /\ \A r \in DOMAIN ledger: r \in DOMAIN route /\ route[r] = r
ClosedRows == \A r \in DOMAIN ledger: ledger[r].turn \in closed => ledger[r].state \in Settled
TravelSafe == \A r \in sent: ledger[r].public /\ ledger[r].verb \in LegacyVerbs /\ ledger[r].state \in Settled
CursorVisible == cursor = NoRow \/ Visible(cursor)
FoldKeepsCursor == [][depth' # depth => cursor' = cursor]_vars
=============================================================================
