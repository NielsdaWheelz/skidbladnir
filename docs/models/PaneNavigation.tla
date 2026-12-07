---------------------------- MODULE PaneNavigation ----------------------------
EXTENDS Naturals, Sequences
CONSTANTS ExactFinish, None

\* Logical focus. PaneRoute checks the physical grant and ordered key boundary.
Ring == <<"browser", "working", "sidebar", "tabs">>
Regions == {Ring[i] : i \in 1..Len(Ring)}
Slots(r) == IF r = "working" THEN {1} ELSE {1, 2}
WorkSlot == <<"working", 1>>

VARIABLES mode, shown, change, work, origin, pick, request, effect
vars == <<mode, shown, change, work, origin, pick, request, effect>>

\* Model a target binding as <session, incarnation>. The same browser row
\* and numbered tab can open the same working view. The sidebar invokes a
\* verb on a bound target. A slot, target or verb alone cannot authorize it.
Item(slot, w, c) ==
    [slot |-> slot,
     target |-> IF slot = WorkSlot THEN w
                ELSE <<slot[2], IF c = <<slot, "replace">> THEN 2 ELSE 1>>,
     verb |-> IF c = <<slot, "change action">> THEN 2 ELSE 1]
Live(item) == Item(item.slot, work, change)
Present(item) == item.slot[1] \in shown
Matches(item) == Present(item) /\ item = Live(item)
Index(r) == CHOOSE i \in 1..Len(Ring) : Ring[i] = r
Offset(r, distance, backwards) ==
    Ring[1 + ((Index(r)-1 + (IF backwards THEN Len(Ring)-distance ELSE distance)) % Len(Ring))]
Rotate(r, backwards) ==
    LET hops == {d \in 1..Len(Ring) : Offset(r, d, backwards) \in shown}
        first == CHOOSE d \in hops : \A e \in hops : d <= e
    IN Offset(r, first, backwards)
Fallback(visible) ==
    IF "working" \in visible THEN "working"
    ELSE Ring[CHOOSE i \in 1..Len(Ring) :
               Ring[i] \in visible /\ \A j \in 1..(i-1) : Ring[j] \notin visible]

Init ==
    /\ mode = "working" /\ work = <<1,1>> /\ change = None
    /\ shown \in SUBSET Regions /\ "working" \in shown
    /\ origin = None /\ pick = None /\ request = None /\ effect = None

Begin ==
    /\ mode = "working" /\ shown # {"working"} /\ "working" \in shown
    /\ mode' = "navigation" /\ origin' = Item(WorkSlot, work, change)
    /\ pick' = origin' /\ effect' = None
    /\ UNCHANGED <<shown, change, work, request>>

Select(slot) ==
    /\ mode = "navigation" /\ slot[1] \in shown
    /\ pick' = Item(slot, work, change) /\ effect' = None
    /\ UNCHANGED <<mode, shown, change, work, origin, request>>
Step(b) == Select(<<Rotate(pick.slot[1], b), 1>>)
SelectItem == \E i \in Slots(pick.slot[1]) : Select(<<pick.slot[1], i>>)

\* Admit only the exact painted choice; Escape pins the yielded work binding.
Ask(kind) ==
    /\ mode = "navigation"
    /\ LET item == IF kind = "enter" THEN pick ELSE origin
       IN /\ Matches(item)
          /\ request' = [kind |-> kind, item |-> item]
    /\ mode' = "handoff" /\ effect' = None
    /\ UNCHANGED <<shown, change, work, origin, pick>>

Refuse ==
    /\ mode = "handoff"
    /\ mode' = IF request.kind = "escape" /\ ~Matches(origin) THEN "chrome" ELSE "navigation"
    /\ request' = None /\ effect' = None
    /\ UNCHANGED <<shown, change, work, origin, pick>>

\* For a successful cold open, Finish stands for actual ready presentation.
\* Browser/tab enter grants the destination's working binding. A local
\* sidebar effect returns to navigation on the selected row. Host confirmation
\* and actual host side effects belong to that existing action's owner.
Finish ==
    /\ mode = "handoff" /\ Present(request.item)
    /\ (ExactFinish => Matches(request.item))
    /\ LET item == Live(request.item)
           local == item.slot[1] = "sidebar"
       IN /\ local \/ "working" \in shown
          /\ effect' = [kind |-> IF local THEN "local" ELSE "grant", item |-> item]
          /\ mode' = IF local THEN "navigation" ELSE "working"
          /\ work' = IF local THEN work ELSE item.target
    /\ request' = None
    /\ UNCHANGED <<shown, change, origin, pick>>

EscapeGone ==
    /\ mode = "navigation" /\ ~Matches(origin) /\ mode' = "chrome" /\ effect' = None
    /\ UNCHANGED <<shown, change, work, origin, pick, request>>

Environment(newShown, newChange, newWork) ==
    /\ shown' = newShown /\ change' = newChange /\ work' = newWork /\ effect' = None
    /\ LET lost == mode = "handoff" /\ request.item.slot[1] \notin newShown
       IN mode' = CASE newShown = {} \/ newWork # work -> "chrome"
                    [] mode = "working" /\ "working" \notin newShown -> "chrome"
                    [] lost -> IF request.kind = "escape" THEN "chrome" ELSE "navigation"
                    [] OTHER -> mode
    /\ request' = IF mode' = "handoff" THEN request ELSE None
    /\ pick' = IF mode' \in {"navigation","handoff"} /\ pick.slot[1] \notin newShown
               THEN Item(<<Fallback(newShown),1>>, newWork, newChange) ELSE pick
    /\ UNCHANGED origin
Resize == \E v \in (SUBSET Regions) \ {shown} : Environment(v, change, work)
ChangeTarget ==
    /\ change = None
    /\ \E r \in Regions : \E i \in Slots(r), what \in {"replace","change action"} :
         Environment(shown, <<<<r,i>>, what>>,
                     IF r = "working" /\ what = "replace" THEN <<work[1],3>> ELSE work)

Next ==
    Begin \/ (mode = "navigation" /\ ((\E b \in BOOLEAN : Step(b)) \/ SelectItem))
    \/ Ask("enter") \/ Ask("escape") \/ EscapeGone \/ Finish \/ Refuse
    \/ Resize \/ ChangeTarget
\* If an outstanding attempt resolves, the local loop must process its result.
\* This models scheduling of a successful result or refusal, not network time.
Spec == Init /\ [][Next]_vars /\ WF_vars(Finish \/ Refuse)
ActivationSettles == (mode = "handoff") ~> (mode # "handoff")

OriginCurrent == mode \in {"navigation","handoff"} => origin.target = work
OneDecision == (mode = "handoff") = (request # None)
VisiblePick == mode \in {"navigation","handoff"} => Present(pick)
WorkingVisible == mode = "working" => "working" \in shown
EmptyIsChrome == shown = {} => mode = "chrome"
Rotation ==
    \A r \in shown, b \in BOOLEAN :
       LET next == Rotate(r,b)
           second == Rotate(next,b)
       IN /\ {r,next,second,Rotate(second,b)} = shown
          /\ Rotate(next,~b) = r /\ (next = r) = (shown = {r})

HighlightOnly == [][(mode = "navigation" /\ pick # pick' => effect' = None)]_vars
ExactEffect == [][(mode = "handoff" /\ effect' # None =>
                  /\ effect'.item = (IF request.kind = "escape" THEN origin ELSE pick)
                  /\ Matches(effect'.item)
                  /\ IF effect'.item.slot[1] = "sidebar"
                     THEN mode' = "navigation" /\ work' = work /\ effect'.kind = "local"
                     ELSE mode' = "working" /\ work' = effect'.item.target /\ effect'.kind = "grant")]_vars

\* Counterexample config weakens Finish alone, restricting churn to tab 1.
OnlyTabReplacement == change = None \/ change = <<<<"tabs",1>>,"replace">>
=============================================================================
