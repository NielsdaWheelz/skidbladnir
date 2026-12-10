------------------------- MODULE DesktopCancel -------------------------
EXTENDS Naturals

CONSTANTS Limit, Lease, IgnoreScope, ClearBeforeSave
VARIABLES clock, arm, departure, draft, waiting, saved, cleared

vars == <<clock, arm, departure, draft, waiting, saved, cleared>>
Surfaces == {"browser", "reader"}
Words == {"first", "second"}
Empty == "none"
NoArm == [scope |-> Empty, at |-> 0]
NoDeparture == [scope |-> Empty, armed |-> NoArm, at |-> 0]

Init ==
    /\ clock = 0
    /\ arm = NoArm
    /\ departure = NoDeparture
    /\ draft = "first"
    /\ waiting = Empty
    /\ saved = Empty
    /\ cleared = Empty

Press(s) ==
    /\ s = "browser" \/ draft = Empty
    /\ IF arm.scope # Empty /\ (IgnoreScope \/ arm.scope = s) /\ clock - arm.at < Lease
       THEN /\ departure' = [scope |-> s, armed |-> arm, at |-> clock]
            /\ arm' = NoArm
       ELSE /\ departure' = NoDeparture
            /\ arm' = [scope |-> s, at |-> clock]
    /\ UNCHANGED <<clock, draft, waiting, saved, cleared>>

Type(w) ==
    /\ draft' = w
    /\ arm' = NoArm
    /\ UNCHANGED <<clock, departure, waiting, saved, cleared>>

RequestStash ==
    /\ draft # Empty
    /\ waiting' = draft
    /\ arm' = NoArm
    /\ IF ClearBeforeSave
       THEN /\ draft' = Empty
            /\ cleared' = draft
       ELSE UNCHANGED <<draft, cleared>>
    /\ UNCHANGED <<clock, departure, saved>>

Settle(accepted) ==
    /\ waiting # Empty
    /\ waiting' = Empty
    /\ IF accepted /\ waiting = draft
       THEN /\ saved' = draft
            /\ cleared' = draft
            /\ draft' = Empty
       ELSE UNCHANGED <<draft, saved, cleared>>
    /\ UNCHANGED <<clock, arm, departure>>

Next ==
    \/ \E s \in Surfaces: Press(s)
    \/ \E w \in Words: Type(w)
    \/ RequestStash
    \/ \E accepted \in BOOLEAN: Settle(accepted)
    \/ /\ clock < Limit
       /\ clock' = clock + 1
       /\ UNCHANGED <<arm, departure, draft, waiting, saved, cleared>>
    \/ /\ arm # NoArm
       /\ arm' = NoArm
       /\ UNCHANGED <<clock, departure, draft, waiting, saved, cleared>>

Spec == Init /\ [][Next]_vars

SameSurfaceAndWithinLease ==
    departure.scope = Empty \/
        (departure.armed.scope = departure.scope /\ departure.at - departure.armed.at < Lease)

ClearHasDurableCopy == cleared = Empty \/ cleared = saved
=============================================================================
