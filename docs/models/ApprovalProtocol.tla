--------------------------- MODULE ApprovalProtocol ---------------------------
(* One worker owns every native approval. A handle names its writer binding
   and native id; codex reuses native ids on a new connection. A client may
   answer from a stale view, race another client, lose a reply, observe, and
   answer again. The worker journals every action it sees, journals before
   any native write, and a receipt never claims less than the provider may
   have heard. A provider rebind or worker crash ends the old binding. *)
EXTENDS Naturals, FiniteSets
CONSTANTS Bindings, Nids, Actions,
          BindInHandle, CloseOnRebind, VoidOnObserve, JournalBeforeWrite

Nobody == <<0, "none">>
NoEntry == [req |-> Nobody, meant |-> Nobody, st |-> "absent"]
Handles == (1..Bindings) \X Nids
\* Journal states that hold a request: the action won it.
Won == {"recorded", "writing", "responded", "closed", "unknown"}
Entries == [req : Handles \cup {Nobody}, meant : Handles \cup {Nobody},
            st : Won \cup {"refused", "void"}]

VARIABLES bound, state, journal, seen, responses, abandoned
vars == <<bound, state, journal, seen, responses, abandoned>>

Init == /\ bound = 1
        /\ state = [h \in Handles |-> "absent"]
        /\ journal = [a \in Actions |-> NoEntry]
        /\ seen = {}
        /\ responses = {}
        /\ abandoned = {}

Raise(h) == /\ h[1] = bound /\ state[h] = "absent"
            /\ state' = [state EXCEPT ![h] = "pending"]
            /\ seen' = seen \cup {h}
            /\ UNCHANGED <<bound, journal, responses, abandoned>>

\* The worker resolves the handle the client names. Without the binding it
\* can only look the native id up on the current connection.
Target(h) == IF BindInHandle THEN h ELSE <<bound, h[2]>>

\* An action reaches the worker at most once, at any time after its client
\* sent it. It wins a pending request of the current binding or is refused;
\* either outcome is journaled.
Submit(a, h) == /\ h \in seen /\ journal[a].st = "absent"
                /\ LET t == Target(h) IN
                   IF t[1] = bound /\ state[t] = "pending"
                   THEN /\ journal' = [journal EXCEPT ![a] = [req |-> t, meant |-> h, st |-> "recorded"]]
                        /\ state' = [state EXCEPT ![t] = "answered"]
                   ELSE /\ journal' = [journal EXCEPT ![a] = [req |-> t, meant |-> h, st |-> "refused"]]
                        /\ UNCHANGED state
                /\ UNCHANGED <<bound, seen, responses, abandoned>>

\* A client that lost its reply observes the action. If the worker never saw
\* it, the client gives up on it and may answer again with a new action.
Observe(a) == /\ journal[a].st = "absent" /\ a \notin abandoned
              /\ abandoned' = abandoned \cup {a}
              /\ journal' = IF VoidOnObserve THEN [journal EXCEPT ![a].st = "void"] ELSE journal
              /\ UNCHANGED <<bound, state, seen, responses>>

\* The native write. The provider hears the response at this step.
Write(a) == /\ journal[a].st = "recorded"
            /\ LET h == journal[a].req IN
               /\ h[1] = bound /\ state[h] = "answered"
               /\ responses' = responses \cup {[req |-> h, act |-> a]}
               /\ state' = [state EXCEPT ![h] = "responded"]
               /\ journal' = IF JournalBeforeWrite THEN [journal EXCEPT ![a].st = "writing"] ELSE journal
            /\ UNCHANGED <<bound, seen, abandoned>>

\* The write returned; a crash or rebind may come first.
Ack(a) == /\ journal[a].st \in {"recorded", "writing"}
          /\ \E x \in responses : x.act = a
          /\ journal' = [journal EXCEPT ![a].st = "responded"]
          /\ UNCHANGED <<bound, state, seen, responses, abandoned>>

\* An entry whose request is gone: unwritten answers close, and an answer
\* that may have been written says so.
Settle(j, gone) == IF j.req \in gone
                   THEN CASE j.st = "recorded" -> [j EXCEPT !.st = "closed"]
                          [] j.st = "writing" -> [j EXCEPT !.st = "unknown"]
                          [] OTHER -> j
                   ELSE j

Withdraw(h) == /\ h[1] = bound /\ state[h] \in {"pending", "answered"}
               /\ state' = [state EXCEPT ![h] = "withdrawn"]
               /\ journal' = [a \in Actions |-> Settle(journal[a], {h})]
               /\ UNCHANGED <<bound, seen, responses, abandoned>>

Rebind == /\ bound < Bindings
          /\ LET old == {h \in Handles : h[1] = bound} IN
             /\ state' = [h \in Handles |-> IF h \in old /\ state[h] \in {"pending", "answered"}
                                             THEN "withdrawn" ELSE state[h]]
             /\ journal' = IF CloseOnRebind
                           THEN [a \in Actions |-> Settle(journal[a], old)]
                           ELSE journal
          /\ bound' = bound + 1
          /\ UNCHANGED <<seen, responses, abandoned>>

Next == \/ \E h \in Handles : Raise(h) \/ Withdraw(h)
        \/ \E a \in Actions, h \in Handles : Submit(a, h)
        \/ \E a \in Actions : Observe(a) \/ Write(a) \/ Ack(a)
        \/ Rebind
Spec == Init /\ [][Next]_vars /\ \A a \in Actions : WF_vars(Write(a)) /\ WF_vars(Ack(a))

TypeOK == /\ bound \in 1..Bindings
          /\ state \in [Handles -> {"absent", "pending", "answered", "responded", "withdrawn"}]
          /\ journal \in [Actions -> {NoEntry} \cup Entries]
          /\ seen \subseteq Handles
          /\ responses \subseteq [req : Handles, act : Actions]
          /\ abandoned \subseteq Actions

\* An answer only ever wins the request its client named. With the binding
\* in the handle this holds by construction; NidOnlyWeak shows why it must.
ExactRequest == \A a \in Actions : journal[a].st \in Won => journal[a].req = journal[a].meant
\* One action wins a request, and the provider hears at most one response.
OneWinner == \A h \in Handles : Cardinality({a \in Actions : journal[a].req = h /\ journal[a].st \in Won}) <= 1
OneResponse == \A h \in Handles : Cardinality({x \in responses : x.req = h}) <= 1
\* A withdrawn request never receives a response.
NoLateResponse == \A x \in responses : state[x.req] = "responded" /\ journal[x.act].req = x.req
\* An action its client gave up on never wins later.
NoGhostWin == \A a \in abandoned : journal[a].st \notin Won
\* "closed" promises the provider heard nothing.
Honest == \A a \in Actions : journal[a].st = "closed" => \A x \in responses : x.act # a
\* Every answer that won settles.
Settles == \A a \in Actions : (journal[a].st \in {"recorded", "writing"}) ~>
                              (journal[a].st \in {"responded", "closed", "unknown"})
=============================================================================
