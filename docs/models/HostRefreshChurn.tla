--------------------------- MODULE HostRefreshChurn ---------------------------
EXTENDS Naturals
CONSTANT Weak
VARIABLES shown, flight, overtaken
vars == <<shown, flight, overtaken>>

\* A healthy enrolled host has two newer coherent snapshots to show. Track the
\* first two advances only. Every read may see a strictly newer watch hint
\* before completion, including every retry for the same page. This abstracts
\* arbitrary revision numbers without assuming there will be a quiet interval.
Init == /\ shown = 0 /\ flight = 0 /\ overtaken = FALSE
Start == /\ flight = 0 /\ shown < 2
         /\ flight' = shown + 1 /\ overtaken' = FALSE /\ UNCHANGED shown
Watch == /\ flight # 0 /\ ~overtaken /\ overtaken' = TRUE
         /\ UNCHANGED <<shown, flight>>
Land == /\ flight # 0 /\ flight' = 0 /\ overtaken' = FALSE
        /\ shown' = IF Weak = "waitForQuiet" /\ overtaken THEN shown ELSE flight
Next == Start \/ Watch \/ Land
Spec == Init /\ [][Next]_vars /\ WF_vars(Start) /\ WF_vars(Land)
ContinuedProgress == <>(shown = 2)
==============================================================================
