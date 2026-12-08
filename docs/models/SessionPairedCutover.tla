-------------------------- MODULE SessionPairedCutover -------------------------
EXTENDS Naturals, FiniteSets

CONSTANT Weak
Hosts == {1, 2}
Other(h) == 3 - h
VARIABLES published, vote, open, known, transport
vars == <<published, vote, open, known, transport>>

Init == /\ published = {} /\ vote = {} /\ open = {}
        /\ known = {} /\ transport = TRUE
Publish(h) == /\ h \notin published
              /\ published' = published \cup {h}
              /\ UNCHANGED <<vote, open, known, transport>>
Observe(h) == /\ h \in published /\ Other(h) \in published /\ transport
              /\ known' = known \cup {h}
              /\ UNCHANGED <<published, vote, open, transport>>
Seal(h) == /\ h \in known /\ h \notin vote
           /\ vote' = vote \cup {h}
           /\ UNCHANGED <<published, open, known, transport>>
Activate(h) == /\ h \in vote /\ h \notin open /\ transport
               /\ Weak \/ Other(h) \in vote
               /\ open' = open \cup {h}
               /\ UNCHANGED <<published, vote, known, transport>>
Reconnect == /\ transport' = ~transport
             /\ UNCHANGED <<published, vote, open, known>>
Crash(h) == /\ known' = known \ {h}
            /\ UNCHANGED <<published, vote, open, transport>>
Next == (\E h \in Hosts: Publish(h) \/ Observe(h) \/ Seal(h) \/ Activate(h) \/ Crash(h)) \/ Reconnect
Spec == Init /\ [][Next]_vars
ReciprocalBeforeOpening == \A h \in open: Other(h) \in vote
FencedBeforeOpening == open \subseteq vote /\ vote \subseteq published
==============================================================================
