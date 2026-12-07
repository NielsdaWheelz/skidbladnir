------------------------------ MODULE SavedChatPage ---------------------------
EXTENDS Naturals, FiniteSets
\* One public alias, its obsolete segment, a healthy sibling, and an occurrence
\* whose canonical metadata belongs elsewhere. Discovery is arbitrarily ordered.
Physical == {"old-a", "a", "b", "old-c"}
Thread(p) == CASE p \in {"old-a","a"} -> "a" [] p = "b" -> "b" [] OTHER -> "c"
Current(i) == CASE i = "a" -> "a" [] i = "b" -> "b" [] OTHER -> "foreign-c"
Public(i) == IF i = "a" THEN "app-a" ELSE i
Eligible(seen, closed) ==
  {Public(Thread(p)) : p \in {s \in seen : s = Current(Thread(s)) /\ (~closed \/ Thread(s) # "a")}}
\* a is newer than b, and exactly one public row fits on this model's page.
First(ids) == IF "app-a" \in ids THEN {"app-a"} ELSE ids
VARIABLES generation, closed, work, jobClosed, seen, read, displayed, cursor, published, evidence
vars == <<generation,closed,work,jobClosed,seen,read,displayed,cursor,published,evidence>>
Init == /\ generation = 1 /\ closed = FALSE /\ work = 0 /\ jobClosed = FALSE
        /\ seen = {} /\ read = FALSE /\ displayed = {} /\ cursor = FALSE
        /\ published = 0 /\ evidence = {}
Start == /\ work = 0 /\ work' = generation /\ jobClosed' = closed
         /\ seen' = {} /\ read' = TRUE
         /\ UNCHANGED <<generation,closed,displayed,cursor,published,evidence>>
Discover(p) == /\ read /\ p \notin seen /\ seen' = seen \cup {p}
               /\ UNCHANGED <<generation,closed,work,jobClosed,read,displayed,cursor,published,evidence>>
Toggle == /\ generation < 3 /\ generation' = generation+1 /\ closed' = ~closed
          /\ displayed' = {} /\ cursor' = FALSE /\ published' = 0 /\ evidence' = {}
          /\ UNCHANGED <<work,jobClosed,seen,read>>
Finish == /\ read /\ read' = FALSE /\ work' = 0
          /\ IF work = generation
                THEN LET ids == Eligible(seen,jobClosed) IN
                     /\ displayed' = First(ids) /\ evidence' = seen /\ published' = work
                     /\ cursor' = (seen = Physical /\ Cardinality(ids) > 1)
                ELSE UNCHANGED <<displayed,cursor,published,evidence>>
          /\ UNCHANGED <<generation,closed,jobClosed,seen>>
Next == Start \/ Toggle \/ Finish \/ (\E p \in Physical : Discover(p))
Spec == Init /\ [][Next]_vars
Scope == displayed \subseteq {"app-a","b"} /\ Cardinality(displayed) <= 1
Binding == /\ ("app-a" \in displayed => "a" \in evidence /\ ~closed)
           /\ ("b" \in displayed => "b" \in evidence)
Cursor == cursor => evidence = Physical /\ displayed = {"app-a"} /\ ~closed
Fresh == published \in {0, generation} /\ (published = 0 => displayed = {} /\ ~cursor)
=============================================================================
