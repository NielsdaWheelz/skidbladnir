--------------------------- MODULE ChildFirstInput ---------------------------
EXTENDS Naturals

CONSTANT Weak
VARIABLES draft, painted, spool, reserved, writer, birth, aware,
          phase, native, recipient, sent, linked
vars == <<draft,painted,spool,reserved,writer,birth,aware,phase,native,recipient,sent,linked>>
Versions == {"a","b"}
Writers == {"selected","replacement"}

Init == /\ draft = "a" /\ painted = "none" /\ spool = "none"
        /\ reserved = "none" /\ writer = "selected" /\ birth = "none"
        /\ aware \in BOOLEAN /\ phase = "draft" /\ native = 0
        /\ recipient = "none" /\ sent = "none" /\ linked = FALSE

Edit(v) == /\ phase = "draft" /\ draft' = v
           /\ UNCHANGED <<painted,spool,reserved,writer,birth,aware,phase,native,recipient,sent,linked>>
Paint == /\ phase = "draft" /\ painted' = draft
         /\ UNCHANGED <<draft,spool,reserved,writer,birth,aware,phase,native,recipient,sent,linked>>
Seal == /\ phase = "draft" /\ spool' = draft
        /\ UNCHANGED <<draft,painted,reserved,writer,birth,aware,phase,native,recipient,sent,linked>>
Reserve == /\ phase = "draft" /\ spool = draft
           /\ (painted = draft \/ (Weak = "paint" /\ painted \in Versions))
           /\ reserved' = draft /\ phase' = "reserved"
           /\ UNCHANGED <<draft,painted,spool,writer,birth,aware,native,recipient,sent,linked>>
Born == /\ phase = "reserved" /\ writer = "selected"
        /\ birth' = writer /\ phase' = "born"
        /\ UNCHANGED <<draft,painted,spool,reserved,writer,aware,native,recipient,sent,linked>>
Replace == /\ writer = "selected" /\ phase \in {"born","claimed"}
           /\ writer' = "replacement"
           /\ UNCHANGED <<draft,painted,spool,reserved,birth,aware,phase,native,recipient,sent,linked>>
Claim == /\ phase = "born" /\ spool = reserved
         /\ writer = birth /\ (aware \/ Weak = "old_worker")
         /\ phase' = "claimed" /\ linked' = aware
         /\ UNCHANGED <<draft,painted,spool,reserved,writer,birth,aware,native,recipient,sent>>
Dispatch == /\ phase = "claimed" /\ (writer = birth \/ Weak = "retarget")
            /\ (linked \/ Weak = "old_worker")
            /\ recipient' = writer /\ sent' = IF linked THEN reserved ELSE "none"
            /\ native' = native + 1 /\ phase' = "unobserved"
            /\ UNCHANGED <<draft,painted,spool,reserved,writer,birth,aware,linked>>
Observe == /\ phase = "unobserved" /\ phase' = "settled"
           /\ UNCHANGED <<draft,painted,spool,reserved,writer,birth,aware,native,recipient,sent,linked>>
Replay == /\ phase = "unobserved" /\ Weak = "retry" /\ native < 2
          /\ phase' = "claimed"
          /\ UNCHANGED <<draft,painted,spool,reserved,writer,birth,aware,native,recipient,sent,linked>>
Retire == /\ phase = "settled" /\ phase' = "retired" /\ spool' = "none"
          /\ UNCHANGED <<draft,painted,reserved,writer,birth,aware,native,recipient,sent,linked>>

Next == (\E v \in Versions : Edit(v)) \/ Paint \/ Seal \/ Reserve \/ Born \/ Replace \/
        Claim \/ Dispatch \/ Observe \/ Replay \/ Retire
Spec == Init /\ [][Next]_vars
Types == /\ draft \in Versions /\ painted \in Versions \cup {"none"}
         /\ spool \in Versions \cup {"none"} /\ reserved \in Versions \cup {"none"}
         /\ writer \in Writers /\ birth \in Writers \cup {"none"}
         /\ aware \in BOOLEAN /\ native \in 0..2 /\ recipient \in Writers \cup {"none"}
         /\ sent \in Versions \cup {"none"} /\ linked \in BOOLEAN
         /\ phase \in {"draft","reserved","born","claimed","unobserved","settled","retired"}
PaintedManifest == reserved # "none" => reserved = painted
ExactWriter == native > 0 => recipient = birth
OneDispatch == native <= 1
NoDowngrade == native > 0 => aware /\ linked /\ sent = reserved
KeepsNativePath == phase = "retired" => linked /\ spool = "none"
NoWitness == phase # "retired"
=============================================================================
