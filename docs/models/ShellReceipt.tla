---- MODULE ShellReceipt ----
EXTENDS FiniteSets, Naturals
CONSTANT Weak
VARIABLES phase, written, durable, pending, admitted, reads
vars == <<phase, written, durable, pending, admitted, reads>>

Init == /\ phase = "editing" /\ written = 0 /\ durable = 0
        /\ pending = {} /\ admitted = {} /\ reads = 0
Write == /\ phase = "editing" /\ phase' = "prepared" /\ written' = 1
         /\ UNCHANGED <<durable, pending, admitted, reads>>
Sync == /\ phase = "prepared" /\ durable = 0 /\ durable' = written
        /\ UNCHANGED <<phase, written, pending, admitted, reads>>
Dispatch == /\ phase = "prepared" /\ (durable = written \/ Weak = "sync")
            /\ phase' = "sent"
            /\ pending' = {IF Weak = "key" THEN 2 ELSE written}
            /\ UNCHANGED <<written, durable, admitted, reads>>
Crash == /\ phase \in {"prepared", "sent"} /\ phase' = "crashed"
         /\ written' = durable
         /\ UNCHANGED <<durable, pending, admitted, reads>>
Admit(op) == /\ op \in pending /\ pending' = pending \ {op}
             /\ admitted' = admitted \cup {op}
             /\ UNCHANGED <<phase, written, durable, reads>>
Restart == /\ phase = "crashed"
           /\ phase' = IF durable # 0 THEN "observe" ELSE "no receipt"
           /\ UNCHANGED <<written, durable, pending, admitted, reads>>
Observe == /\ phase = "observe" /\ reads < 2
           /\ phase' = IF durable \in admitted THEN "resolved" ELSE "observe"
           /\ reads' = reads + 1
           /\ UNCHANGED <<written, durable, pending, admitted>>
Resend == /\ ((Weak = "resend" /\ phase = "observe" /\ reads = 1) \/
              (Weak = "sync" /\ phase = "no receipt"))
          /\ admitted = {} /\ pending' = pending \cup {2} /\ pending' # pending
          /\ UNCHANGED <<phase, written, durable, admitted, reads>>
Next == Write \/ Sync \/ Dispatch \/ Crash \/ Restart \/ Observe \/ Resend
        \/ \E op \in {1,2} : Admit(op)
Spec == Init /\ [][Next]_vars

KeyBound == durable # 0 => pending \cup admitted \subseteq {durable}
Custody == phase # "sent" /\ pending \cup admitted # {} => durable # 0
Once == Cardinality(admitted) <= 1
Safe == KeyBound /\ Custody /\ Once
RecoveryWitness == ~(phase = "resolved" /\ reads = 2)
LostReceiptWitness == Cardinality(admitted) <= 1
====
