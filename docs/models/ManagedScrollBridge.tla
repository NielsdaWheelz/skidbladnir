-------------------------- MODULE ManagedScrollBridge --------------------------
EXTENDS Integers
CONSTANT Weak
VARIABLES tip, source, pin, scan, phase, proof, row, debt
vars == <<tip,source,pin,scan,phase,proof,row,debt>>

\* The held window ends at 5. Its first missing row is 6. The last
\* accepted snapshot starts at [tip-1,tip]. Page ordinals stand for
\* validated cursor edges; refusal and expiry are separate actions.
Anchor == 5
Init == /\ tip = 8 /\ source = 0 /\ pin = 0 /\ scan = 0
        /\ phase = "idle" /\ proof = "none" /\ row = Anchor /\ debt = 0

Start == \E n \in 1..2, evidence \in {"exact","changed bytes","unplaced","absent"} :
           /\ phase = "idle" /\ phase' = "scanning"
           /\ source' = tip /\ pin' = tip /\ scan' = tip
           /\ proof' = evidence /\ debt' = n /\ UNCHANGED <<tip,row>>

Append == /\ tip < 12 /\ tip' = tip+1
          /\ UNCHANGED <<source,pin,scan,phase,proof,row,debt>>

Read == /\ phase = "scanning"
        /\ LET current == IF Weak = "chase" /\ tip # pin THEN tip ELSE scan
               contains == Anchor \in (current-1)..current /\ proof # "absent"
               accepted == contains /\ Weak # "miss" /\ (proof = "exact" \/ Weak = proof)
           IN /\ pin' = IF Weak = "chase" THEN tip ELSE pin
              /\ CASE accepted ->
                       /\ phase' = "joined" /\ row' = Anchor+debt /\ scan' = current
                   [] current > Anchor+1 /\ Weak = "skip" ->
                       /\ phase' = "joined" /\ row' = current /\ scan' = current
                   [] contains \/ current <= 2 ->
                       /\ phase' = "unavailable" /\ row' = row /\ scan' = current
                   [] OTHER ->
                       /\ phase' = "scanning" /\ row' = IF Weak = "paint" THEN current ELSE row
                       /\ scan' = current-2
        /\ UNCHANGED <<tip,source,proof,debt>>

Stop == /\ phase = "scanning" /\ phase' \in {"expired","cancelled"}
        /\ UNCHANGED <<tip,source,pin,scan,proof,row,debt>>
Next == Start \/ Append \/ Read \/ Stop
Spec == Init /\ [][Next]_vars /\ WF_vars(Read \/ Stop)
Pinned == pin = source
ExactJoin == phase = "joined" => proof = "exact" /\ Anchor \in (scan-1)..scan /\ row = Anchor+debt
FindsWitness == phase = "unavailable" => proof # "exact"
Hold == phase # "joined" => row = Anchor
Settles == (phase = "scanning") ~> (phase # "scanning")
=============================================================================
