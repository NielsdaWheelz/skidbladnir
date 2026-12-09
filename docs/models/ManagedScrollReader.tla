------------------------------- MODULE ManagedScrollReader -------------------------------
EXTENDS Integers
\* Rows are immutable, unique ordinal witnesses. In the concrete reader an
\* overlapping ordinal requires matching scoped source identity and bytes.
CONSTANT Weak
VARIABLES latest, view, height, issued, pending, transit, badReply, badMove, badLive, badJoin
vars == <<latest, view, height, issued, pending, transit, badReply, badMove, badLive, badJoin>>

Max(a,b) == IF a > b THEN a ELSE b
Min(a,b) == IF a < b THEN a ELSE b
\* Logical rows have unique ordinals. Adjacent rows 3 and 4 share a source anchor.
Head(n) == Max(1,n-3)
Tail == [tag |-> "tail"]
Held(a,b,t) == [tag |-> "held", lo |-> a, hi |-> b, top |-> t]
Live == view.tag = "tail"
Lo == IF Live THEN Head(latest) ELSE view.lo
Hi == IF Live THEN latest ELSE view.hi
Bottom(a,b,h) == Max(a,b-h+1)
Top == IF Live THEN Bottom(Lo,Hi,height) ELSE view.top
Limit == Bottom(Lo,Hi,height)
Restore(r) == IF Weak = "offset" /\ r = 3 THEN 4 ELSE r

Init == /\ latest = 5 /\ view = Tail /\ height = 2
        /\ issued = 0 /\ pending = 0 /\ transit = {}
        /\ badReply = FALSE /\ badMove = FALSE /\ badLive = FALSE /\ badJoin = FALSE

Append == /\ latest < 10 /\ latest' = latest+1
          /\ UNCHANGED <<view,height,issued,pending,transit,badReply,badMove,badLive, badJoin>>

Resize == \E h \in 1..3 :
          /\ height' = h
          /\ view' = IF Live THEN Tail ELSE Held(Lo,Hi,Min(Top,Bottom(Lo,Hi,h)))
          /\ UNCHANGED <<latest,issued,pending,transit,badReply,badMove,badLive, badJoin>>

Up == /\ Top > Lo
      /\ LET next == Restore(Top-1) IN
           /\ view' = Held(Lo,Hi,next) /\ badMove' = (badMove \/ next >= Top)
      /\ pending' = 0
      /\ UNCHANGED <<latest,height,issued,transit,badReply,badLive, badJoin>>

Down == /\ LET join == Top = Limit /\ Hi < latest /\ (Head(latest) <= Hi \/ Weak = "blind")
               hi == IF join THEN latest ELSE Hi
               end == IF Weak = "lastrow" THEN hi ELSE Bottom(Lo,hi,height)
               t == Min(Top+1,end)
           IN /\ view' = IF t = end /\ hi = latest THEN Tail ELSE Held(Lo,hi,t)
              /\ badJoin' = (badJoin \/ (join /\ Head(latest) > Hi))
        /\ pending' = 0
        /\ UNCHANGED <<latest,height,issued,transit,badReply,badMove,badLive>>

GoLive == /\ view' = IF Weak = "resume" /\ Hi # latest THEN view ELSE Tail
          /\ badLive' = (badLive \/ view'.tag # "tail")
          /\ pending' = IF Weak = "orphan" THEN pending ELSE 0
          /\ UNCHANGED <<latest,height,issued,transit,badReply,badMove,badJoin>>

\* At the older seam, ask for the preceding chunk while retaining the current one.
Request == /\ Top = Lo /\ Lo > 1 /\ pending = 0 /\ issued < 2
           /\ pending' = issued+1 /\ issued' = issued+1
           /\ transit' = transit \cup {[id |-> issued+1, lo |-> Lo, hi |-> Hi]}
           /\ view' = Held(Lo,Hi,Top)
           /\ UNCHANGED <<latest,height,badReply,badMove,badLive, badJoin>>

Reply == \E r \in transit :
          /\ LET current == r.id = pending
                 use == current \/ Weak = "late"
                 a == Max(1,r.lo-2)
             IN /\ view' = IF use THEN Held(a,r.hi,Min(r.lo-1,Bottom(a,r.hi,height))) ELSE view
                /\ badReply' = (badReply \/ (use /\ ~current))
                /\ pending' = IF current THEN 0 ELSE pending
          /\ transit' = transit \ {r}
          /\ UNCHANGED <<latest,height,issued,badMove,badLive, badJoin>>

Fail == \E r \in transit :
         /\ transit' = transit \ {r} /\ pending' = IF r.id = pending THEN 0 ELSE pending
         /\ UNCHANGED <<latest,view,height,issued,badReply,badMove,badLive, badJoin>>

Next == Append \/ Resize \/ Up \/ Down \/ GoLive \/ Request \/ Reply \/ Fail
Spec == Init /\ [][Next]_vars /\ WF_vars(Reply \/ Fail)
Settles == \A i \in 1..2 : (pending = i) ~> (pending # i)
Bounds == /\ Lo >= 1 /\ Hi <= latest /\ Lo <= Hi /\ Top \in Lo..Limit
OwnsRead == pending # 0 => ~Live /\ \E r \in transit : r.id = pending /\ r.lo = Lo /\ r.hi = Hi
OnlyCurrent == ~badReply
LocalProgress == ~badMove
LiveOnCommand == ~badLive
VerifiedJoin == ~badJoin
=============================================================================
