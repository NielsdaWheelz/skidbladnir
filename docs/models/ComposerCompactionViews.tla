----------------------- MODULE ComposerCompactionViews -----------------------
(* Two views accept pages independently. Key answers are shared; appearance
   retains a view's begun draft even if another view replaces the shared item. *)
CONSTANTS Views, Offers, LocalLatch

VARIABLES page, draft, begun, guarded, answer
vars == <<page, draft, begun, guarded, answer>>
None == "none"

Init == /\ page = [v \in Views |-> None]
        /\ draft = [v \in Views |-> FALSE]
        /\ begun = [v \in Views |-> None]
        /\ guarded = [v \in Views |-> FALSE]
        /\ answer = [item |-> None, keep |-> FALSE, chosen |-> FALSE]

Kept(v) == \/ answer.item # page[v]
           \/ answer.keep
           \/ LocalLatch /\ ~answer.chosen /\ guarded[v]

Arrive(v, item) ==
    /\ page[v] # item
    /\ page' = [page EXCEPT ![v] = item]
    /\ guarded' = [guarded EXCEPT ![v] = draft[v]]
    /\ answer' = IF answer.item = item /\ answer.chosen THEN answer
                 ELSE [item |-> item, keep |-> draft[v] \/ (answer.item = item /\ answer.keep),
                       chosen |-> FALSE]
    /\ UNCHANGED <<draft, begun>>

Withdraw(v) == /\ page[v] # None
               /\ page' = [page EXCEPT ![v] = None]
               /\ UNCHANGED <<draft, begun, guarded, answer>>
Type(v) == /\ ~draft[v]
           /\ draft' = [draft EXCEPT ![v] = TRUE]
           /\ begun' = [begun EXCEPT ![v] = page[v]]
           /\ UNCHANGED <<page, guarded, answer>>
Erase(v) == /\ draft[v]
            /\ draft' = [draft EXCEPT ![v] = FALSE]
            /\ begun' = [begun EXCEPT ![v] = None]
            /\ UNCHANGED <<page, guarded, answer>>
Choose(v) == /\ page[v] # None
             /\ answer' = [item |-> page[v], keep |-> ~Kept(v), chosen |-> TRUE]
             /\ UNCHANGED <<page, draft, begun, guarded>>

Next == \E v \in Views :
    \/ \E item \in Offers : Arrive(v, item)
    \/ Withdraw(v) \/ Type(v) \/ Erase(v) \/ Choose(v)

Spec == Init /\ [][Next]_vars

TypeOK == /\ page \in [Views -> Offers \cup {None}]
          /\ draft \in [Views -> BOOLEAN]
          /\ begun \in [Views -> Offers \cup {None}]
          /\ guarded \in [Views -> BOOLEAN]
          /\ answer \in [item : Offers \cup {None}, keep : BOOLEAN, chosen : BOOLEAN]

Consent == \A v \in Views :
    (page[v] # None /\ draft[v] /\ ~Kept(v))
    => begun[v] = page[v] \/ (answer.item = page[v] /\ answer.chosen)
=============================================================================
