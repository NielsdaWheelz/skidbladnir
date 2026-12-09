--------------------------- MODULE ManagedScrollFold ---------------------------
EXTENDS Integers
CONSTANT Weak
VARIABLES needed, gates, lease, raw, phase, target, asked, got
vars == <<needed, gates, lease, raw, phase, target, asked, got>>

\* Four ordered pages of a single witnessed cursor chain. 1 and 4 are raw
\* bookends. An interior page may paint a row or contain an indispensable
\* fragment. A replayed interior page can return to its original bookend.
\* An independently joined snapshot need not have that backlink ("mixed").
Pages == 1..4
Bookends == {1,4}
Edges == {<<1,2>>, <<2,1>>, <<2,3>>, <<3,2>>, <<3,4>>, <<4,3>>}
Init == /\ needed \in SUBSET {2,3} /\ gates \in SUBSET Edges
        /\ (Weak = "mixed" \/ {<<2,1>>, <<3,4>>} \subseteq gates)
        /\ lease \in {"valid","expired"} /\ raw = Pages /\ phase = "closed"
        /\ target = 0 /\ asked = 0 /\ got = 0
Older(p) == <<p,p-1>> \in gates
Newer(p) == <<p,p+1>> \in gates

Compact == \E p \in (raw \ Bookends) :
             /\ phase = "closed" /\ (p \notin needed \/ Weak = "visible")
             /\ ((Older(p+1) /\ Older(p)) \/ Weak = "older")
             /\ ((Newer(p-1) /\ Newer(p)) \/ Weak = "newer")
             /\ raw' = raw \ {p}
             /\ UNCHANGED <<needed,gates,lease,phase,target,asked,got>>

Between(a,b) == IF a <= b THEN a..b ELSE b..a
Open == \E heading \in raw, destination \in Pages :
          /\ phase = "closed" /\ Pages \ raw # {}
          /\ raw' = {p \in raw : Between(p,heading) \subseteq raw}
          /\ target' = destination /\ phase' = "reading"
          /\ UNCHANGED <<needed,gates,lease,asked,got>>

Read == \E p \in raw, n \in Pages :
          /\ phase = "reading" /\ target \notin raw /\ n \notin raw
          /\ ((n = p-1 /\ target <= n /\ Older(p)) \/
              (n = p+1 /\ target >= n /\ Newer(p)))
          /\ asked' = n
          /\ IF lease = "expired"
                THEN /\ phase' = "expired" /\ got' = 0 /\ UNCHANGED raw
                ELSE /\ phase' = "reading" /\ got' = IF Weak = "skip" THEN p ELSE n
                     /\ raw' = raw \cup {got'}
          /\ UNCHANGED <<needed,gates,lease,target>>

Next == Compact \/ Open \/ Read
Spec == Init /\ [][Next]_vars /\ WF_vars(Read)

RawCustody == phase = "closed" => Bookends \cup needed \subseteq raw
ReturnGates == phase = "closed" =>
                 \A p \in Pages \ raw : Older(p+1) /\ Older(p) /\ Newer(p-1) /\ Newer(p)
Contiguous == phase # "closed" => \A a,b \in raw : Between(a,b) \subseteq raw
Exact == IF phase = "expired" THEN got = 0 /\ lease = "expired" ELSE got = asked
Reach == phase = "reading" ~> (target \in raw \/ phase = "expired")
=============================================================================
