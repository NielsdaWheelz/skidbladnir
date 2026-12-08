------------------------- MODULE SessionRestoreRetry -------------------------
EXTENDS Naturals
CONSTANT FreshAttempt
VARIABLES phase, guard, held, priorRelease, safeCommit
vars == <<phase,guard,held,priorRelease,safeCommit>>

Init == /\ phase="first" /\ guard=1 /\ held=TRUE /\ priorRelease=FALSE /\ safeCommit=TRUE
LoseReply == /\ phase="first" /\ phase'="retrying" /\ priorRelease'=TRUE
             /\ UNCHANGED <<guard,held,safeCommit>>
Retry == /\ phase="retrying" /\ phase'="holding" /\ held'=TRUE
         /\ guard'=IF FreshAttempt \/ ~held THEN guard+1 ELSE guard
         /\ UNCHANGED <<priorRelease,safeCommit>>
DeliverPriorRelease == /\ priorRelease /\ priorRelease'=FALSE
                       /\ held'=IF guard=1 THEN FALSE ELSE held
                       /\ UNCHANGED <<phase,guard,safeCommit>>
Commit == /\ phase="holding" /\ phase'="complete" /\ safeCommit'=held
          /\ UNCHANGED <<guard,held,priorRelease>>
Next == LoseReply \/ Retry \/ DeliverPriorRelease \/ Commit
Spec == Init /\ [][Next]_vars
HeldAtCommit == safeCommit
=============================================================================
