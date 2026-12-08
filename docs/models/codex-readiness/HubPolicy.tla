--------------------------- MODULE HubPolicy ---------------------------
EXTENDS TLC

CONSTANT Fault
VARIABLES role, phase, sign, last, baselineOwed, workSeen, sample
vars == <<role, phase, sign, last, baselineOwed, workSeen, sample>>

\* One bound foreground. Epoch, ordering and acknowledgment are fixed.
\* sign abstracts present eligibility, not delivery, post count or a cause ID.
\* last/baselineOwed/workSeen are independent specification monitors.
Init ==
    /\ role = "root" /\ phase = "quiet" /\ sign = "none" /\ last = "gap" /\ sample = <<"init">>
    /\ baselineOwed = FALSE /\ workSeen = FALSE

\* ReparentRoot also covers root -> child -> root between samples when
\* the changed relationship revision is discovered on the next observation.
ReparentRoot ==
    /\ role' = "root"
    /\ phase' = IF Fault = "bypassBaseline" THEN "quiet" ELSE "baseline"
    /\ sign' = "none" /\ last' = "gap" /\ sample' = <<"root-revision">>
    /\ baselineOwed' = TRUE /\ workSeen' = FALSE

BecomeChild ==
    /\ role' = "child" /\ phase' = "quiet" /\ sign' = "none" /\ last' = "gap" /\ sample' = <<"child">>
    /\ baselineOwed' = FALSE /\ workSeen' = FALSE

\* An unavailable machine or unresolved parent supplies no publishable evidence.
Gap ==
    /\ sign' = "none" /\ last' = "gap" /\ sample' = <<"gap">>
    /\ UNCHANGED <<role, phase, workSeen, baselineOwed>>

Act == {"idle", "working", "starting", "unknown"}
Interaction == {"none", "request", "menu", "unknown"}
Notice == {"none", "error", "interrupted"}

Observe(a,i,n) ==
    LET clean == a = "idle" /\ i = "none" /\ n = "none"
        action == i = "request" \/ n # "none"
        busy == a = "working" \/ (i = "request" /\ Fault # "ignoreRequest")
        eligible == role = "root" \/ Fault = "publishChild"
        next == IF ~eligible THEN "quiet"
                ELSE IF phase = "baseline" THEN (IF clean THEN "quiet" ELSE "baseline")
                ELSE IF busy THEN "armed"
                ELSE IF clean /\ (phase = "armed" \/ Fault = "initialIdle") THEN "ready"
                ELSE phase
        verdict == IF ~eligible \/ phase = "baseline" THEN "none"
                   ELSE IF Fault = "idleBeforeAction" /\ a = "idle" /\ phase = "armed" THEN "ready"
                   ELSE IF Fault = "readyBeforeAction" /\ action /\ a = "idle" /\ phase = "armed" THEN "ready"
                   ELSE IF action THEN "action"
                   ELSE IF clean /\ next = "ready" THEN "ready"
                   ELSE "none"
    IN  /\ sample' = <<a,i,n>>
        /\ phase' = next /\ sign' = verdict /\ UNCHANGED role
        /\ last' = CASE clean -> "clean" [] action -> "action" [] OTHER -> "other"
        /\ baselineOwed' = (baselineOwed /\ ~clean)
        /\ workSeen' = (workSeen \/ (role = "root" /\ ~baselineOwed /\
                                    (a = "working" \/ i = "request")))

Next == ReparentRoot \/ BecomeChild \/ Gap \/
        \E a \in Act, i \in Interaction, n \in Notice : Observe(a,i,n)
Spec == Init /\ [][Next]_vars

TypeOK == /\ role \in {"root", "child"}
          /\ phase \in {"quiet", "baseline", "armed", "ready"}
          /\ sign \in {"none", "action", "ready"}
          /\ last \in {"gap", "action", "clean", "other"}
          /\ workSeen \in BOOLEAN /\ baselineOwed \in BOOLEAN
          /\ sample \in (Act \X Interaction \X Notice) \cup {<<"init">>, <<"gap">>, <<"root-revision">>, <<"child">>}

RootFreshOnly == (role = "child" \/ last = "gap" \/ baselineOwed) => sign = "none"
ActionFirst == (role = "root" /\ ~baselineOwed /\ last = "action") => sign = "action"
ReadyIffWitness == (sign = "ready") <=>
                   (role = "root" /\ ~baselineOwed /\ last = "clean" /\ workSeen)
=======================================================================
