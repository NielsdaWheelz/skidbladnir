--------------------------- MODULE SessionChoice ---------------------------
EXTENDS Integers, FiniteSets
CONSTANT Fault
Slots == {1,2}
Other(s) == 3-s
Threads == {1,2}
VARIABLES candidate, open, gen, chosen, stage, fired, seen, sends, bound,
          wrongClose, wrongGen, wrongPublish
vars == <<candidate,open,gen,chosen,stage,fired,seen,sends,bound,wrongClose,wrongGen,wrongPublish>>
\* Slot 1 starts with a pending owner prompt, observed at generation 0.
\* Slot 2 has exact thread 2, even while nobody answers the prompt.
Target(s) == IF s = 1 THEN candidate ELSE 2
Live(s) == s = 2 \/ open
Current(s) == s = 2 \/ gen = 0
Init ==
  /\ candidate \in Threads /\ open = TRUE /\ gen = 0 /\ chosen = FALSE
  /\ stage = [s \in Slots |-> "idle"] /\ fired = [s \in Slots |-> 0]
  /\ seen = [s \in Slots |-> FALSE] /\ sends = [s \in Slots |-> 0]
  /\ bound = [s \in Slots |-> 0]
  /\ wrongClose = FALSE /\ wrongGen = FALSE /\ wrongPublish = FALSE

Close == /\ open /\ open' = FALSE
         /\ UNCHANGED <<candidate,gen,chosen,stage,fired,seen,sends,bound,wrongClose,wrongGen,wrongPublish>>
\* A successor for slot 1 is independently witnessed. Its old prompt still exists.
Replace == /\ open /\ gen = 0 /\ gen' = 1
           /\ UNCHANGED <<candidate,open,chosen,stage,fired,seen,sends,bound,wrongClose,wrongGen,wrongPublish>>

Reply ==
  /\ ~chosen /\ (open \/ Fault = "closedReply") /\ (gen = 0 \/ Fault = "staleReply")
  /\ chosen' = TRUE /\ wrongClose' = (wrongClose \/ ~open) /\ wrongGen' = (wrongGen \/ gen # 0)
  /\ UNCHANGED <<candidate,open,gen,stage,fired,seen,sends,bound,wrongPublish>>

\* One durable operation key and immutable target per slot. Claim and admission
\* have one linearization point; sent and uncertain retain the claim.
Send(s) ==
  /\ stage[s] = "idle" /\ Live(s) /\ Current(s) /\ (s = 2 \/ chosen)
  /\ (Fault # "globalGate" \/ s = 1 \/ chosen)
  /\ (Fault = "noClaim" \/ stage[Other(s)] = "idle" \/ Target(s) # Target(Other(s)))
  /\ stage' = [stage EXCEPT ![s] = "sent"] /\ sends' = [sends EXCEPT ![s] = 1] /\ bound' = [bound EXCEPT ![s] = Target(s)]
  /\ UNCHANGED <<candidate,open,gen,chosen,fired,seen,wrongClose,wrongGen,wrongPublish>>

LoseReceipt(s) ==
  /\ stage[s] = "sent" /\ stage' = [stage EXCEPT ![s] = "unknown"]
  /\ UNCHANGED <<candidate,open,gen,chosen,fired,seen,sends,bound,wrongClose,wrongGen,wrongPublish>>

\* The original in-flight request may arrive after the gateway lost the
\* receipt. Repeated receipt queries do nothing. Re-delivery of the same key
\* at the owner can only consume it once, even while the gateway is uncertain.
Deliver(s) ==
  /\ stage[s] \in {"sent","unknown"} /\ ((Live(s) /\ Current(s)) \/ Fault = "stalePacket")
  /\ (fired[s] = 0 \/ (fired[s] = 1 /\ Fault = "duplicateEffect"))
  /\ fired' = [fired EXCEPT ![s] = @+1]
  /\ wrongClose' = (wrongClose \/ ~Live(s)) /\ wrongGen' = (wrongGen \/ ~Current(s))
  /\ UNCHANGED <<candidate,open,gen,chosen,stage,seen,sends,bound,wrongPublish>>

Resend(s) ==
  /\ Fault = "resend" /\ stage[s] = "unknown" /\ sends[s] = 1
  /\ sends' = [sends EXCEPT ![s] = 2]
  /\ UNCHANGED <<candidate,open,gen,chosen,stage,fired,seen,bound,wrongClose,wrongGen,wrongPublish>>

\* Matching independent runtime identity for this key, thread and generation.
\* Missing/mismatched reads leave seen unchanged.
See(s) ==
  /\ Live(s) /\ Current(s) /\ fired[s] = 1 /\ ~seen[s] /\ seen' = [seen EXCEPT ![s] = TRUE]
  /\ UNCHANGED <<candidate,open,gen,chosen,stage,fired,sends,bound,wrongClose,wrongGen,wrongPublish>>
Publish(s) ==
  /\ Live(s) /\ Current(s) /\ stage[s] \in {"sent","unknown"} /\ (seen[s] \/ Fault = "eagerOpen")
  /\ stage' = [stage EXCEPT ![s] = "verified"] /\ wrongPublish' = (wrongPublish \/ ~seen[s])
  /\ UNCHANGED <<candidate,open,gen,chosen,fired,seen,sends,bound,wrongClose,wrongGen>>

\* A repeat using the original operation key observes the existing receipt.
\* Different parameters conflict. Neither case can change the pinned target.
Replay(s,t) ==
  /\ stage[s] # "idle"
  /\ bound' = IF Fault = "replaceKey" /\ stage[s] = "unknown" THEN [bound EXCEPT ![s] = t] ELSE bound
  /\ UNCHANGED <<candidate,open,gen,chosen,stage,fired,seen,sends,wrongClose,wrongGen,wrongPublish>>

Next == Close \/ Replace \/ Reply \/ (\E s \in Slots : Send(s) \/ LoseReceipt(s) \/ Deliver(s) \/ Resend(s) \/ See(s) \/ Publish(s) \/ (\E t \in Threads: Replay(s,t)))
Spec == Init /\ [][Next]_vars /\ WF_vars(Send(2)) /\ WF_vars(Deliver(2)) /\ WF_vars(See(2)) /\ WF_vars(Publish(2))
CloseWins == ~wrongClose
CurrentGeneration == ~wrongGen
OneClaim == Target(1) # Target(2) \/ stage[1] = "idle" \/ stage[2] = "idle"
OneEffect == \A s \in Slots : fired[s] <= 1
OneDispatch == \A s \in Slots : sends[s] <= 1
VerifiedOpen == ~wrongPublish
ImmutableKey == \A s \in Slots : stage[s] = "idle" \/ bound[s] = Target(s)
SiblingProgress == (candidate = 1) ~> (stage[2] = "verified")
============================================================================
