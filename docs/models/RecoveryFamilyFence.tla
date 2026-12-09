------------------------ MODULE RecoveryFamilyFence -------------------------
CONSTANT StableCustody

VARIABLES predecessor, participant, child, closed
vars == <<predecessor, participant, child, closed>>

Init == /\ predecessor = FALSE /\ participant = "none"
        /\ child = "none" /\ closed = FALSE

Prepare == /\ ~predecessor /\ participant = "none" /\ child = "none" /\ ~closed
           /\ participant' = "prepared"
           /\ UNCHANGED <<predecessor, child, closed>>

Replace == /\ ~predecessor /\ ~closed /\ predecessor' = TRUE
           /\ UNCHANGED <<participant, child, closed>>

Finish == /\ participant = "prepared"
          /\ participant' = "released" /\ child' = "linked"
          /\ UNCHANGED <<predecessor, closed>>

Abort == /\ participant = "prepared" /\ participant' = "released"
         /\ UNCHANGED <<predecessor, child, closed>>

ChildCloses == /\ child = "linked" /\ child' = "closed"
               /\ UNCHANGED <<predecessor, participant, closed>>

CloseAsLeaf == /\ ~closed
               /\ (~predecessor \/ StableCustody) =>
                     (participant # "prepared" /\ child # "linked")
               /\ closed' = TRUE
               /\ UNCHANGED <<predecessor, participant, child>>

Next == Prepare \/ Replace \/ Finish \/ Abort \/ ChildCloses \/ CloseAsLeaf
Spec == Init /\ [][Next]_vars

SafeLeafClose == closed => participant # "prepared" /\ child # "linked"
=============================================================================
