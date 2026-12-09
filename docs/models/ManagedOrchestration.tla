------------------------- MODULE ManagedOrchestration -------------------------
EXTENDS Naturals, Sequences, FiniteSets
CONSTANT Weak
(*
One operation key. Two callers supply different immutable requests for it.
The winner reserves against writer epoch 1 and asks the originating parent for
one return. An independent live turn can succeed the requested turn. Rotation
changes the writer. A crash loses an unobserved provider reply. "contacts" and
"notices" count effects at their receivers. The steer variant models writer
binding; turn exclusivity and native stop atomicity are in ManagedInputScope.
*)
Callers == {1, 2}
VARIABLES owner, admitted, phase, epoch, claimEpoch, mode, matchingScope, contacts, current, ended, waited,
          stop, stopped, focus, notices, returned, crashed
vars == <<owner, admitted, phase, epoch, claimEpoch, mode, matchingScope, contacts, current, ended, waited,
          stop, stopped, focus, notices, returned, crashed>>
Init ==
    /\ owner = 0 /\ admitted = {} /\ phase = "absent" /\ epoch = 1
    /\ claimEpoch = 0 /\ mode \in {"steer", "independent"} /\ matchingScope \in BOOLEAN
    /\ contacts = <<>> /\ current = "idle" /\ ended = FALSE /\ waited = FALSE
    /\ stop = "none" /\ stopped = <<0, "none">> /\ focus = 0
    /\ notices = <<>> /\ returned = FALSE /\ crashed = FALSE

Submit(c) ==
    /\ owner = 0 \/ owner = c \/ Weak = "collision"
    /\ owner' = IF owner = 0 THEN c ELSE owner
    /\ admitted' = admitted \cup {c}
    /\ phase' = IF owner = 0 THEN "reserved" ELSE phase
    /\ focus' = IF owner = 0 THEN c ELSE focus
    /\ UNCHANGED <<claimEpoch, mode, matchingScope, epoch, contacts, current, ended, waited, stop, stopped,
                   notices, returned, crashed>>

(* Queue custody is positively established before any dispatch claim. An
   independent entry can transfer to the replacement only after it proves
   the same conversation, account, policy and authority (matchingScope). *)
Queue ==
    /\ mode = "independent" /\ epoch = 1
    /\ phase = "reserved" \/ (Weak = "queueReplay" /\ phase = "unknown")
    /\ phase' = "queued"
    /\ UNCHANGED <<claimEpoch, mode, matchingScope, owner, admitted, epoch, contacts,
                   current, ended, waited, stop, stopped, focus, notices, returned, crashed>>
MayClaim == epoch = 1 \/ (phase = "queued" /\ mode = "independent" /\ (matchingScope \/ Weak = "wrongScope"))
Claim ==
    /\ phase = "queued" \/ (mode = "steer" /\ phase = "reserved")
       \/ (Weak = "resend" /\ phase = "unknown")
    /\ MayClaim /\ (claimEpoch = 0 \/ Weak = "resend")
    /\ phase' = "claimed" /\ claimEpoch' = epoch
    /\ UNCHANGED <<mode, matchingScope, owner, admitted, epoch, contacts, current, ended,
                   waited, stop, stopped, focus, notices, returned, crashed>>
AbortStale ==
    /\ phase \in {"reserved", "queued"} /\ ~MayClaim /\ claimEpoch = 0
    /\ phase' = "refused"
    /\ UNCHANGED <<claimEpoch, mode, matchingScope, owner, admitted, epoch, contacts,
                   current, ended, waited, stop, stopped, focus, notices, returned, crashed>>
LostClaim ==
    /\ phase = "claimed" /\ epoch # claimEpoch /\ phase' = "unknown"
    /\ UNCHANGED <<claimEpoch, mode, matchingScope, owner, admitted, epoch, contacts,
                   current, ended, waited, stop, stopped, focus, notices, returned, crashed>>
(* Optional authoritative negative proof. No fairness: silence can leave the
   claim unknown indefinitely. ObserveReceipt models surviving positive proof. *)
ObserveAbsence ==
    /\ phase = "unknown" /\ epoch # claimEpoch
    /\ Len(contacts) = 0 \/ Weak = "noProof"
    /\ phase' = "refused"
    /\ UNCHANGED <<claimEpoch, mode, matchingScope, owner, admitted, epoch, contacts,
                   current, ended, waited, stop, stopped, focus, notices, returned, crashed>>
Contact ==
    /\ phase = "claimed" /\ Len(contacts) < 2
    /\ epoch = claimEpoch \/ Weak = "epoch"
    /\ phase' = "contacted" /\ contacts' = Append(contacts, epoch)
    /\ current' = "target"
    /\ UNCHANGED <<claimEpoch, mode, matchingScope, owner, admitted, epoch, ended, waited, stop, stopped,
                   focus, notices, returned, crashed>>
Rotate ==
    /\ epoch = 1 /\ epoch' = 2
    /\ UNCHANGED <<claimEpoch, mode, matchingScope, owner, admitted, phase, contacts, current, ended, waited,
                   stop, stopped, focus, notices, returned, crashed>>
Crash ==
    /\ ~crashed /\ crashed' = TRUE
    /\ phase' = IF phase \in {"claimed", "contacted"} THEN "unknown" ELSE phase
    /\ UNCHANGED <<claimEpoch, mode, matchingScope, owner, admitted, epoch, contacts, current, ended, waited,
                   stop, stopped, focus, notices, returned>>
RecoverPositive ==
    /\ phase = "unknown" /\ Len(contacts) > 0 /\ phase' = "witnessed"
    /\ UNCHANGED <<claimEpoch, mode, matchingScope, owner, admitted, epoch, contacts,
                   current, ended, waited, stop, stopped, focus, notices, returned, crashed>>
ObserveReceipt ==
    /\ phase \in {"witnessed", "contacted"} /\ Len(contacts) > 0
    /\ phase' = "accepted"
    /\ UNCHANGED <<claimEpoch, mode, matchingScope, owner, admitted, epoch, contacts, current, ended, waited,
                   stop, stopped, focus, notices, returned, crashed>>

Finish ==
    /\ current = "target" /\ ended' = TRUE /\ current' = "idle"
    /\ UNCHANGED <<claimEpoch, mode, matchingScope, owner, admitted, phase, epoch, contacts, waited, stop,
                   stopped, focus, notices, returned, crashed>>
Successor ==
    /\ ended /\ current = "idle" /\ current' = "sibling"
    /\ UNCHANGED <<claimEpoch, mode, matchingScope, owner, admitted, phase, epoch, contacts, ended, waited,
                   stop, stopped, focus, notices, returned, crashed>>
Wait ==
    /\ ~waited /\ owner # 0
    /\ (phase = "accepted" /\ ended) \/ (Weak = "idle" /\ current = "idle")
    /\ waited' = TRUE
    /\ UNCHANGED <<claimEpoch, mode, matchingScope, owner, admitted, phase, epoch, contacts, current, ended,
                   stop, stopped, focus, notices, returned, crashed>>
SelectStop ==
    /\ phase = "accepted" /\ current = "target" /\ epoch = claimEpoch /\ stop = "none"
    /\ stop' = "requested"
    /\ UNCHANGED <<claimEpoch, mode, matchingScope, owner, admitted, phase, epoch, contacts, current, ended,
                   waited, stopped, focus, notices, returned, crashed>>
ApplyStop ==
    /\ stop = "requested" /\ stop' = "settled"
    /\ LET applicable == current # "idle" /\
                          (Weak = "stop" \/ (current = "target" /\ epoch = claimEpoch))
       IN /\ stopped' = IF applicable THEN <<epoch, current>> ELSE <<0, "none">>
          /\ current' = IF applicable THEN "idle" ELSE current
          /\ ended' = (ended \/ (applicable /\ current = "target"))
    /\ UNCHANGED <<claimEpoch, mode, matchingScope, owner, admitted, phase, epoch, contacts, waited, focus,
                   notices, returned, crashed>>

Refocus ==
    /\ owner # 0 /\ focus = owner /\ focus' = 3 - owner
    /\ UNCHANGED <<claimEpoch, mode, matchingScope, owner, admitted, phase, epoch, contacts, current, ended,
                   waited, stop, stopped, notices, returned, crashed>>
OfferReturn ==
    /\ phase = "accepted" /\ ended /\ ~returned
    /\ Len(notices) = 0 \/ (Weak = "wake" /\ Len(notices) = 1)
    /\ notices' = Append(notices, IF Weak = "route" THEN focus ELSE owner)
    /\ UNCHANGED <<claimEpoch, mode, matchingScope, owner, admitted, phase, epoch, contacts, current, ended,
                   waited, stop, stopped, focus, returned, crashed>>
ObserveReturn ==
    /\ ~returned /\ Len(notices) > 0 /\ returned' = TRUE
    /\ UNCHANGED <<claimEpoch, mode, matchingScope, owner, admitted, phase, epoch, contacts, current, ended,
                   waited, stop, stopped, focus, notices, crashed>>

Next == (\E c \in Callers : Submit(c)) \/ Queue \/ Claim \/ Contact \/ Rotate \/ Crash
        \/ AbortStale \/ LostClaim \/ ObserveAbsence \/ RecoverPositive
        \/ ObserveReceipt \/ Finish \/ Successor \/ Wait \/ SelectStop
        \/ ApplyStop \/ Refocus \/ OfferReturn \/ ObserveReturn
(* Eventual observation assumes surviving proof and fair local read/return
   opportunities. Provider execution, human input, and host reachability do
   not have any liveness promise. No fairness is assumed for Finish. *)
Spec == Init /\ [][Next]_vars /\ WF_vars(ObserveReceipt) /\ WF_vars(Wait)
        /\ WF_vars(OfferReturn) /\ WF_vars(ObserveReturn)
        /\ WF_vars(AbortStale) /\ WF_vars(LostClaim)

ImmutableKey == admitted \subseteq {owner}
OneInput == Len(contacts) <= 1
ExactWriter == \A i \in 1..Len(contacts) : contacts[i] = claimEpoch
ScopeOnTransfer == claimEpoch = 2 => mode = "independent" /\ matchingScope
NoQueueRevival == phase = "queued" => claimEpoch = 0
RefusalHonest == phase = "refused" => Len(contacts) = 0
ExactWait == waited => phase = "accepted" /\ ended
ExactStop == stopped \in {<<0, "none">>, <<claimEpoch, "target">>}
ExactParent == \A i \in 1..Len(notices) : notices[i] = owner
OneReturn == Len(notices) <= 1
StalePreclaim == (phase \in {"reserved", "queued"} /\ ~MayClaim) ~> (phase = "refused")
StaleClaim == (phase = "claimed" /\ epoch # claimEpoch) ~> (phase \in {"unknown", "refused", "accepted"})
ReceiptProgress == (phase = "witnessed") ~> (phase = "accepted")
ResultProgress == (phase = "accepted" /\ ended) ~> (waited /\ returned)
=============================================================================
