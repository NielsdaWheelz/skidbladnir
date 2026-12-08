------------------------------ MODULE SessionView ------------------------------
EXTENDS FiniteSets, Naturals

CONSTANTS CheckRoute, CheckEpoch, CheckRevision
Hosts == {"a", "b"}
None == [host |-> "", route |-> "", epoch |-> "", revision |-> 0]

VARIABLES source, pending, shown
vars == <<source, pending, shown>>

\* The client captures the enrollment incarnation and the observed host epoch.
\* Epochs and route incarnations are opaque tokens. Only revisions are ordered.
Init ==
    /\ source = [h \in Hosts |-> [online |-> TRUE, route |-> "first",
                                  epoch |-> "first", revision |-> 1]]
    /\ pending = {}
    /\ shown = [h \in Hosts |-> None]

Identity(h, page) ==
    /\ page.host = h
    /\ page.route = source[h].route
    /\ page.epoch = source[h].epoch

Advance(h) ==
    /\ source[h].online /\ source[h].revision = 1
    /\ source' = [source EXCEPT ![h].revision = 2]
    /\ UNCHANGED <<pending, shown>>

ObserveRestart(h) ==
    /\ source[h].online /\ source[h].epoch = "first"
    /\ source' = [source EXCEPT ![h].epoch = "second", ![h].revision = 1]
    /\ UNCHANGED <<pending, shown>>

LoseRoute(h) ==
    /\ source[h].online /\ source[h].route = "first"
    /\ source' = [source EXCEPT ![h].online = FALSE]
    /\ UNCHANGED <<pending, shown>>

Reenroll(h) ==
    /\ ~source[h].online
    /\ source' = [source EXCEPT ![h].online = TRUE, ![h].route = "second"]
    /\ UNCHANGED <<pending, shown>>

Read(h) ==
    LET page == [host |-> h, route |-> source[h].route,
                 epoch |-> source[h].epoch, revision |-> source[h].revision]
    IN /\ source[h].online /\ page \notin pending
       /\ Cardinality({p \in pending : p.host = h}) < 2
       /\ pending' = pending \cup {page}
       /\ UNCHANGED <<source, shown>>

Deliver(h, page) ==
    /\ pending' = pending \ {page}
    /\ UNCHANGED source
    /\ IF /\ source[h].online /\ page.host = h
          /\ (~CheckRoute \/ page.route = source[h].route)
          /\ (~CheckEpoch \/ page.epoch = source[h].epoch)
          /\ (~CheckRevision \/ shown[h] = None \/ ~Identity(h, shown[h])
              \/ shown[h].revision <= page.revision)
       THEN shown' = [shown EXCEPT ![h] = page]
       ELSE UNCHANGED shown

Next == \E h \in Hosts : Advance(h) \/ ObserveRestart(h) \/ LoseRoute(h) \/ Reenroll(h)
                         \/ Read(h) \/ (\E page \in pending : Deliver(h, page))
Spec == Init /\ [][Next]_vars

Publication == \A h \in Hosts : shown'[h] # shown[h] =>
    (source[h].online /\ Identity(h, shown'[h]))
Order == \A h \in Hosts : shown'[h] # shown[h] /\ shown[h] # None
    /\ shown'[h].route = shown[h].route /\ shown'[h].epoch = shown[h].epoch =>
    shown'[h].revision >= shown[h].revision

PublicationFenced == [][Publication]_vars
RevisionMonotone == [][Order]_vars
===============================================================================
