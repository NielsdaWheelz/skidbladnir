-------------------------- MODULE ManagedTaskFanout ---------------------------
EXTENDS Naturals, Sequences, FiniteSets
CONSTANT Weak
(* Initial owned run 0 can admit children 1 and 2. After run 0 closes, the
   queued return for child 1 opens run 1; run 1 can admit child 3 under the
   same local admission/close rule. Leaf completions may arrive in any order.
   Only one's own run can register an edge. Four denotes no active run/result. *)
Edges == {1, 2, 3}
Owner(c) == IF c = 3 THEN 1 ELSE 0
Blank == [winner |-> 4, edges |-> {}]
VARIABLES running, selected, admitted, closed, frozen, queue, descriptor, remote
vars == <<running, selected, admitted, closed, frozen, queue, descriptor, remote>>
Init ==
    /\ running = 0 /\ selected = {} /\ admitted = {} /\ closed = {}
    /\ frozen = {} /\ queue = <<>> /\ descriptor = Blank /\ remote = Blank

Select(c) ==
    /\ running = Owner(c) /\ c \notin selected /\ selected' = selected \cup {c}
    /\ UNCHANGED <<running, admitted, closed, frozen, queue, descriptor, remote>>
Admit(c) ==
    /\ c \in selected \ admitted
    /\ running = Owner(c) \/ (Weak = "late" /\ c = 3 /\ Owner(c) \in closed)
    /\ admitted' = admitted \cup {c}
    /\ UNCHANGED <<running, selected, closed, frozen, queue, descriptor, remote>>
CloseRun ==
    /\ running # 4 /\ closed' = closed \cup {running}
    /\ frozen' = frozen \cup {c \in admitted : Owner(c) = running}
    /\ running' = 4
    /\ UNCHANGED <<selected, admitted, queue, descriptor, remote>>
QueueReturn(c) ==
    /\ c \in admitted /\ c \notin {queue[n] : n \in 1..Len(queue)}
    /\ queue' = Append(queue, c)
    /\ UNCHANGED <<running, selected, admitted, closed, frozen, descriptor, remote>>
StartNext ==
    /\ running = 4 /\ Cardinality(closed) <= Len(queue)
    /\ running' = queue[Cardinality(closed)]
    /\ UNCHANGED <<selected, admitted, closed, frozen, queue, descriptor, remote>>

Last == IF Len(queue) = 0 THEN 0 ELSE queue[Len(queue)]
Publish ==
    /\ descriptor = Blank /\ 0 \in closed
    /\ \/ admitted \subseteq closed
       \/ Weak = "first" /\ {1, 2} \subseteq admitted /\ 1 \in closed
       \/ Weak = "continuation" /\ admitted = Edges /\ {1, 2} \subseteq closed
    /\ descriptor' = [winner |-> IF Weak = "winner" /\ Len(queue) > 1 THEN queue[1] ELSE Last,
                       edges |-> frozen]
    /\ UNCHANGED <<running, selected, admitted, closed, frozen, queue, remote>>
ReadRemote ==
    /\ remote = Blank
    /\ descriptor # Blank \/ (Weak = "remote" /\ 0 \in closed)
    /\ remote' = IF descriptor # Blank THEN descriptor ELSE [winner |-> 0, edges |-> frozen]
    /\ UNCHANGED <<running, selected, admitted, closed, frozen, queue, descriptor>>

Next == CloseRun \/ StartNext \/ Publish \/ ReadRemote
        \/ (\E c \in Edges : Select(c) \/ Admit(c) \/ QueueReturn(c))
Spec == Init /\ [][Next]_vars /\ WF_vars(Publish) /\ WF_vars(ReadRemote)
AdmissionsClosed == \A c \in admitted : Owner(c) \in closed => c \in frozen
AllJoined == descriptor # Blank => 0 \in closed /\ admitted \subseteq closed /\ descriptor.edges = admitted
LastResult == descriptor # Blank => descriptor.winner = Last
RemoteExact == remote # Blank => remote = descriptor
(* A fair, reachable reader eventually observes a local settled join. A
   provider, child or continuation may remain outstanding indefinitely. *)
Published == (0 \in closed /\ admitted \subseteq closed) ~> (remote # Blank)
=============================================================================
