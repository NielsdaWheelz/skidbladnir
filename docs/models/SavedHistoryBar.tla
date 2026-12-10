---- MODULE SavedHistoryBar ----
EXTENDS Naturals
CONSTANT Weak
VARIABLES rows, chosen, page, question, paint, sent, shown, opens
vars == <<rows, chosen, page, question, paint, sent, shown, opens>>
Rows == {"a", "b"}
Pages == Rows \X (1..2)
Empty == [rows |-> {}, a |-> 0, b |-> 0]
NoPage == <<"none", 0>>
Snapshot(selection) == [rows |-> selection, a |-> IF "a" \in selection THEN rows.a ELSE 0,
                        b |-> IF "b" \in selection THEN rows.b ELSE 0]
Init == /\ rows = [a |-> 1, b |-> 1] /\ chosen \in Rows /\ page = NoPage
        /\ question = Empty /\ paint = Empty /\ sent = Empty /\ shown = NoPage /\ opens = 0
Open == /\ page = NoPage /\ opens < 2 /\ opens' = opens + 1
        /\ page' = <<chosen, opens'>> /\ question' = Empty /\ paint' = Empty
        /\ UNCHANGED <<rows, chosen, sent, shown>>
Leave == /\ page # NoPage /\ page' = NoPage /\ shown' = NoPage
         /\ UNCHANGED <<rows, chosen, question, paint, sent, opens>>
Choose(slot) == /\ page = NoPage /\ question = Empty /\ chosen' = slot
                /\ UNCHANGED <<rows, page, question, paint, sent, shown, opens>>
PreviewReply(owner) == /\ owner[2] <= opens /\ (page = owner \/ Weak = "late preview")
                       /\ shown' = owner
                       /\ UNCHANGED <<rows, chosen, page, question, paint, sent, opens>>
Ask(selection) == /\ page = NoPage /\ question = Empty /\ sent = Empty
                  /\ question' = Snapshot(selection) /\ paint' = Empty
                  /\ UNCHANGED <<rows, chosen, page, sent, shown, opens>>
Paint == /\ question # Empty /\ paint' = question
         /\ UNCHANGED <<rows, chosen, page, question, sent, shown, opens>>
Advance(slot) == /\ rows[slot] = 1 /\ rows' = [rows EXCEPT ![slot] = 2]
                 /\ question' = IF slot \in question.rows /\ Weak # "stale" THEN Empty ELSE question
                 /\ UNCHANGED <<chosen, page, paint, sent, shown, opens>>
Delete == /\ page = NoPage /\ question # Empty /\ sent = Empty
          /\ (paint = question \/ Weak = "early")
          /\ (question = Snapshot(question.rows) \/ Weak = "stale")
          /\ sent' = question /\ question' = Empty /\ paint' = Empty
          /\ UNCHANGED <<rows, chosen, page, shown, opens>>
Next == Open \/ Leave \/ Paint \/ Delete
     \/ (\E r \in Rows : Choose(r) \/ Advance(r))
     \/ (\E pageID \in Pages : PreviewReply(pageID))
     \/ (\E s \in (SUBSET Rows) \ {{}} : Ask(s))
Spec == Init /\ [][Next]_vars
PreviewOwned == shown = NoPage \/ shown = page
PaintedOnce == [][Delete => (paint = question /\ sent = Empty)]_vars
ExactDelete == [][Delete => sent' = Snapshot(question.rows)]_vars
NeverDeletes == sent = Empty
====
