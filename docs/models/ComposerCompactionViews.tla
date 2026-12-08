----------------------- MODULE ComposerCompactionViews -----------------------
(* Two views accept pages independently. Key answers are shared; appearance
   and explicit keep retain the exact local offer even if another view replaces
   the shared item. explicit is a witness of the option+c choice, not state an
   implementation needs to store separately. *)
CONSTANTS Views, Offers, LocalLatch, LocalKeyedKeep

VARIABLES page, draft, begun, guarded, answer, explicit
vars == <<page, draft, begun, guarded, answer, explicit>>
None == "none"

Init == /\ page = [v \in Views |-> None]
        /\ draft = [v \in Views |-> FALSE]
        /\ begun = [v \in Views |-> None]
        /\ guarded = [v \in Views |-> None]
        /\ explicit = [v \in Views |-> None]
        /\ answer = [item |-> None, keep |-> FALSE, chosen |-> FALSE]

Kept(v) == \/ answer.item # page[v]
           \/ answer.keep
           \/ LocalLatch /\ ~answer.chosen /\ guarded[v] = page[v]

Arrive(v, item) ==
    LET keep == draft[v] \/ (LocalKeyedKeep /\ guarded[v] = item) IN
    /\ page[v] # item
    /\ page' = [page EXCEPT ![v] = item]
    /\ guarded' = [guarded EXCEPT ![v] = IF keep THEN item ELSE None]
    /\ explicit' = [explicit EXCEPT ![v] = IF @ = item THEN @ ELSE None]
    /\ answer' = IF answer.item = item /\ answer.chosen THEN answer
                 ELSE [item |-> item, keep |-> keep \/ (answer.item = item /\ answer.keep),
                       chosen |-> FALSE]
    /\ UNCHANGED <<draft, begun>>

Withdraw(v) == /\ page[v] # None
               /\ page' = [page EXCEPT ![v] = None]
               /\ UNCHANGED <<draft, begun, guarded, answer, explicit>>
Type(v) == /\ ~draft[v]
           /\ draft' = [draft EXCEPT ![v] = TRUE]
           /\ begun' = [begun EXCEPT ![v] = page[v]]
           /\ UNCHANGED <<page, guarded, answer, explicit>>
Erase(v) == /\ draft[v]
            /\ draft' = [draft EXCEPT ![v] = FALSE]
            /\ begun' = [begun EXCEPT ![v] = None]
            /\ UNCHANGED <<page, guarded, answer, explicit>>
Choose(v) == /\ page[v] # None
             /\ answer' = [item |-> page[v], keep |-> ~Kept(v), chosen |-> TRUE]
             /\ explicit' = [explicit EXCEPT ![v] = IF Kept(v) THEN None ELSE page[v]]
             /\ guarded' = IF LocalKeyedKeep /\ explicit'[v] # None
                             THEN [guarded EXCEPT ![v] = explicit'[v]] ELSE guarded
             /\ UNCHANGED <<page, draft, begun>>

Next == \E v \in Views :
    \/ \E item \in Offers : Arrive(v, item)
    \/ Withdraw(v) \/ Type(v) \/ Erase(v) \/ Choose(v)

Spec == Init /\ [][Next]_vars

TypeOK == /\ page \in [Views -> Offers \cup {None}]
          /\ draft \in [Views -> BOOLEAN]
          /\ begun \in [Views -> Offers \cup {None}]
          /\ guarded \in [Views -> Offers \cup {None}]
          /\ explicit \in [Views -> Offers \cup {None}]
          /\ answer \in [item : Offers \cup {None}, keep : BOOLEAN, chosen : BOOLEAN]

Consent == \A v \in Views :
    (page[v] # None /\ draft[v] /\ ~Kept(v))
    => begun[v] = page[v] \/ (answer.item = page[v] /\ answer.chosen)
KeyedKeep == \A v \in Views :
    (explicit[v] # None /\ explicit[v] = page[v] /\
     ~(answer.item = page[v] /\ answer.chosen /\ ~answer.keep))
    => Kept(v)
=============================================================================
