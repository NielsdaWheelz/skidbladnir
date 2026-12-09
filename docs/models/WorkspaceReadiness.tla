-------------------------- MODULE WorkspaceReadiness --------------------------
EXTENDS Naturals
CONSTANT Readiness

(* A placement names the exact server lifetime, session link and pane.
   Provider identity and the ability to attach do not imply coverage. *)
Placements == 1..2
None == 0
VARIABLES live, latest, known, captured, recipe, coverage, lost, destination
vars == <<live, latest, known, captured, recipe, coverage, lost, destination>>

Init == /\ live = 1 /\ latest = 1 /\ known = FALSE
        /\ captured = None /\ recipe = None /\ coverage = None
        /\ lost = None /\ destination = None

Identify == /\ live # None /\ ~known /\ known' = TRUE
            /\ UNCHANGED <<live, latest, captured, recipe, coverage, lost, destination>>
Capture == /\ live # None /\ captured = None /\ captured' = live
           /\ UNCHANGED <<live, latest, known, recipe, coverage, lost, destination>>
Commit == /\ captured # None /\ captured = live
          /\ recipe' = captured /\ coverage' = captured /\ captured' = None
          /\ UNCHANGED <<live, latest, known, lost, destination>>
(* Stale captures and failures before publication leave evidence unchanged. *)
Discard == /\ captured # None /\ captured' = None
           /\ UNCHANGED <<live, latest, known, recipe, coverage, lost, destination>>
(* After an uncertain write, the restore owner retains the last admitted
   recipe, but we make no claim about which bytes are durable. *)
UncertainWrite == /\ captured # None /\ captured = live
                  /\ coverage' = None /\ captured' = None
                  /\ UNCHANGED <<live, latest, known, recipe, lost, destination>>
Lose == /\ live # None /\ lost' = live /\ live' = None
        /\ UNCHANGED <<latest, known, captured, recipe, coverage, destination>>
Replace == /\ live = None /\ latest < 2 /\ latest' = latest + 1
           /\ live' = latest' /\ destination' = None
           /\ UNCHANGED <<known, captured, recipe, coverage, lost>>
(* The reservation is inert, even when the slot has a known conversation. *)
Reserve == /\ live = None /\ lost # None /\ recipe = lost
           /\ destination = None /\ destination' = lost
           /\ UNCHANGED <<live, latest, known, captured, recipe, coverage, lost>>

Next == Identify \/ Capture \/ Commit \/ Discard \/ UncertainWrite \/ Lose \/ Replace \/ Reserve
Spec == Init /\ [][Next]_vars

Attachable == live # None
Ready == Attachable /\ known /\
         CASE Readiness = "confirmed" -> coverage = live
           [] Readiness = "last recipe" -> recipe = live
           [] Readiness = "intent alone" -> TRUE
ReadyHasPlacement == Ready => coverage = live
CoverageHasRecipe == coverage # None => coverage = recipe
ExactDestination == destination # None => live = None /\ destination = lost /\ recipe = lost

(* Bounded safety only. This abstracts checkpoint I/O and publication,
   re-admission from disk on restart, physical loss proof, account evidence,
   and admission of the new process. It does not assert capture success or
   impose a latency bound. *)
=============================================================================
