----------------------------- MODULE ChildFileSeal -----------------------------
EXTENDS Integers, TLC

CONSTANT Weak
VARIABLES prefix, disk, phase
vars == <<prefix,disk,phase>>
Parts == 1..2
Empty == [i \in Parts |-> "absent"]

Init == /\ prefix = -1
        /\ disk = Empty
        /\ phase = "draft"

\* -1 means no live spool record. 0 means the preview text is sealed.
Prepare == /\ prefix = -1 /\ phase = "draft"
           /\ prefix' = 0 /\ disk' = Empty
           /\ UNCHANGED phase

Page(i) == /\ phase = "draft" /\ prefix = i - 1
           /\ disk[i] = "absent"
           /\ disk' = [disk EXCEPT ![i] = "partial"]
           /\ UNCHANGED <<prefix,phase>>

Fsync(i, actual) == /\ phase = "draft" /\ prefix = i - 1
                   /\ disk[i] = "partial"
                   /\ disk' = [disk EXCEPT ![i] = actual]
                   /\ UNCHANGED <<prefix,phase>>

Commit(i) == /\ phase = "draft" /\ prefix = i - 1
             /\ (disk[i] = "exact" \/ (Weak = "checksum" /\ disk[i] = "wrong"))
             /\ prefix' = i
             /\ UNCHANGED <<disk,phase>>

Reject(i) == /\ phase = "draft" /\ prefix = i - 1 /\ disk[i] = "wrong"
             /\ disk' = [disk EXCEPT ![i] = "absent"]
             /\ UNCHANGED <<prefix,phase>>

Birth == /\ phase = "draft"
         /\ (prefix = 2 \/ (Weak = "birth" /\ prefix >= 0))
         /\ phase' = "launching"
         /\ UNCHANGED <<prefix,disk>>

Accept == /\ phase = "launching" /\ prefix = 2
          /\ phase' = "accepted"
          /\ UNCHANGED <<prefix,disk>>

Revoke == /\ phase # "launching" /\ prefix >= 0
          /\ prefix' = -1
          /\ UNCHANGED <<disk,phase>>

Unlink == /\ phase # "launching" /\ disk # Empty
          /\ (prefix = -1 \/ Weak = "reap")
          /\ disk' = Empty
          /\ UNCHANGED <<prefix,phase>>

Next == Prepare \/ Birth \/ Accept \/ Revoke \/ Unlink \/
        (\E i \in Parts : Page(i) \/ Fsync(i,"exact") \/ Fsync(i,"wrong") \/ Commit(i) \/ Reject(i))
Spec == Init /\ [][Next]_vars

Types == /\ prefix \in -1..2
         /\ disk \in [Parts -> {"absent","partial","exact","wrong"}]
         /\ phase \in {"draft","launching","accepted"}
SealMatchesBytes == \A i \in 1..prefix : disk[i] = "exact"
CanNeverBirth == phase # "launching"
BirthAfterWholeSeal == phase = "launching" => prefix = 2
=============================================================================
