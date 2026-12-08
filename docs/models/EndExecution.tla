----------------------- MODULE EndExecution -----------------------
EXTENDS Naturals
CONSTANT Weak
VARIABLES host, owner, sent, pid, worker, lease, effect, admissionFenced
v == <<host, owner, sent, pid, worker, lease, effect, admissionFenced>>
Init == /\ host = "ready" /\ owner = "unseen" /\ sent = FALSE
        /\ pid = 1 /\ worker = TRUE /\ lease = "old" /\ effect = 0
        /\ admissionFenced = FALSE
Arm == /\ host = "ready" /\ host' = "intent"
       /\ UNCHANGED <<owner,sent,pid,worker,lease,effect,admissionFenced>>
Send == /\ host = "intent" /\ sent' = TRUE /\ host' = "waiting"
        /\ UNCHANGED <<owner,pid,worker,lease,effect,admissionFenced>>
Crash == /\ host \in {"intent","waiting","pending"} /\ host' = "unknown"
         /\ UNCHANGED <<owner,sent,pid,worker,lease,effect,admissionFenced>>
Deliver == /\ sent /\ sent' = FALSE
           /\ owner' = IF owner = "unseen" THEN "accepted" ELSE owner
           /\ UNCHANGED <<host,pid,worker,lease,effect,admissionFenced>>
ObserveAccepted == /\ host \in {"waiting","unknown"}
                   /\ (owner \in {"accepted","armed","draining"} \/ Weak = "pending")
                   /\ host' = "pending"
                   /\ UNCHANGED <<owner,sent,pid,worker,lease,effect,admissionFenced>>
Revoke == /\ host = "unknown" /\ owner = "unseen"
          /\ owner' = IF Weak = "empty" THEN owner ELSE "revoked"
          /\ host' = "refused"
          /\ UNCHANGED <<sent,pid,worker,lease,effect,admissionFenced>>
\* The durable worker fence precedes provider contact. Unfinished inputs
\* remain in custody. This does not assert individual input dispositions.
Prepare == /\ owner = "accepted" /\ owner' = "armed" /\ admissionFenced' = TRUE
           /\ UNCHANGED <<host,sent,pid,worker,lease,effect>>
\* Draining can take any amount of time. Neither a timeout nor an observation
\* causes a process effect. The original owner alone records actual exit.
Drain == /\ owner = "armed" /\ owner' = "draining"
         /\ UNCHANGED <<host,sent,pid,worker,lease,effect,admissionFenced>>
Stop == /\ owner = "draining" /\ (pid = 1 \/ (Weak = "address" /\ pid = 2))
        /\ effect' = pid /\ pid' = 0 /\ owner' = "witness"
        /\ UNCHANGED <<host,sent,worker,lease,admissionFenced>>
\* Effect and durable proof can be separated by a crash.
LoseProof == /\ owner = "draining" /\ pid = 1
             /\ effect' = 1 /\ pid' = 0 /\ owner' = "lost"
             /\ UNCHANGED <<host,sent,worker,lease,admissionFenced>>
ObserveLostProof == /\ host \in {"waiting","pending"} /\ owner = "lost" /\ ~worker
                    /\ host' = "unknown"
                    /\ UNCHANGED <<owner,sent,pid,worker,lease,effect,admissionFenced>>
ExternalExit == /\ pid = 1 /\ pid' = 0
                /\ UNCHANGED <<host,owner,sent,worker,lease,effect,admissionFenced>>
ReuseAddress == /\ pid = 0 /\ pid' = 2
                /\ UNCHANGED <<host,owner,sent,worker,lease,effect,admissionFenced>>
WorkerExit == /\ worker /\ worker' = FALSE
              /\ UNCHANGED <<host,owner,sent,pid,lease,effect,admissionFenced>>
Finish == /\ host \in {"waiting","unknown","pending"} /\ ~worker
          /\ (owner = "witness" \/ Weak = "exit") /\ host' = "closed"
          /\ lease' = "free" /\ UNCHANGED <<owner,sent,pid,worker,effect,admissionFenced>>
Successor == /\ lease = "free" /\ lease' = "new"
             /\ UNCHANGED <<host,owner,sent,pid,worker,effect,admissionFenced>>
Next == Arm \/ Send \/ Crash \/ Deliver \/ ObserveAccepted \/ Revoke \/ Prepare \/ Drain \/ Stop \/ LoseProof
        \/ ObserveLostProof \/ ExternalExit \/ ReuseAddress \/ WorkerExit \/ Finish \/ Successor
Spec == Init /\ [][Next]_v /\ WF_v(Finish) /\ WF_v(ObserveLostProof)
HonestClose == host = "closed" => (owner = "witness" /\ effect = 1 /\ ~worker /\ admissionFenced)
NoLateEffect == host = "refused" => effect = 0
ExactEffect == effect # 2
Exclusive == lease # "old" => (~worker /\ pid # 1)
FencedBeforeEffect == effect # 0 => admissionFenced
HonestPending == host = "pending" =>
    /\ owner \in {"accepted","armed","draining","witness","lost"}
    /\ lease = "old"
Settles == (host \in {"waiting","unknown","pending"} /\ owner = "witness" /\ ~worker) ~> (host = "closed")
ReportsLoss == (host \in {"waiting","pending"} /\ owner = "lost" /\ ~worker) ~> (host = "unknown")
===================================================================
