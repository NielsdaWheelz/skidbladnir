------------------------- MODULE CurrentSelection -------------------------
EXTENDS Naturals
CONSTANT CheckRevision, CheckActor
VARIABLES durable, known, actor, generation, sample, read, snapshot, cursor
vars == <<durable, known, actor, generation, sample, read, snapshot, cursor>>

Parts == SUBSET {"model", "effort"}
Empty == <<0, {}>>
NoSnapshot == <<0, 0, 0, 0, Empty>>
Init == /\ durable = 1 /\ known = 0 /\ actor = 1 /\ generation = 0
        /\ sample = Empty /\ read = <<0,0>>
        /\ snapshot = NoSnapshot /\ cursor = NoSnapshot

\* The lifecycle store and runtime sampler can publish independently.
Commit == /\ durable < 3 /\ durable' = durable + 1
          /\ actor' \in {actor, 3 - actor}
          /\ UNCHANGED <<known,generation,sample,read,snapshot,cursor>>
Publish == /\ generation < 5
           /\ \E parts \in Parts :
                /\ sample' = IF parts = {} THEN Empty ELSE <<actor, parts>>
                /\ sample' # sample
           /\ generation' = generation + 1
           /\ UNCHANGED <<durable,known,actor,read,snapshot,cursor>>
Watch == /\ known < durable /\ generation < 5
         /\ known' = durable /\ generation' = generation + 1
         /\ UNCHANGED <<durable,actor,sample,read,snapshot,cursor>>
Read == /\ read' = <<durable, actor>>
        /\ UNCHANGED <<durable,known,actor,generation,sample,snapshot,cursor>>
Freeze == /\ read[1] > 0 /\ (~CheckRevision \/ read[1] >= known)
          /\ IF read[1] > known
               THEN /\ generation < 5 /\ known' = read[1] /\ generation' = generation + 1
               ELSE UNCHANGED <<known,generation>>
          /\ snapshot' = <<generation',known',read[1],read[2],
                IF ~CheckActor \/ read[2] = sample[1] THEN sample ELSE Empty>>
          /\ cursor' = IF cursor = NoSnapshot THEN snapshot' ELSE cursor
          /\ UNCHANGED <<durable,actor,sample,read>>
Next == Commit \/ Publish \/ Watch \/ Read \/ Freeze
Spec == Init /\ [][Next]_vars

\* A frozen page may be old. It cannot borrow a generation that already
\* identifies a newer committed read. An issued cursor keeps the old page.
Revision == /\ snapshot[2] = snapshot[3] /\ cursor[2] = cursor[3]
Actor == \A r \in {snapshot,cursor}: r[5][2] = {} \/ r[5][1] = r[4]
=============================================================================
