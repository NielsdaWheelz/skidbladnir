--------------------------- MODULE ManagedTaskJoin ----------------------------
EXTENDS Naturals, Sequences, FiniteSets
CONSTANT Weak
(* A possible root -> child -> grandchild. An opened edge is the owner's
   durable admission, including a child whose provider has not started.
   queued, running and returned contain CHILD ids: each names that child's
   unique return input and its exact continuing turn in the parent. *)
Tasks == 1..3
Edges == {2, 3}
Parent(c) == c - 1
Children(t) == {c \in Edges : c = t + 1}
VARIABLES opened, selected, lateAdmission, ownEnd, sealed, queued, running, returned, other,
          follow
join == <<opened, selected, lateAdmission, ownEnd, sealed, queued, running, returned, other>>
vars == <<join, follow>>
Init ==
    /\ opened = {1} /\ selected = {} /\ lateAdmission = FALSE /\ ownEnd = {} /\ sealed = {}
    /\ queued = {} /\ running = {} /\ returned = {} /\ other = {}
    /\ follow = [p \in {1, 2} |-> <<>>]

Select(c) ==
    /\ Parent(c) \in opened \ ownEnd /\ c \notin selected
    /\ selected' = selected \cup {c}
    /\ UNCHANGED <<lateAdmission, opened, ownEnd, sealed, queued, running, returned, other, follow>>
Admit(c) ==
    /\ c \in selected \ opened /\ (Parent(c) \notin ownEnd \/ Weak = "admission")
    /\ opened' = opened \cup {c}
    /\ lateAdmission' = (lateAdmission \/ Parent(c) \in ownEnd)
    /\ UNCHANGED <<selected, ownEnd, sealed, queued, running, returned, other, follow>>
Finish(t) ==
    /\ t \in opened \ ownEnd /\ ownEnd' = ownEnd \cup {t}
    /\ UNCHANGED <<lateAdmission, opened, selected, sealed, queued, running, returned, other, follow>>
Seal(t) ==
    /\ t \in ownEnd \ sealed
    /\ LET children == Children(t) \cap opened
       IN \/ children \subseteq returned
          \/ Weak = "queued" /\ children \subseteq queued
          \/ Weak = "other" /\ t \in other /\ children \subseteq queued
          \/ Weak = "shallow" /\ t = 1 /\ 3 \in opened /\ children \subseteq ownEnd
    /\ sealed' = sealed \cup {t}
    /\ UNCHANGED <<lateAdmission, opened, selected, ownEnd, queued, running, returned, other, follow>>

Queue(c) ==
    /\ c \in sealed \ queued /\ queued' = queued \cup {c}
    /\ UNCHANGED <<lateAdmission, opened, selected, ownEnd, sealed, running, returned, other, follow>>
StartContinuation(c) ==
    /\ c \in queued \ running /\ running' = running \cup {c}
    /\ UNCHANGED <<lateAdmission, opened, selected, ownEnd, sealed, queued, returned, other, follow>>
EndContinuation(c) ==
    /\ c \in running \ returned /\ returned' = returned \cup {c}
    /\ UNCHANGED <<lateAdmission, opened, selected, ownEnd, sealed, queued, running, other, follow>>
UnrelatedTurn(t) ==
    /\ Children(t) \cap queued # {} /\ t \notin other /\ other' = other \cup {t}
    /\ UNCHANGED <<lateAdmission, opened, selected, ownEnd, sealed, queued, running, returned, follow>>

(* Both callers can send to the worker of settled task 2. Only its recorded
   parent gets a fresh task. Zero denotes ordinary input, with no task id.
   follow records observations of the same request key, including after a lost
   response. It does not model delivery or receipt of the ordinary input. *)
Ids(p) == {follow[p][n] : n \in 1..Len(follow[p])}
Follow(p) ==
    /\ 2 \in sealed /\ Len(follow[p]) < 2
    /\ LET id == CASE p # Parent(2) /\ Weak # "owner" -> 0
                   [] Len(follow[p]) > 0 /\ Weak # "retry" -> follow[p][1]
                   [] OTHER -> 4 + Cardinality(Ids(p))
       IN follow' = [follow EXCEPT ![p] = Append(@, id)]
    /\ UNCHANGED join

Next == (\E t \in Tasks : Finish(t) \/ Seal(t) \/ UnrelatedTurn(t))
        \/ (\E c \in Edges : Select(c) \/ Admit(c) \/ Queue(c)
                              \/ StartContinuation(c) \/ EndContinuation(c))
        \/ (\E p \in {1, 2} : Follow(p))
Spec == Init /\ [][Next]_vars /\ (\A t \in Tasks : WF_vars(Seal(t)))
(* Contacting the provider and executing a turn have no fairness assumption.
   Own turn end closes admissions. A fair owner publishes once every admitted
   child's exact return has ended; an empty child set qualifies immediately. *)
AdmissionClosed == ~lateAdmission
JoinClosed == \A t \in sealed : Children(t) \cap opened \subseteq returned
NestedClosed == 1 \in sealed /\ 3 \in opened => 3 \in returned
OwnerOnly == \A p \in {1, 2} : IF p = Parent(2) THEN 0 \notin Ids(p) ELSE Ids(p) \subseteq {0}
FreshFollow == Cardinality(Ids(Parent(2))) <= 1 /\ Ids(Parent(2)) \cap Tasks = {}
Publish == \A t \in Tasks : (t \in ownEnd /\ (Children(t) \cap opened) \subseteq returned) ~> (t \in sealed)
=============================================================================
