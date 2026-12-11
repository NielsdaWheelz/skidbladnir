----------------------------- MODULE ReaderFocus -----------------------------
(* The reader's three places: transcript, pending items, draft. Pending items
   come and go on their own: requests join nearest the draft, other items at
   the far end. Keys resolve against the order last painted, never against
   newer state. Only the user's keys move focus, and a decision reaches only
   the item the user's own navigation chose. *)
EXTENDS Naturals, Sequences
CONSTANTS Requests, Others, IndexCursor, StealOnArrive, AdvanceAfterAct, ResolveLive

Items == Requests \cup Others
Gone == "gone"
Places == {"transcript", "pending", "draft"}
Range(s) == {s[k] : k \in DOMAIN s}
Without(s, i) == SelectSeq(s, LAMBDA x : x # i)
Pos(s, i) == CHOOSE k \in DOMAIN s : s[k] = i

VARIABLES pending, done, shown, place, cursorId, cursorIx, aimed, seenAtAim,
          overlay, origin, mover, log
vars == <<pending, done, shown, place, cursorId, cursorIx, aimed, seenAtAim,
          overlay, origin, mover, log>>

\* pending[1] is nearest the draft. Keys walk the painted order, skipping
\* items that have since left.
Order == SelectSeq(IF ResolveLive THEN pending ELSE shown, LAMBDA x : x \in Range(pending))
Decided == {p[2] : p \in log}
\* The item a decision would reach. A positional cursor resolves late.
Target == IF IndexCursor
          THEN IF cursorIx \in DOMAIN pending THEN pending[cursorIx] ELSE Gone
          ELSE cursorId

Init == /\ pending = <<>> /\ done = {} /\ shown = <<>>
        /\ place = "draft" /\ cursorId = Gone /\ cursorIx = 0
        /\ aimed = Gone /\ seenAtAim = TRUE
        /\ overlay = FALSE /\ origin = "draft" /\ mover = "user" /\ log = {}

Focus(i) == /\ cursorId' = i /\ cursorIx' = Pos(pending, i)
            /\ aimed' = i /\ seenAtAim' = (i \in Range(shown))

Arrive(i) == /\ i \notin Range(pending) \cup done
             /\ pending' = IF i \in Requests THEN <<i>> \o pending ELSE Append(pending, i)
             /\ IF StealOnArrive /\ place = "draft"
                THEN /\ place' = "pending" /\ mover' = "system"
                     /\ cursorId' = i /\ cursorIx' = Pos(pending', i)
                ELSE UNCHANGED <<place, mover, cursorId, cursorIx>>
             /\ UNCHANGED <<done, shown, aimed, seenAtAim, overlay, origin, log>>

Leave(i) == /\ i \in Range(pending)
            /\ pending' = Without(pending, i) /\ done' = done \cup {i}
            /\ cursorId' = IF cursorId = i THEN Gone ELSE cursorId
            /\ UNCHANGED <<shown, place, cursorIx, aimed, seenAtAim, overlay, origin, mover, log>>

Paint == /\ shown # pending /\ shown' = pending
         /\ UNCHANGED <<pending, done, place, cursorId, cursorIx, aimed, seenAtAim, overlay, origin, mover, log>>

\* shift+tab leaves the draft upward.
ShiftTab == /\ place = "draft" /\ ~overlay /\ mover' = "user"
            /\ IF Order # <<>>
               THEN /\ place' = "pending" /\ Focus(Order[1])
               ELSE /\ place' = "transcript" /\ UNCHANGED <<cursorId, cursorIx, aimed, seenAtAim>>
            /\ UNCHANGED <<pending, done, shown, overlay, origin, log>>

\* Screen order: draft < Order[1] < ... < Order[n] < transcript. Focus on
\* nothing (its item left) sits just above the draft.
At == IF cursorId \in Range(Order) THEN Pos(Order, cursorId) ELSE 0

Up == /\ ~overlay /\ place = "pending" /\ mover' = "user"
      /\ IF At + 1 <= Len(Order)
         THEN /\ Focus(Order[At + 1]) /\ UNCHANGED place
         ELSE /\ place' = "transcript" /\ UNCHANGED <<cursorId, cursorIx, aimed, seenAtAim>>
      /\ UNCHANGED <<pending, done, shown, overlay, origin, log>>

Down == /\ ~overlay /\ place \in {"pending", "transcript"} /\ mover' = "user"
        /\ IF place = "transcript" /\ Order # <<>>
           THEN /\ place' = "pending" /\ Focus(Order[Len(Order)])
           ELSE IF place = "pending" /\ At > 1
           THEN /\ Focus(Order[At - 1]) /\ UNCHANGED place
           ELSE /\ place' = "draft" /\ UNCHANGED <<cursorId, cursorIx, aimed, seenAtAim>>
        /\ UNCHANGED <<pending, done, shown, overlay, origin, log>>

Open == /\ ~overlay /\ overlay' = TRUE /\ origin' = place /\ mover' = "user"
        /\ UNCHANGED <<pending, done, shown, place, cursorId, cursorIx, aimed, seenAtAim, log>>

Esc == /\ mover' = "user"
       /\ IF overlay
          THEN /\ overlay' = FALSE /\ place' = origin /\ UNCHANGED origin
          ELSE /\ place' = "draft" /\ UNCHANGED <<overlay, origin>>
       /\ UNCHANGED <<pending, done, shown, cursorId, cursorIx, aimed, seenAtAim, log>>

\* A decision key on the focused, painted item. The card stays until the
\* provider closes it; focus never moves to another request by itself.
Act == /\ place = "pending" /\ ~overlay
       /\ Target \in Range(pending) \cap Range(shown) /\ Target \notin Decided
       /\ log' = log \cup {<<aimed, Target, seenAtAim>>}
       /\ IF AdvanceAfterAct /\ \E j \in Range(pending) : j \notin Decided \cup {Target}
          THEN LET next == CHOOSE j \in Range(pending) : j \notin Decided \cup {Target} IN
               /\ cursorId' = next /\ cursorIx' = Pos(pending, next) /\ mover' = "system"
          ELSE UNCHANGED <<cursorId, cursorIx, mover>>
       /\ UNCHANGED <<pending, done, shown, place, aimed, seenAtAim, overlay, origin>>

Next == \/ \E i \in Items : Arrive(i) \/ Leave(i)
        \/ Paint \/ ShiftTab \/ Up \/ Down \/ Open \/ Esc \/ Act
Spec == Init /\ [][Next]_vars

TypeOK == /\ place \in Places /\ overlay \in BOOLEAN /\ origin \in Places
          /\ cursorId \in Items \cup {Gone} /\ aimed \in Items \cup {Gone}
          /\ cursorIx \in Nat /\ seenAtAim \in BOOLEAN /\ mover \in {"user", "system"}

\* Every decision reaches the item the user's own navigation chose.
NoRebind == \A p \in log : p[1] = p[2]
\* That item was on screen when the user's key chose it.
Painted == \A p \in log : p[3]
\* Away from the draft only by the user's keys; an arrival never takes them.
UserMoves == place # "draft" => mover = "user"
=============================================================================
