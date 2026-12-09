------------------------------ MODULE HostRefresh ------------------------------
EXTENDS Naturals
CONSTANT Weak
VARIABLES authority, online, flight, snapshot, state
vars == <<authority,online,flight,snapshot,state>>

\* Constant revision throughout. The old and new authorities can both use it.
Init == /\ authority = 1 /\ online = FALSE /\ flight = 0
        /\ snapshot \in {0,1} /\ state = IF snapshot = 0 THEN "unseen" ELSE "current"

Start == /\ flight = 0
         /\ (state \in {"unseen","current"} \/ Weak # "waitForChange")
         /\ flight' = authority /\ UNCHANGED <<authority,online,snapshot,state>>
Replace == /\ authority = 1 /\ authority' = 2 /\ snapshot' = 0 /\ state' = "unseen"
           /\ UNCHANGED <<online,flight>>
Recover == /\ ~online /\ online' = TRUE /\ UNCHANGED <<authority,flight,snapshot,state>>
Land == /\ flight # 0 /\ flight' = 0
        /\ IF flight # authority /\ Weak # "oldAuthority"
             THEN UNCHANGED <<snapshot,state>>
             ELSE IF online THEN /\ snapshot' = flight /\ state' = "current"
                  ELSE /\ snapshot' = IF Weak = "erase" THEN 0 ELSE snapshot
                       /\ state' = IF snapshot' = 0 THEN "failed" ELSE "stale"
        /\ UNCHANGED <<authority,online>>
Next == Start \/ Replace \/ Recover \/ Land
Spec == Init /\ [][Next]_vars /\ WF_vars(Start) /\ WF_vars(Land)
Scoped == snapshot \in {0,authority}
Preservation == [][(Land /\ ~online /\ snapshot # 0) => snapshot' = snapshot]_vars
EventuallyCurrent == (online /\ state # "current") ~> (state = "current")
=============================================================================
