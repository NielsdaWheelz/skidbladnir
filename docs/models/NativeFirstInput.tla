-------------------------- MODULE NativeFirstInput --------------------------
EXTENDS Naturals
CONSTANT Weak
VARIABLES phase, foreground, ready, matches, executor, contacts, recorded, released
vars == <<phase, foreground, ready, matches, executor, contacts, recorded, released>>

Init == /\ phase = "waiting" /\ foreground = "original" /\ ready = FALSE /\ matches = FALSE
        /\ executor = FALSE /\ contacts = 0 /\ recorded = "missing" /\ released = "none"

ObserveReady == /\ phase = "waiting" /\ foreground = "original" /\ ~ready
                /\ ready' = TRUE /\ matches' \in BOOLEAN
                /\ UNCHANGED <<phase, foreground, executor, contacts, recorded, released>>
Claim == /\ phase = "waiting" /\ ready /\ (matches \/ Weak = "settings") /\ foreground = "original"
         /\ phase' = "unresolved" /\ executor' = TRUE
         /\ UNCHANGED <<foreground, ready, matches, contacts, recorded, released>>
Refuse == /\ (phase = "waiting" /\ (foreground = "replacement" \/ (ready /\ ~matches)))
              \/ (phase = "unresolved" /\ executor /\ contacts = 0)
              \/ (Weak = "refusal" /\ contacts > 0)
          /\ phase' = "refused"
          /\ executor' = FALSE
          /\ UNCHANGED <<foreground, ready, matches, contacts, recorded, released>>
LoseReply == /\ phase = "unresolved" /\ executor /\ executor' = FALSE
             /\ UNCHANGED <<phase, foreground, ready, matches, contacts, recorded, released>>
Replay == /\ Weak = "resend" /\ phase = "unresolved" /\ ~executor /\ contacts = 1
          /\ executor' = TRUE /\ UNCHANGED <<phase, foreground, ready, matches, contacts, recorded, released>>
Replace == /\ foreground = "original" /\ foreground' = "replacement" /\ ready' = FALSE
           /\ UNCHANGED <<phase, matches, executor, contacts, recorded, released>>
Dispatch == /\ phase = "unresolved" /\ executor
            /\ (foreground = "original" \/ Weak = "foreground") /\ contacts < 2
            /\ (matches \/ Weak = "settings")
            /\ contacts' = contacts + 1 /\ executor' = FALSE
            /\ recorded' = IF foreground # "original" THEN "wrong-foreground"
                           ELSE IF ~matches THEN "wrong-settings" ELSE recorded
            /\ UNCHANGED <<phase, foreground, ready, matches, released>>
Persist == /\ contacts > 0 /\ recorded = "missing" /\ recorded' \in {"exact", "different"}
           /\ UNCHANGED <<phase, foreground, ready, matches, executor, contacts, released>>
Accept == /\ phase = "unresolved" /\ (recorded = "exact" \/ (Weak = "witness" /\ contacts > 0))
          /\ phase' = "accepted" /\ UNCHANGED <<foreground, ready, matches, executor, contacts, recorded, released>>
Release == /\ (phase \in {"accepted", "refused"} \/ (Weak = "release" /\ phase = "unresolved"))
           /\ released = "none" /\ foreground = "original" /\ released' = foreground
           /\ UNCHANGED <<phase, foreground, ready, matches, executor, contacts, recorded>>

Spec == Init /\ [][ObserveReady \/ Claim \/ Refuse \/ LoseReply \/ Replay \/ Replace \/ Dispatch \/ Persist \/ Accept \/ Release]_vars
OneContact == contacts <= 1
ExactForeground == recorded # "wrong-foreground"
ExactSettings == recorded # "wrong-settings"
ReceiptAfterWitness == phase = "accepted" => recorded = "exact"
ReleaseAfterWitness == released # "none" => released = "original" /\
    ((phase = "accepted" /\ recorded = "exact") \/ (phase = "refused" /\ contacts = 0))
RefusalBeforeContact == phase = "refused" => contacts = 0
=============================================================================
