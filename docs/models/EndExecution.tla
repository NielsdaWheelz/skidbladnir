----------------------- MODULE EndExecution -----------------------
EXTENDS Naturals
CONSTANT Weak
VARIABLES host, owner, sent, pid, worker, lease, effect, abandoned
v == <<host, owner, sent, pid, worker, lease, effect, abandoned>>
Init == /\ host = "ready" /\ owner = "unseen" /\ sent = FALSE
        /\ pid = 1 /\ worker = TRUE /\ lease = "old" /\ effect = 0
        /\ abandoned = FALSE
Arm == /\ host = "ready" /\ host' = "intent"
       /\ UNCHANGED <<owner,sent,pid,worker,lease,effect,abandoned>>
Send == /\ host = "intent" /\ ~sent /\ sent' = TRUE
        /\ UNCHANGED <<host,owner,pid,worker,lease,effect,abandoned>>
Crash == /\ host = "intent" /\ host' = "unknown"
         /\ UNCHANGED <<owner,sent,pid,worker,lease,effect,abandoned>>
Deliver == /\ sent /\ sent' = FALSE
           /\ owner' = IF owner = "unseen" THEN "accepted" ELSE owner
           /\ UNCHANGED <<host,pid,worker,lease,effect,abandoned>>
Revoke == /\ host = "unknown" /\ owner = "unseen"
          /\ owner' = IF Weak = "empty" THEN owner ELSE "revoked"
          /\ host' = "refused"
          /\ UNCHANGED <<sent,pid,worker,lease,effect,abandoned>>
\* Worker admission/ledger barrier precedes provider contact. It records
\* uncertain unfinished work; it neither waits for it nor claims it finished.
Prepare == /\ owner = "accepted" /\ owner' = "armed" /\ abandoned' = TRUE
           /\ UNCHANGED <<host,sent,pid,worker,lease,effect>>
Stop == /\ owner = "armed" /\ (pid = 1 \/ (Weak = "address" /\ pid = 2))
        /\ effect' = pid /\ pid' = 0 /\ owner' = "witness"
        /\ UNCHANGED <<host,sent,worker,lease,abandoned>>
\* Effect and durable proof can be separated by a crash.
LoseProof == /\ owner = "armed" /\ pid = 1
             /\ effect' = 1 /\ pid' = 0 /\ owner' = "lost"
             /\ UNCHANGED <<host,sent,worker,lease,abandoned>>
ExternalExit == /\ pid = 1 /\ pid' = 0
                /\ UNCHANGED <<host,owner,sent,worker,lease,effect,abandoned>>
ReuseAddress == /\ pid = 0 /\ pid' = 2
                /\ UNCHANGED <<host,owner,sent,worker,lease,effect,abandoned>>
WorkerExit == /\ worker /\ worker' = FALSE
              /\ UNCHANGED <<host,owner,sent,pid,lease,effect,abandoned>>
Finish == /\ host \in {"intent","unknown"} /\ ~worker
          /\ (owner = "witness" \/ Weak = "exit") /\ host' = "closed"
          /\ lease' = "free" /\ UNCHANGED <<owner,sent,pid,worker,effect,abandoned>>
Successor == /\ lease = "free" /\ lease' = "new"
             /\ UNCHANGED <<host,owner,sent,pid,worker,effect,abandoned>>
Next == Arm \/ Send \/ Crash \/ Deliver \/ Revoke \/ Prepare \/ Stop \/ LoseProof
        \/ ExternalExit \/ ReuseAddress \/ WorkerExit \/ Finish \/ Successor
Spec == Init /\ [][Next]_v /\ WF_v(Finish)
HonestClose == host = "closed" => (owner = "witness" /\ effect = 1 /\ ~worker /\ abandoned)
NoLateEffect == host = "refused" => effect = 0
ExactEffect == effect # 2
Exclusive == lease # "old" => (~worker /\ pid # 1)
Accounted == effect # 0 => abandoned
Settles == (host \in {"unknown","intent"} /\ owner = "witness" /\ ~worker) ~> (host = "closed")
===================================================================
