----------------------- MODULE SessionReparentCancel -----------------------
EXTENDS Naturals
CONSTANT RememberCancel
VARIABLES phase, reply, applied
vars == <<phase, reply, applied>>

\* A known client key can have a deliberately delayed create request. Only
\* the hub may write a decision. Each transition represents one SQLite commit.
Init == /\ phase = "absent" /\ reply = FALSE /\ applied = FALSE
Cancel ==
    /\ phase \in {"absent", "checking"}
    /\ phase' = IF RememberCancel THEN "aborted" ELSE "absent"
    /\ reply' = TRUE /\ UNCHANGED applied
DelayedCreate ==
    /\ phase = "absent" /\ phase' = "checking"
    /\ UNCHANGED <<reply, applied>>
Commit ==
    /\ phase = "checking" /\ phase' = "committed"
    /\ UNCHANGED <<reply, applied>>
Apply ==
    /\ phase = "committed" /\ ~applied /\ applied' = TRUE
    /\ UNCHANGED <<phase, reply>>
Spec == Init /\ [][Cancel \/ DelayedCreate \/ Commit \/ Apply]_vars
CanceledNeverApplies == reply => ~applied
=============================================================================
