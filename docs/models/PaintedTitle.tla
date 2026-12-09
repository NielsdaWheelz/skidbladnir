--------------------------- MODULE PaintedTitle ----------------------------
EXTENDS Integers, FiniteSets
CONSTANT BorrowTitle
Threads == {1, 2}
None == 0
VARIABLES catalog, focus, paint, birth, step, sample, hint, authority, effect
vars == <<catalog, focus, paint, birth, step, sample, hint, authority, effect>>

Name(t) == IF t = 1 THEN (IF catalog = 2 THEN "gamma" ELSE "alpha")
                    ELSE (IF catalog = 0 THEN "beta" ELSE "alpha")
Init == /\ catalog = 0 /\ focus \in Threads /\ paint = Name(focus)
        /\ birth = 0 /\ step = "waiting"
        /\ sample = [birth |-> 0, paint |-> paint, matches |-> {}]
        /\ hint = None /\ authority = None /\ effect = None

Rename == /\ catalog < 2 /\ catalog' = catalog + 1
          /\ UNCHANGED <<focus, paint, birth, step, sample, hint, authority, effect>>
Redraw == /\ step # "done" /\ paint # Name(focus) /\ paint' = Name(focus)
          /\ UNCHANGED <<catalog, focus, birth, step, sample, hint, authority, effect>>
Observe(complete) ==
  /\ step = "waiting" /\ step' = "observed"
  /\ sample' = [birth |-> birth, paint |-> paint,
                matches |-> IF complete THEN {t \in Threads : Name(t) = paint} ELSE {}]
  /\ UNCHANGED <<catalog, focus, paint, birth, hint, authority, effect>>
Replace == /\ step = "observed" /\ birth = 0 /\ birth' = 1 /\ focus' = 3 - focus
           /\ UNCHANGED <<catalog, paint, step, sample, hint, authority, effect>>
Finish ==
  /\ step = "observed" /\ step' = "done"
  /\ hint' = IF birth = sample.birth /\ paint = sample.paint /\ Cardinality(sample.matches) = 1
             THEN CHOOSE t \in sample.matches : TRUE ELSE None
  /\ UNCHANGED <<catalog, focus, paint, birth, sample, authority, effect>>

\* A fresh live control must be admitted independently of the reopen hint.
Admit == /\ step = "done" /\ authority = None /\ authority' = focus
         /\ UNCHANGED <<catalog, focus, paint, birth, step, sample, hint, effect>>
Dispatch(t) == /\ step = "done" /\ effect = None
               /\ (authority = t \/ (BorrowTitle /\ hint = t)) /\ effect' = t
               /\ UNCHANGED <<catalog, focus, paint, birth, step, sample, hint, authority>>
Next == Rename \/ Redraw \/ (\E c \in BOOLEAN : Observe(c)) \/ Replace \/ Finish \/ Admit
        \/ (\E t \in Threads : Dispatch(t))
Spec == Init /\ [][Next]_vars
OnlyUniqueAndCurrent == hint = None \/ (sample.matches = {hint} /\ sample.birth = birth /\ sample.paint = paint)
ControlIndependent == effect = None \/ (effect = authority /\ authority = focus)
ActualFocus == hint = None \/ hint = focus  \* Deliberately not promised.
=============================================================================
