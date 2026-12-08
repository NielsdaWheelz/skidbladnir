------------------------------ MODULE SessionView ------------------------------
EXTENDS FiniteSets, Naturals

CONSTANTS CheckRoute, CheckEpoch, CheckRevision, CheckEnded, CheckReceiptTarget
Hosts == {"a", "b"}
Selected == "a"
None == [host |-> "", route |-> "", epoch |-> "", revision |-> 0, generation |-> 0]

VARIABLES source, pending, shown, proved, hidden
vars == <<source, pending, shown, proved, hidden>>

\* The client captures the enrollment incarnation and the observed host epoch.
\* Epochs and route incarnations are opaque tokens. Only revisions are ordered.
Init ==
    /\ source = [h \in Hosts |-> [online |-> TRUE, route |-> "first",
                                  epoch |-> "first", revision |-> 1, generation |-> 1]]
    /\ pending = {}
    /\ shown = [h \in Hosts |-> None]
    /\ proved = FALSE /\ hidden = 0

Identity(h, page) ==
    /\ page.host = h
    /\ page.route = source[h].route
    /\ page.epoch = source[h].epoch

Advance(h) ==
    /\ source[h].online /\ source[h].revision = 1
    /\ source' = [source EXCEPT ![h].revision = 2]
    /\ UNCHANGED <<pending, shown, proved, hidden>>

ObserveRestart(h) ==
    /\ source[h].online /\ source[h].epoch = "first"
    /\ source' = [source EXCEPT ![h].epoch = "second", ![h].revision = 1]
    /\ UNCHANGED <<pending, shown, proved, hidden>>

LoseRoute(h) ==
    /\ source[h].online /\ source[h].route = "first"
    /\ source' = [source EXCEPT ![h].online = FALSE]
    /\ UNCHANGED <<pending, shown, proved, hidden>>

Reenroll(h) ==
    /\ ~source[h].online
    /\ source' = [source EXCEPT ![h].online = TRUE, ![h].route = "second"]
    /\ UNCHANGED <<pending, shown, proved, hidden>>

Read(h) ==
    LET page == [host |-> h, route |-> source[h].route,
                 epoch |-> source[h].epoch, revision |-> source[h].revision, generation |-> source[h].generation]
    IN /\ source[h].online /\ page \notin pending
       /\ Cardinality(pending) < 2 \* Enough for two reordered replies or a wrong-host delivery.
       /\ pending' = pending \cup {page}
       /\ UNCHANGED <<source, shown, proved, hidden>>

Deliver(h, page) ==
    /\ pending' = pending \ {page}
    /\ UNCHANGED <<source, proved, hidden>>
    /\ IF /\ source[h].online /\ page.host = h
          /\ (~CheckRoute \/ page.route = source[h].route)
          /\ (~CheckEpoch \/ page.epoch = source[h].epoch)
          /\ (~CheckRevision \/ shown[h] = None \/ ~Identity(h, shown[h])
              \/ shown[h].revision <= page.revision)
       THEN shown' = [shown EXCEPT ![h] = page]
       ELSE UNCHANGED shown

(* The successful PUT is sufficient to mask this exact generation, even
   while a pre-close snapshot is outstanding. A later generation can appear
   before the receipt from the first close is delivered. *)
ProveClose ==
    /\ ~proved /\ source[Selected].generation = 1
    /\ source' = [source EXCEPT ![Selected].generation = 0, ![Selected].revision = @ + 1]
    /\ proved' = TRUE
    /\ UNCHANGED <<pending, shown, hidden>>

Replace ==
    /\ proved /\ source[Selected].generation = 0
    /\ source' = [source EXCEPT ![Selected].generation = 2, ![Selected].revision = @ + 1]
    /\ UNCHANGED <<pending, shown, proved, hidden>>

ReadReceipt ==
    /\ proved /\ hidden = 0
    /\ hidden' = IF CheckReceiptTarget \/ shown[Selected].generation = 0
                 THEN 1 ELSE shown[Selected].generation
    /\ UNCHANGED <<source, pending, shown, proved>>

Visible ==
    IF CheckEnded /\ shown[Selected].generation = hidden THEN 0 ELSE shown[Selected].generation

NeverHideSuccessor == hidden # 2
NoClosedRow == hidden = 1 => Visible # 1

Next == ProveClose \/ Replace \/ ReadReceipt
        \/ \E h \in Hosts : Advance(h) \/ ObserveRestart(h) \/ LoseRoute(h) \/ Reenroll(h)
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
