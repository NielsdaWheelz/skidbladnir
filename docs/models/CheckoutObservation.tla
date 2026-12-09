------------------------- MODULE CheckoutObservation -------------------------
EXTENDS Naturals

CONSTANT Weak
VARIABLES selection, folder, flight, displayed, sharing, phase, expected, applied, count
vars == <<selection, folder, flight, displayed, sharing, phase, expected, applied, count>>
Empty == <<0, 0>>

\* selection is the local generation. folder is the external worktree or ref
\* binding. A user's shell can move it without informing the display.
Init == /\ selection = 1 /\ folder = 1 /\ flight = Empty /\ displayed = Empty
        /\ sharing = "unknown" /\ phase = "idle" /\ expected = 0 /\ applied = 0 /\ count = 0

Read == /\ flight = Empty /\ flight' = <<selection, folder>>
        /\ UNCHANGED <<selection, folder, displayed, sharing, phase, expected, applied, count>>
\* Generations 1, 2, 3 select a, b, a. The same row can be selected again.
Select == /\ selection < 3 /\ selection' = selection + 1
          /\ displayed' = Empty /\ sharing' = "unknown"
          /\ UNCHANGED <<folder, flight, phase, expected, applied, count>>
Move == /\ folder = 1 /\ folder' = 2
        /\ UNCHANGED <<selection, flight, displayed, sharing, phase, expected, applied, count>>

Land == /\ flight # Empty /\ flight' = Empty
        /\ IF flight[1] = selection \/ Weak = "late"
              \/ (Weak = "rowOnly" /\ flight[1] % 2 = selection % 2)
           THEN /\ displayed' = flight /\ sharing' = "unknown"
           ELSE UNCHANGED <<displayed, sharing>>
        /\ UNCHANGED <<selection, folder, phase, expected, applied, count>>

\* A failed sharer read for the displayed observation; successful git facts
\* still have the same subject. Unknown is distinct from known-empty.
ShareTimeout == /\ displayed # Empty /\ sharing' = "unavailable"
                /\ displayed' = IF Weak = "allOrNothing" THEN Empty ELSE displayed
                /\ UNCHANGED <<selection, folder, flight, phase, expected, applied, count>>

Ask == /\ phase = "idle" /\ displayed # Empty
       /\ expected' = displayed[2] /\ phase' = "asked"
       /\ UNCHANGED <<selection, folder, flight, displayed, sharing, applied, count>>
Check == /\ phase = "asked" /\ folder = expected /\ phase' = "prepared"
         /\ UNCHANGED <<selection, folder, flight, displayed, sharing, expected, applied, count>>
\* Models an operation promising an effect on a particular binding. An
\* adapter must implement the guard at the effect or pin the effect target.
Apply == /\ phase = "prepared" /\ (Weak = "precheckOnly" \/ folder = expected)
         /\ applied' = folder /\ count' = count + 1 /\ phase' \in {"done", "unknown"}
         /\ UNCHANGED <<selection, folder, flight, displayed, sharing, expected>>
Refuse == /\ phase \in {"asked","prepared"} /\ folder # expected /\ phase' = "refused"
          /\ UNCHANGED <<selection, folder, flight, displayed, sharing, expected, applied, count>>

RetryUnknown == /\ Weak = "retry" /\ phase = "unknown" /\ phase' = "asked"
                /\ UNCHANGED <<selection, folder, flight, displayed, sharing, expected, applied, count>>

AtMostOnce == count <= 1
Next == RetryUnknown \/ Read \/ Select \/ Move \/ Land \/ ShareTimeout \/ Ask \/ Check \/ Apply \/ Refuse
Spec == Init /\ [][Next]_vars
SelectionMatches == displayed = Empty \/ displayed[1] = selection
GitSurvivesSharingFailure == sharing = "unavailable" => displayed # Empty
EffectMatchesIntent == applied = 0 \/ applied = expected
=============================================================================
