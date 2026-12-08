---------------------------- MODULE VisitShortcut ----------------------------
EXTENDS Naturals
CONSTANT Weak

\* Two visit incarnations, two questions. Revisions 2 and 3 each have
\* one child, but different children. The revision stands for the checked
\* family version and complete ordered membership digest at the authority.
Scope(v, rev) == <<v, rev>>
NoScope == <<0, 0>>
\* Only one plan can be confirmed in this bounded run. The effect keys are distinct
\* from each other and from every preview id; label the first "a" by symmetry.
NoReceipt == <<0, "none", "none">>
VARIABLES visit, rev, prefix, number, question, painted, read, consent,
          client, host, conflict, wrongOrigin, earlyConsent, wrongScope, earlyYes
vars == <<visit, rev, prefix, number, question, painted, read, consent, client, host,
          conflict, wrongOrigin, earlyConsent, wrongScope, earlyYes>>

Init ==
    /\ visit = 1 /\ rev = 1 /\ prefix = 0 /\ number = 0
    /\ question = NoScope /\ painted = 0 /\ read = <<0,"none">>
    /\ consent = 0 /\ wrongOrigin = FALSE /\ earlyConsent = FALSE /\ wrongScope = FALSE
    /\ client = [key |-> "none", phase |-> "idle", seen |-> NoReceipt]
    /\ host = [plan |-> 0, key |-> "none", result |-> "empty", effects |-> 0]
    /\ conflict = FALSE /\ earlyYes = FALSE

Begin ==
    /\ prefix = 0 /\ question = NoScope /\ number < 2
    /\ prefix' = visit
    /\ UNCHANGED <<visit, rev, number, question, painted, read, consent, client, host, conflict,
                    wrongOrigin, earlyConsent, wrongScope, earlyYes>>

Disarm ==
    /\ prefix # 0 /\ prefix' = 0
    /\ UNCHANGED <<visit, rev, number, question, painted, read, consent, client, host, conflict,
                    wrongOrigin, earlyConsent, wrongScope, earlyYes>>

\* The retained origin labels the incoming suffix even if the view changed.
\* Only fresh press x invokes preview. d and double-prefix are covered by
\* the real decoder journeys. Neither can invoke the close authority.
Preview ==
    /\ prefix # 0 /\ question = NoScope /\ number < 2
    /\ (prefix = visit \/ Weak = "origin")
    /\ wrongOrigin' = (wrongOrigin \/ prefix # visit)
    /\ earlyYes' = FALSE /\ number' = number + 1 /\ question' = Scope(visit, rev) /\ prefix' = 0
    /\ UNCHANGED <<visit, rev, painted, read, consent, client, host, conflict,
                    earlyConsent, wrongScope>>

Switch ==
    /\ visit = 1 /\ client.phase = "idle" /\ visit' = 2 /\ question' = NoScope /\ painted' = 0
    /\ UNCHANGED <<rev, prefix, number, read, consent, client, host, conflict,
                    wrongOrigin, earlyConsent, wrongScope, earlyYes>>

\* An added child or equal-count replacement may arrive before/after paint
\* or even after consent. Preview itself cannot issue an effect.
ChangeFamily ==
    /\ rev < 3 /\ rev' = rev + 1
    /\ UNCHANGED <<visit, prefix, number, question, painted, read, consent, client, host, conflict,
                    wrongOrigin, earlyConsent, wrongScope, earlyYes>>

Paint ==
    /\ question # NoScope /\ painted # number /\ painted' = number
    /\ UNCHANGED <<visit, rev, prefix, number, question, read, consent, client, host, conflict,
                    wrongOrigin, earlyConsent, wrongScope, earlyYes>>

\* Resize, scroll or refocus replaces the painted question's input grant.
\* An already acquired raw yes can still be waiting for dispatch.
Repaint ==
    /\ question # NoScope /\ painted = number /\ consent = 0 /\ number < 2
    /\ number' = number + 1 /\ painted' = 0
    /\ UNCHANGED <<visit, rev, prefix, question, read, consent, client, host, conflict,
                    wrongOrigin, earlyConsent, wrongScope, earlyYes>>

Acquire(kind) ==
    /\ consent = 0 /\ read[2] = "none" /\ read' = <<painted, kind>>
    /\ earlyYes' = (earlyYes \/ (kind = "legacy" /\ question # NoScope /\ painted # number))
    /\ UNCHANGED <<visit, rev, prefix, number, question, painted, consent, client, host, conflict,
                    wrongOrigin, earlyConsent, wrongScope>>

Dispatch ==
    /\ read[2] # "none" /\ read' = <<0,"none">>
    /\ earlyYes' = (earlyYes \/ (read[2] = "legacy" /\ question # NoScope /\ read[1] # number))
    /\ LET accepted == question # NoScope /\ consent = 0 /\ painted = number
                       /\ (read[1] = number \/ Weak = "read")
                       /\ (read[2] \in {"confirm","legacy"} \/ Weak = "kind")
                       /\ (~earlyYes \/ Weak = "held")
       IN /\ consent' = IF accepted THEN number ELSE consent
          /\ earlyConsent' = (earlyConsent \/ (accepted /\
                  (read[1] # number \/ read[2] \notin {"confirm","legacy"} \/ earlyYes)))
    /\ UNCHANGED <<visit, rev, prefix, number, question, painted, client, host, conflict,
                    wrongOrigin, wrongScope>>

\* A question with a legacy yes observed before paint is unanswerable.
\* Cancel it and use the next question id; repeated raw yes cannot admit it.
\* Cancel an unanswered question, including on blur; its old read may still
\* be delivered after the same target and scope receive a different question.
Cancel ==
    /\ question # NoScope /\ client.phase = "idle" /\ question' = NoScope /\ painted' = 0
    /\ UNCHANGED <<visit, rev, prefix, number, read, consent, client, host, conflict,
                    wrongOrigin, earlyConsent, wrongScope, earlyYes>>

Submit ==
    /\ consent # 0 /\ client.phase = "idle"
    /\ LET ownsQuestion == question # NoScope /\ question[1] = visit /\ painted = consent
       IN /\ (ownsQuestion \/ Weak = "admission")
          /\ client' = [client EXCEPT !.key = "a", !.phase = "sent"]
          /\ wrongOrigin' = (wrongOrigin \/ ~ownsQuestion)
    /\ UNCHANGED <<visit, rev, prefix, number, question, painted, read, consent,
                    host, conflict, earlyConsent, wrongScope, earlyYes>>

Accept ==
    /\ client.phase = "sent" /\ host.key = "none"
    /\ host' = [host EXCEPT !.key = client.key, !.plan = consent, !.result = "accepted"]
    /\ UNCHANGED <<visit, rev, prefix, number, question, painted, read, consent,
                    client, conflict, wrongOrigin, earlyConsent, wrongScope, earlyYes>>

\* Host retains the binding even on scope refusal. The close protocol's
\* fenced prepare/commit and its per-member effects are one decision here.
Settle ==
    /\ host.result = "accepted"
    /\ LET exact == question = Scope(visit, rev)
           apply == exact \/ (Weak = "scope" /\ question[1] = visit /\
                               question[2] > 1 /\ rev > 1)
       IN /\ host' = [host EXCEPT !.result = IF apply THEN "closed" ELSE "changed",
                                   !.effects = IF apply THEN @ + 1 ELSE @]
          /\ wrongScope' = (wrongScope \/ (apply /\ ~exact))
    /\ UNCHANGED <<visit, rev, prefix, number, question, painted, read, consent,
                    client, conflict, wrongOrigin, earlyConsent, earlyYes>>

Settled == host.result \in {"closed","changed"}
Receipt == <<host.plan, host.key, host.result>>
Reply(arrives) ==
    /\ client.phase = "sent" /\ Settled
    /\ client' = IF arrives THEN [client EXCEPT !.phase = "delivered", !.seen = Receipt]
                 ELSE [client EXCEPT !.phase = "lost"]
    /\ UNCHANGED <<visit, rev, prefix, number, question, painted, read, consent,
                    host, conflict, wrongOrigin, earlyConsent, wrongScope, earlyYes>>

\* The old confirm request might be redelivered. Replay returns its saved
\* outcome. The weak variant re-enqueues the accepted operation for effect.
Redeliver ==
    /\ client.phase = "lost" /\ Settled /\ host.key = client.key
    /\ IF Weak = "once"
       THEN /\ host' = [host EXCEPT !.result = "accepted"] /\ UNCHANGED client
       ELSE /\ client' = [client EXCEPT !.phase = "replayed", !.seen = Receipt]
            /\ UNCHANGED host
    /\ UNCHANGED <<visit, rev, prefix, number, question, painted, read, consent,
                    conflict, wrongOrigin, earlyConsent, wrongScope, earlyYes>>

\* An independent request submits another key for the same plan after the
\* first reply was lost. It conflicts even when the original close refused.
OtherKey ==
    /\ client.phase = "lost" /\ Settled /\ ~conflict
    /\ conflict' = TRUE
    /\ host' = IF Weak = "key" THEN [host EXCEPT !.key = "b", !.result = "accepted"]
               ELSE host
    /\ UNCHANGED <<visit, rev, prefix, number, question, painted, read, consent,
                    client, wrongOrigin, earlyConsent, wrongScope, earlyYes>>

Observe(key) ==
    /\ client.phase = "lost" /\ Settled
    /\ (key = host.key \/ Weak = "observe")
    /\ client' = [client EXCEPT !.phase = "observed", !.seen = <<host.plan,key,host.result>>]
    /\ UNCHANGED <<visit, rev, prefix, number, question, painted, read, consent,
                    host, conflict, wrongOrigin, earlyConsent, wrongScope, earlyYes>>

Next == Begin \/ Disarm \/ Preview \/ Switch \/ ChangeFamily \/ Paint \/ Repaint \/ Cancel \/
        Dispatch \/ (\E k \in {"confirm","paste","repeat","legacy"} : Acquire(k)) \/
        Submit \/ Accept \/ Settle \/ (\E arrives \in BOOLEAN : Reply(arrives)) \/
        Redeliver \/ OtherKey \/ (\E key \in {"a","b"} : Observe(key))
Spec == Init /\ [][Next]_vars
OriginBound == ~wrongOrigin
FreshConsent == ~earlyConsent
ScopeBound == ~wrongScope
Once == host.effects <= 1
KeyBound == host.key # "none" => host.key = client.key /\ host.plan = consent
ExactReceipt == client.seen = NoReceipt \/ (Settled /\ client.seen = Receipt)

\* Expected to fail under the strong rules: reach an actual close, lose its
\* reply, reject the other key and observe one effect on the first key.
NoRecoveredClose == ~(client.phase = "observed" /\ host.result = "closed" /\
                      host.effects = 1 /\ client.seen = Receipt /\ conflict)
=============================================================================
