------------------------------- MODULE BarFocus -------------------------------
(* Refines Bar's keyboard ownership at the compositor. Pane selection can
   change delivery without retiring a question. A physical stage press and
   outer focus loss are recorded even if the final selection looks unchanged.
   The existing current-frame grant and enter latch are separate obligations. *)
EXTENDS Integers
CONSTANT Weak

VARIABLES stage, outer, clicks, focus, readClicks, readFocus, asking,
          visitedStage, kept, retired, permitted, witness

vars == <<stage, outer, clicks, focus, readClicks, readFocus, asking,
          visitedStage, kept, retired, permitted, witness>>

Init ==
    /\ stage = FALSE /\ outer = TRUE /\ clicks = 0 /\ focus = 0
    /\ readClicks = 0 /\ readFocus = 0 /\ asking = FALSE
    /\ visitedStage = FALSE /\ kept = TRUE /\ retired = TRUE
    /\ permitted = TRUE /\ witness = FALSE

RawSelect ==
    /\ stage' = ~stage
    /\ visitedStage' = (visitedStage \/ (asking /\ stage'))
    /\ UNCHANGED <<outer, clicks, focus, readClicks, readFocus, asking,
                   kept, retired, permitted, witness>>

StagePress ==
    /\ clicks < 2 /\ stage' = TRUE /\ clicks' = clicks + 1
    /\ UNCHANGED <<outer, focus, readClicks, readFocus, asking,
                   visitedStage, kept, retired, permitted, witness>>

OuterFocus ==
    /\ focus < 2 /\ outer' = ~outer /\ focus' = focus + 1
    /\ UNCHANGED <<stage, clicks, readClicks, readFocus, asking,
                   visitedStage, kept, retired, permitted, witness>>

Open ==
    /\ ~stage /\ outer /\ ~asking /\ asking' = TRUE /\ visitedStage' = FALSE
    /\ readClicks' = clicks /\ readFocus' = focus
    /\ UNCHANGED <<stage, outer, clicks, focus, kept, retired, permitted, witness>>

Revoked == ~outer \/ focus # readFocus \/ clicks # readClicks

ObservedRevocation ==
    \/ ~outer
    \/ Weak # "outerBit" /\ focus # readFocus
    \/ clicks # readClicks /\ (Weak # "clickBit" \/ stage)
    \/ Weak = "paneIsIntent" /\ stage

Read(enter) ==
    LET remains == asking /\ ~ObservedRevocation
        perform == enter /\ remains /\ (Weak = "allowStage" \/ ~stage)
    IN
    /\ readClicks' = clicks /\ readFocus' = focus
    /\ asking' = (remains /\ ~perform)
    /\ kept' = (kept /\ (asking /\ ~Revoked /\ ~perform => asking'))
    /\ retired' = (retired /\ (Revoked => ~asking'))
    /\ permitted' = (permitted /\ (perform => ~stage /\ ~Revoked))
    /\ witness' = (witness \/ (perform /\ visitedStage))
    /\ UNCHANGED <<stage, outer, clicks, focus, visitedStage>>

Next == RawSelect \/ StagePress \/ OuterFocus \/ Open \/ (\E enter \in BOOLEAN : Read(enter))
Spec == Init /\ [][Next]_vars

NoRawCancel == kept
RevocationSurvivesCoalescing == retired
NoPhysicalStageGrant == permitted
NoRawRoundTripWitness == ~witness
=============================================================================
