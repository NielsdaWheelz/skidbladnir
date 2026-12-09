-------------------------- MODULE ComposerSettlement --------------------------
(* Editor settlement after a key names delivery. Restoring a conflict is an
   editor action, never renewed consent to send. The context is the tuple
   checked by the implementation, not an independent ordering guarantee. *)
CONSTANTS Contexts, CancelConflict

VARIABLES phase, current, intent, conflicted, delivered
vars == <<phase, current, intent, conflicted, delivered>>
None == "none"
NoDelivery == [context |-> None, authorized |-> None, conflicted |-> FALSE]

Init == /\ phase = "draft"
        /\ current \in Contexts
        /\ intent = None
        /\ conflicted = FALSE
        /\ delivered = NoDelivery

Press == /\ phase = "draft"
         /\ phase' = "settling"
         /\ intent' = current
         /\ conflicted' = FALSE
         /\ UNCHANGED <<current, delivered>>
Edit == /\ phase = "draft"
        /\ phase' = "settling"
        /\ UNCHANGED <<current, intent, conflicted, delivered>>
RemoteChange == /\ \E choice \in Contexts : choice # current /\ current' = choice
                /\ UNCHANGED <<phase, intent, conflicted, delivered>>
Conflict == /\ phase = "settling"
            /\ phase' = "conflict"
            /\ intent' = IF CancelConflict THEN None ELSE intent
            /\ conflicted' = TRUE
            /\ UNCHANGED <<current, delivered>>
Reapply == /\ phase = "conflict"
           /\ phase' = "settling"
           /\ UNCHANGED <<current, intent, conflicted, delivered>>
Ack == /\ phase = "settling"
       /\ IF intent = current
          THEN /\ phase' = "sending"
               /\ delivered' = [context |-> current, authorized |-> intent, conflicted |-> conflicted]
          ELSE /\ phase' = "draft"
               /\ UNCHANGED delivered
       /\ intent' = None
       /\ UNCHANGED <<current, conflicted>>
Done == /\ phase = "sending"
        /\ phase' = "draft"
        /\ UNCHANGED <<current, intent, conflicted, delivered>>

Next == Press \/ Edit \/ RemoteChange \/ Conflict \/ Reapply \/ Ack \/ Done
Spec == Init /\ [][Next]_vars

TypeOK == /\ phase \in {"draft", "settling", "conflict", "sending"}
          /\ current \in Contexts /\ intent \in Contexts \cup {None}
          /\ conflicted \in BOOLEAN
          /\ delivered \in {NoDelivery} \cup [context : Contexts, authorized : Contexts, conflicted : BOOLEAN]

FreshConsent == ~delivered.conflicted
ExactContext == delivered.authorized = delivered.context
=============================================================================
