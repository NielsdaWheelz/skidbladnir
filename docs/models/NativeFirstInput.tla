-------------------------- MODULE NativeFirstInput --------------------------
EXTENDS Naturals
CONSTANT Weak
VARIABLES phase, foreground, ready, executor, contacts, recorded, released
vars == <<phase, foreground, ready, executor, contacts, recorded, released>>

Init == /\ phase = "waiting" /\ foreground = "original" /\ ready = FALSE
        /\ executor = FALSE /\ contacts = 0 /\ recorded = "missing" /\ released = "none"

ObserveReady == /\ phase = "waiting" /\ foreground = "original" /\ ~ready
                /\ ready' = TRUE /\ UNCHANGED <<phase, foreground, executor, contacts, recorded, released>>
Claim == /\ phase = "waiting" /\ ready /\ foreground = "original"
         /\ phase' = "unresolved" /\ executor' = TRUE
         /\ UNCHANGED <<foreground, ready, contacts, recorded, released>>
Refuse == /\ (phase = "waiting" /\ foreground = "replacement")
              \/ (phase = "unresolved" /\ executor /\ contacts = 0)
              \/ (Weak = "refusal" /\ contacts > 0)
          /\ phase' = "refused"
          /\ executor' = FALSE
          /\ UNCHANGED <<foreground, ready, contacts, recorded, released>>
LoseReply == /\ phase = "unresolved" /\ executor /\ executor' = FALSE
             /\ UNCHANGED <<phase, foreground, ready, contacts, recorded, released>>
Replay == /\ Weak = "resend" /\ phase = "unresolved" /\ ~executor /\ contacts = 1
          /\ executor' = TRUE /\ UNCHANGED <<phase, foreground, ready, contacts, recorded, released>>
Replace == /\ foreground = "original" /\ foreground' = "replacement" /\ ready' = FALSE
           /\ UNCHANGED <<phase, executor, contacts, recorded, released>>
Dispatch == /\ phase = "unresolved" /\ executor
            /\ (foreground = "original" \/ Weak = "foreground") /\ contacts < 2
            /\ contacts' = contacts + 1 /\ executor' = FALSE
            /\ recorded' = IF foreground = "original" THEN recorded ELSE "wrong-foreground"
            /\ UNCHANGED <<phase, foreground, ready, released>>
Persist == /\ contacts > 0 /\ recorded = "missing" /\ recorded' \in {"exact", "different"}
           /\ UNCHANGED <<phase, foreground, ready, executor, contacts, released>>
Accept == /\ phase = "unresolved" /\ (recorded = "exact" \/ (Weak = "witness" /\ contacts > 0))
          /\ phase' = "accepted" /\ UNCHANGED <<foreground, ready, executor, contacts, recorded, released>>
Release == /\ (phase \in {"accepted", "refused"} \/ (Weak = "release" /\ phase = "unresolved"))
           /\ released = "none" /\ foreground = "original" /\ released' = foreground
           /\ UNCHANGED <<phase, foreground, ready, executor, contacts, recorded>>

Spec == Init /\ [][ObserveReady \/ Claim \/ Refuse \/ LoseReply \/ Replay \/ Replace \/ Dispatch \/ Persist \/ Accept \/ Release]_vars
OneContact == contacts <= 1
ExactForeground == recorded # "wrong-foreground"
ReceiptAfterWitness == phase = "accepted" => recorded = "exact"
ReleaseAfterWitness == released # "none" => released = "original" /\
    ((phase = "accepted" /\ recorded = "exact") \/ (phase = "refused" /\ contacts = 0))
RefusalBeforeContact == phase = "refused" => contacts = 0
=============================================================================
