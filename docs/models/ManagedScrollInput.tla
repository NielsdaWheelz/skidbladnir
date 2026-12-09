-------------------------------- MODULE ManagedScrollInput --------------------------------
EXTENDS Integers
CONSTANT Weak
VARIABLES lease, owner, painted, queued, lost, wrong
vars == <<lease,owner,painted,queued,lost,wrong>>
Init == /\ lease = 1 /\ owner = 1 /\ painted = owner /\ queued = 0
        /\ lost = FALSE /\ wrong = FALSE
Acquire == /\ queued = 0 /\ queued' = lease
           /\ UNCHANGED <<lease,owner,painted,lost,wrong>>
Retire == /\ lease = 1 /\ lease' = 2
          /\ UNCHANGED <<owner,painted,queued,lost,wrong>>
Navigate == /\ owner < 3 /\ owner' = owner+1
            /\ UNCHANGED <<lease,painted,queued,lost,wrong>>
Paint == /\ painted' = owner /\ UNCHANGED <<lease,owner,queued,lost,wrong>>
Dispatch == /\ queued # 0
            /\ LET valid == queued = lease /\ painted = owner
                   admitted == (queued = lease \/ Weak = "retired")
                               /\ (painted = owner \/ Weak = "oldframe" \/ (Weak = "barekind" /\ painted % 2 = owner % 2))
                   delivered == admitted /\ Weak # "wrapped"
               IN /\ lost' = (lost \/ (valid /\ ~delivered))
                  /\ wrong' = (wrong \/ (delivered /\ ~valid))
            /\ queued' = 0
            /\ UNCHANGED <<lease,owner,painted>>
Next == Acquire \/ Retire \/ Navigate \/ Paint \/ Dispatch
Spec == Init /\ [][Next]_vars /\ WF_vars(Dispatch)
Settles == (queued # 0) ~> (queued = 0)
DeliveredWhenProcessed == ~lost
OwnerAtDelivery == ~wrong
=============================================================================
