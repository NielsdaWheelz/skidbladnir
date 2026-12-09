-------------------------- MODULE ManagedInputOrigin ---------------------------
EXTENDS TLC

CONSTANT CutCustody
Sources == {"desktop composer", "phone composer", "live peer", "schedule", "computer"}
OwnerSources == {"desktop composer", "phone composer"}
Stages == {"empty", "reserved", "queued", "accepted", "steered"}
VARIABLES stage, first, frozen, row
vars == <<stage, first, frozen, row>>

Init == /\ stage = "empty"
        /\ first = "none"
        /\ frozen = "none"
        /\ row = "none"

Reserve == /\ stage = "empty"
           /\ stage' = "reserved"
           /\ first' \in Sources
           /\ frozen' = first'
           /\ UNCHANGED row

Retry == /\ stage # "empty"
         /\ frozen' \in IF CutCustody THEN Sources ELSE {frozen}
         /\ UNCHANGED <<stage, first, row>>

Queue == /\ stage = "reserved"
         /\ stage' = "queued"
         /\ UNCHANGED <<first, frozen, row>>

Bind == /\ stage \in {"reserved", "queued"}
        /\ stage' \in IF stage = "queued" THEN {"accepted"} ELSE {"accepted", "steered"}
        /\ row' = frozen
        /\ UNCHANGED <<first, frozen>>

Observe == /\ stage \in {"accepted", "steered"}
           /\ UNCHANGED vars

Next == Reserve \/ Retry \/ Queue \/ Bind \/ Observe
Spec == Init /\ [][Next]_vars

TypeOK == /\ stage \in Stages
          /\ {first, frozen, row} \subseteq Sources \cup {"none"}
Binding == /\ frozen = first
           /\ row = IF stage \in {"accepted", "steered"} THEN first ELSE "none"
OwnerNeedsGesture == row \in OwnerSources => first \in OwnerSources
=============================================================================
