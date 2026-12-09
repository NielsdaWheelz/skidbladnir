--------------------------- MODULE PaintedTitle ----------------------------
EXTENDS Integers, FiniteSets
CONSTANTS Policy, Prior
Threads == {1,2}
None == 0

VARIABLES catalog, focus, paint, birth, selectionRev, step, captured,
          capturedBirth, capturedRev, offered, published
vars == <<catalog,focus,paint,birth,selectionRev,step,captured,capturedBirth,
          capturedRev,offered,published>>
\* Two distinct remote rename commits; a sleeping UI can retain its last frame.
Name(t) ==
  IF t = 1 THEN (IF catalog = 0 THEN "alpha" ELSE "gamma")
           ELSE (IF catalog < 2 THEN "beta" ELSE "alpha")
Matches == {t \in Threads : Name(t) = paint}
Unique == IF Cardinality(Matches) = 1 THEN CHOOSE t \in Matches : TRUE ELSE None
Init ==
  /\ catalog = 0 /\ focus \in (IF Prior = "known" THEN {1} ELSE Threads)
  /\ paint = Name(focus) /\ birth = 1 /\ selectionRev = 0 /\ step = "waiting"
  /\ captured = None /\ capturedBirth = 0 /\ capturedRev = 0 /\ offered = None /\ published = None

Rename ==
  /\ catalog < 2 /\ catalog' = catalog + 1
  /\ UNCHANGED <<focus,paint,birth,selectionRev,step,captured,capturedBirth,capturedRev,offered,published>>
Redraw ==
  /\ step = "waiting" /\ paint # Name(focus) /\ paint' = Name(focus)
  /\ UNCHANGED <<catalog,focus,birth,selectionRev,step,captured,capturedBirth,capturedRev,offered,published>>

\* Assume an ideal coherent and COMPLETE catalog read after BOTH renames.
\* Prior=known supplies an independently valid old observation (1,"alpha")
\* for birth 1. Prior=cold has no such provenance. Unknown returns no id.
Observe ==
  /\ catalog = 2 /\ step = "waiting" /\ step' = "observed"
  /\ offered' = Unique /\ capturedBirth' = birth /\ capturedRev' = selectionRev
  /\ captured' =
       CASE Policy \in {"direct","noBirthFence","noSelectionFence"} -> focus
         [] Policy = "hold" /\ Prior = "known" /\ birth = 1 /\ paint = "alpha" /\ Unique # 1 -> None
         [] Policy = "unknownFirst" /\ (Prior = "cold" \/ (birth = 1 /\ paint = "alpha" /\ Unique # 1)) -> None
         [] OTHER -> Unique
  /\ UNCHANGED <<catalog,focus,paint,birth,selectionRev,published>>

\* Optional interleaving only for testing direct evidence. New generation
\* repeats selectionRev zero to exercise ABA; same-birth switch increments it.
Move ==
  /\ step = "observed" /\ Policy \in {"direct","noBirthFence","noSelectionFence"}
  /\ birth = 1 /\ selectionRev = 0
  /\ focus' = 3-focus
  /\ (\/ /\ birth'=2 /\ selectionRev'=0
      \/ /\ birth'=1 /\ selectionRev'=1)
  /\ UNCHANGED <<catalog,paint,step,captured,capturedBirth,capturedRev,offered,published>>

Fenced == (birth = capturedBirth \/ Policy = "noBirthFence") /\
          (selectionRev = capturedRev \/ Policy = "noSelectionFence")
Finish ==
  /\ step = "observed"
  /\ step' = IF Fenced THEN "complete" ELSE "waiting"
  /\ published' = IF Fenced THEN captured ELSE None
  /\ UNCHANGED <<catalog,focus,paint,birth,selectionRev,captured,capturedBirth,capturedRev,offered>>
Next == Rename \/ Redraw \/ Observe \/ Move \/ Finish
Spec == Init /\ [][Next]_vars /\ WF_vars(Rename) /\ WF_vars(Observe) /\ WF_vars(Finish)
Sound == step # "complete" \/ published = None \/ published = focus
KnownRebindHeld == ~(Prior = "known" /\ step = "complete" /\ birth = 1 /\
                    offered = 2 /\ paint = "alpha" /\ published # None)
\* Deliberately false assertions produce the two indistinguishable adoption traces.
NoWorldA == ~(step = "complete" /\ focus = 1 /\ paint = "alpha" /\ offered = 2 /\ published = 2)
NoWorldB == ~(step = "complete" /\ focus = 2 /\ paint = "alpha" /\ offered = 2 /\ published = 2)
Concludes == <> (step = "complete")
Identifies == <> (step = "complete" /\ published \in Threads)
=============================================================================
