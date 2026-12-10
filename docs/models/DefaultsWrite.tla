--------------------------- MODULE DefaultsWrite ----------------------------
CONSTANT OtherWriter
VARIABLES live, payload, armed
vars == <<live, payload, armed>>

\* A machine defaults PUT replaces the record. Even an immediate read before
\* dispatch cannot rule out another writer between preparation and dispatch.
Init == /\ live = [suggest |-> FALSE, access |-> "old"]
        /\ payload = live /\ armed = FALSE
Prepare == /\ ~armed /\ armed' = TRUE
           /\ payload' = [live EXCEPT !.suggest = ~@]
           /\ UNCHANGED live
ChangeAccess == /\ OtherWriter /\ live.access = "old"
                /\ live' = [live EXCEPT !.access = "new"]
                /\ UNCHANGED <<payload, armed>>
Put == /\ armed /\ armed' = FALSE /\ live' = payload /\ UNCHANGED payload
Next == Prepare \/ ChangeAccess \/ Put
Spec == Init /\ [][Next]_vars
OneLineOnly == [][armed /\ ~armed' => live'.access = live.access]_vars
=============================================================================
