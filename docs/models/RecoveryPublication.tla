------------------------ MODULE RecoveryPublication ------------------------
EXTENDS Naturals
CONSTANT Atomic, LastBirth

VARIABLES phase, birth, proof, saved, seen, surface
vars == <<phase, birth, proof, saved, seen, surface>>

Init == /\ phase = "lost" /\ birth = 1 /\ proof = 0
        /\ saved = 1 /\ seen = 1 /\ surface = "none"

Begin == /\ phase = "lost" /\ birth < LastBirth
         /\ phase' = "starting" /\ birth' = birth + 1
         /\ UNCHANGED <<proof, saved, seen, surface>>

(* No inference from process existence or a terminal title. *)
Verify == /\ phase = "starting" /\ proof # birth
          /\ proof' = birth
          /\ UNCHANGED <<phase, birth, saved, seen, surface>>

(* A census may consume the sole notification while the instance is ineligible. *)
Observe == /\ proof = birth /\ seen # birth
           /\ seen' = birth
           /\ saved' = IF phase = "open" THEN birth ELSE saved
           /\ surface' = IF phase = "open" THEN "chat" ELSE surface
           /\ UNCHANGED <<phase, birth, proof>>

Publish == /\ phase = "starting" /\ proof = birth
           /\ phase' = "open"
           /\ saved' = IF Atomic THEN birth ELSE saved
           /\ surface' = IF Atomic THEN "chat" ELSE "terminal"
           /\ UNCHANGED <<birth, proof, seen>>

Lose == /\ phase = "open" /\ phase' = "lost" /\ surface' = "none"
        /\ UNCHANGED <<birth, proof, saved, seen>>

Next == Begin \/ Verify \/ Observe \/ Publish \/ Lose
Spec == Init /\ [][Next]_vars

ExactOpen == phase = "open" => saved = birth /\ proof = birth /\ surface = "chat"
ExactLoss == phase = "lost" => saved = birth /\ surface = "none"
NoConsumedGap == ~(phase = "open" /\ seen = birth /\ saved # birth)
=============================================================================
