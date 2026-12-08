--------------------------- MODULE ManagedSelection ---------------------------
EXTENDS Integers, TLC

CONSTANTS CheckMutation, CheckDeadline
VARIABLES generation, mutating, phase, request, accepted, invalid

state == <<generation, mutating, phase, request, accepted, invalid>>

Init == /\ generation = 0
        /\ mutating = FALSE
        /\ phase = "idle"
        /\ request = 0
        /\ accepted = -1
        /\ invalid = FALSE

Start == /\ phase = "idle" /\ ~mutating
         /\ phase' = "waiting"
         /\ request' = generation
         /\ accepted' = -1
         /\ UNCHANGED <<generation, mutating, invalid>>

BeginMutation == /\ ~mutating /\ generation < 2
                 /\ generation' = generation + 1
                 /\ mutating' = TRUE
                 /\ UNCHANGED <<phase, request, accepted, invalid>>

Settle == /\ mutating
          /\ mutating' = FALSE
          /\ UNCHANGED <<generation, phase, request, accepted, invalid>>

Expire == /\ phase = "waiting"
          /\ phase' = "expired"
          /\ UNCHANGED <<generation, mutating, request, accepted, invalid>>

Reply == /\ phase # "idle"
         /\ phase' = "idle"
         /\ LET admitted == /\ ~mutating
                            /\ (~CheckDeadline \/ phase = "waiting")
                            /\ (~CheckMutation \/ request = generation)
            IN /\ accepted' = IF admitted THEN request ELSE -1
               /\ invalid' = invalid \/ (admitted /\ (phase = "expired" \/ request # generation))
         /\ UNCHANGED <<generation, mutating, request>>

Next == Start \/ BeginMutation \/ Settle \/ Expire \/ Reply
Spec == Init /\ [][Next]_state
Typed == /\ generation \in 0..2
         /\ mutating \in BOOLEAN
         /\ phase \in {"idle", "waiting", "expired"}
         /\ request \in 0..2
         /\ accepted \in (-1)..2
         /\ invalid \in BOOLEAN
NoLateOrCrossedResult == ~invalid
=============================================================================
