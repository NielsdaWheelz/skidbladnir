---- MODULE ClaudeModelFollow ----
\* A model.set has already been submitted. Only its settled receipt may
\* advance the follow-up. A read issued earlier can return the new model.
\* Apply/Lost/Refused refine settleWork and observeModelResult. Read
\* refines refreshModel after an accepted root page. Offer and owner
\* refine modelFacts and readerQuestion. Bar owns the real ingress
\* paint version and held-key latch, abstracted here as one effort paint.
EXTENDS Naturals
CONSTANT Weak
VARIABLES phase, receipt, ticket, owner, offer, seen, painted, press
vars == <<phase, receipt, ticket, owner, offer, seen, painted, press>>
NoProof == [ticket |-> "none", offer |-> 0]
Open == phase \notin {"performed", "retired"}

Init == /\ phase = "writing" /\ receipt = "pending"
        /\ ticket \in {"none", "prior"}
        /\ owner = TRUE /\ offer = 1 /\ seen = NoProof
        /\ painted = FALSE /\ press = "none"

Apply == /\ phase = "writing" /\ receipt' = "applied"
         /\ phase' = IF ticket = "prior" THEN "draining" ELSE "reading"
         /\ ticket' = IF ticket = "prior" THEN ticket ELSE "next"
         /\ UNCHANGED <<owner, offer, seen, painted, press>>

Lost == /\ phase = "writing" /\ receipt = "pending" /\ receipt' = "lost"
        /\ IF Weak = "lost"
           THEN /\ phase' = "reading" /\ ticket' = "next"
           ELSE UNCHANGED <<phase, ticket>>
        /\ UNCHANGED <<owner, offer, seen, painted, press>>

Refused == /\ phase = "writing" /\ receipt' = "refused" /\ phase' = "retired"
           /\ ticket' = "none" /\ UNCHANGED <<owner, offer, seen, painted, press>>

Read(qualified) ==
    /\ phase \in {"draining", "reading"}
    /\ IF phase = "draining" /\ Weak # "prior"
       THEN /\ phase' = "reading" /\ ticket' = "afterPrior" /\ seen' = seen
       ELSE /\ ticket' = "none"
            /\ IF qualified /\ owner
               THEN /\ phase' = "effort" /\ seen' = [ticket |-> ticket, offer |-> offer]
               ELSE /\ phase' = "retired" /\ seen' = seen
    /\ UNCHANGED <<receipt, owner, offer, painted, press>>

Leave == /\ Open /\ owner /\ owner' = FALSE
         /\ UNCHANGED <<phase, receipt, ticket, offer, seen, painted, press>>

ReplaceOffer == /\ Open /\ offer = 1 /\ offer' = 2
                /\ UNCHANGED <<phase, receipt, ticket, owner, seen, painted, press>>

Paint == /\ phase = "effort" /\ ~painted /\ painted' = TRUE
         /\ UNCHANGED <<phase, receipt, ticket, owner, offer, seen, press>>

Ingress == /\ Open /\ press = "none"
           /\ press' = IF painted THEN "effort" ELSE "earlier"
           /\ UNCHANGED <<phase, receipt, ticket, owner, offer, seen, painted>>

Drop == /\ Open /\ press # "none" /\ press' = "none"
        /\ UNCHANGED <<phase, receipt, ticket, owner, offer, seen, painted>>

Perform == /\ phase = "effort"
           /\ (owner \/ Weak = "scope")
           /\ (seen.offer = offer \/ Weak = "offer")
           /\ (press = "effort" \/ (Weak = "paint" /\ painted /\ press = "earlier"))
           /\ phase' = "performed"
           /\ UNCHANGED <<receipt, ticket, owner, offer, seen, painted, press>>

Next == Apply \/ Lost \/ Refused \/ (\E q \in BOOLEAN : Read(q)) \/ Leave
        \/ ReplaceOffer \/ Paint \/ Ingress \/ Drop \/ Perform
Spec == Init /\ [][Next]_vars

SettledModel == phase = "performed" => receipt = "applied"
ReadAfterSettlement == phase = "performed" => seen.ticket \in {"next", "afterPrior"}
OriginalReader == phase = "performed" => owner
ExactEffortOffer == phase = "performed" => seen.offer = offer
FreshEffortPaint == phase = "performed" => press = "effort"
NeverPerformedAfterDrain == phase # "performed" \/ seen.ticket # "afterPrior"
====
