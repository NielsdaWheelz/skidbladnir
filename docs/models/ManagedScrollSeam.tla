-------------------------- MODULE ManagedScrollSeam --------------------------
EXTENDS Integers
CONSTANT Weak
VARIABLES tip, pinned, dir, origin, edge, row, debt, wanted, phase, crossedEmpty, broken
vars == <<tip,pinned,dir,origin,edge,row,debt,wanted,phase,crossedEmpty,broken>>
Min(a,b) == IF a < b THEN a ELSE b

\* The original newer window contains rows 4..6. The older window ends at 3.
\* Numbers are visible row ordinals after layout. One gesture may cross
\* multiple short chunks. "wanted" independently records admitted travel.
Height == 3
Boundary(d) == IF d = 1 THEN 3 ELSE 4
Init == /\ tip = 6 /\ pinned = TRUE /\ dir = 0 /\ origin = 0 /\ edge = 0 /\ row = 0
        /\ debt = 0 /\ wanted = 0 /\ phase = "idle" /\ crossedEmpty = FALSE /\ broken = FALSE

Start == \E d \in {-1,1}, n \in 1..Height :
           /\ phase = "idle" /\ phase' = "waiting"
           /\ dir' = d /\ origin' = Boundary(d) /\ row' = origin' /\ edge' = origin'+d
           /\ debt' = n /\ wanted' = n
           /\ UNCHANGED <<tip,pinned,crossedEmpty,broken>>

Append == /\ tip < 8 /\ tip' = tip + 1
          /\ UNCHANGED <<pinned,dir,origin,edge,row,debt,wanted,phase,crossedEmpty,broken>>
Evict == /\ pinned /\ pinned' = FALSE
         /\ UNCHANGED <<tip,dir,origin,edge,row,debt,wanted,phase,crossedEmpty,broken>>

Repeat == \E n \in 1..Height :
           /\ phase = "waiting"
           /\ LET seen == dir * (row-origin)
              IN /\ wanted' = seen + Min(Height, wanted-seen+n)
                 /\ wanted' <= (IF dir = 1 THEN tip-origin ELSE origin-1)
           /\ debt' = CASE Weak = "drop" -> debt
                        [] Weak = "uncapped" -> debt+n
                        [] OTHER -> Min(Height,debt+n)
           /\ UNCHANGED <<tip,pinned,dir,origin,edge,row,phase,crossedEmpty,broken>>

\* Reversal takes one local step and retires the outstanding interest.
\* The transport can still return after that. Its result must be inert.
Reverse == /\ phase = "waiting" /\ phase' = "retired"
           /\ row' = row-dir /\ wanted' = wanted
           /\ debt' = IF Weak = "reversal" THEN debt ELSE 0
           /\ UNCHANGED <<tip,pinned,dir,origin,edge,crossedEmpty,broken>>
Late == /\ phase = "retired" /\ phase' = "done"
        /\ row' = row + dir*debt /\ broken' = (broken \/ row' # row)
        /\ debt' = 0 /\ UNCHANGED <<tip,pinned,dir,origin,edge,wanted,crossedEmpty>>

\* If we reread the original three-row window from the moving head,
\* its first row is tip-2. Its promised first row is still 4.
\* A token can replay the pinned edge or expire; the client keeps its row.
Reply == \E count \in 0..2 :
          /\ (count > 0 \/ ~crossedEmpty)
          /\ crossedEmpty' = (crossedEmpty \/ count = 0)
          /\ phase = "waiting"
          /\ LET first == IF Weak = "backlink" /\ dir = 1 /\ row = origin
                          THEN tip-2 ELSE edge
                 used == Min(count,debt)
             IN IF ~pinned
                THEN /\ edge' = edge /\ phase' = "expired" /\ row' = row /\ debt' = 0
                     /\ broken' = broken
                ELSE /\ row' = first + dir*(used-1) /\ edge' = first + dir*used
                     /\ broken' = (broken \/ first # row+dir)
                     /\ debt' = CASE Weak = "discard" -> 0
                                     [] Weak = "empty" /\ count = 0 -> debt-1
                                     [] OTHER -> debt-used
                     /\ phase' = IF debt' = 0 THEN "settled" ELSE "waiting"
          /\ UNCHANGED <<tip,pinned,dir,origin,wanted>>

Next == Start \/ Append \/ Evict \/ Repeat \/ Reverse \/ Late \/ Reply
Spec == Init /\ [][Next]_vars /\ WF_vars(Reply) /\ WF_vars(Late)
NoSkippedSeam == ~broken
BoundedDebt == debt \in 0..Height
ConservesMotion == /\ (phase = "waiting" => debt = wanted - dir*(row-origin))
                   /\ (phase = "settled" => row = origin + dir*wanted)
Settles == (phase = "waiting") ~> (phase \in {"done","settled","expired"})
=============================================================================
