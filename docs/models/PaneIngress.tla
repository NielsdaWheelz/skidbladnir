----------------------------- MODULE PaneIngress -----------------------------
CONSTANT CheckRead
VARIABLES read, painted, disposition
vars == <<read, painted, disposition>>

Init == read = "none" /\ painted = FALSE /\ disposition = "waiting"

Acquire ==
    /\ read = "none"
    /\ read' = IF painted THEN "ready" ELSE "early"
    /\ UNCHANGED <<painted, disposition>>
Paint ==
    /\ ~painted /\ painted' = TRUE
    /\ UNCHANGED <<read, disposition>>
Dispatch ==
    /\ read # "none" /\ disposition = "waiting"
    /\ disposition' = IF painted /\ (~CheckRead \/ read = "ready")
                       THEN "guest" ELSE "ignored"
    /\ UNCHANGED <<read, painted>>

Spec == Init /\ [][Acquire \/ Paint \/ Dispatch]_vars
ExactAdmission == disposition = "guest" => read = "ready" /\ painted
=============================================================================
