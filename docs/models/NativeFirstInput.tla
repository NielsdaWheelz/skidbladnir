-------------------------- MODULE NativeFirstInput --------------------------
EXTENDS Naturals
CONSTANT Weak
VARIABLES phase, foreground, ready, matches, executor, contacts, recorded, released, closing
vars == <<phase, foreground, ready, matches, executor, contacts, recorded, released, closing>>

Init == /\ phase = "waiting" /\ foreground = "original" /\ ready = FALSE /\ matches = FALSE
        /\ closing = FALSE /\ executor = FALSE /\ contacts = 0 /\ recorded = "missing" /\ released = "none"

ObserveReady == /\ phase = "waiting" /\ foreground = "original" /\ ~ready
                /\ ready' = TRUE /\ matches' \in BOOLEAN
                /\ UNCHANGED <<phase, foreground, executor, contacts, recorded, released, closing>>
FenceClose == /\ ~closing /\ foreground = "original"
              /\ closing' = TRUE
              /\ UNCHANGED <<phase, foreground, ready, matches, executor, contacts, recorded, released>>

RefuseClose == /\ closing /\ closing' = FALSE
               /\ UNCHANGED <<phase, foreground, ready, matches, executor, contacts, recorded, released>>

Claim == /\ phase = "waiting" /\ ~closing /\ ready /\ (matches \/ Weak = "settings") /\ foreground = "original"
         /\ phase' = "unresolved" /\ executor' = TRUE
         /\ UNCHANGED <<foreground, ready, matches, contacts, recorded, released, closing>>
Refuse == /\ (phase = "waiting" /\ (foreground = "replacement" \/ (ready /\ ~matches)))
              \/ (phase = "unresolved" /\ executor /\ contacts = 0)
              \/ (Weak = "refusal" /\ contacts > 0)
          /\ phase' = "refused"
          /\ executor' = FALSE
          /\ UNCHANGED <<foreground, ready, matches, contacts, recorded, released, closing>>
LoseReply == /\ phase = "unresolved" /\ executor /\ executor' = FALSE
             /\ UNCHANGED <<phase, foreground, ready, matches, contacts, recorded, released, closing>>
Replay == /\ Weak = "resend" /\ phase = "unresolved" /\ ~executor /\ contacts = 1
          /\ executor' = TRUE /\ UNCHANGED <<phase, foreground, ready, matches, contacts, recorded, released, closing>>
Replace == /\ foreground = "original" /\ foreground' = "replacement" /\ ready' = FALSE
           /\ UNCHANGED <<phase, matches, executor, contacts, recorded, released, closing>>
Dispatch == /\ phase = "unresolved" /\ ~closing /\ executor
            /\ (foreground = "original" \/ Weak = "foreground") /\ contacts < 2
            /\ (matches \/ Weak = "settings")
            /\ contacts' = contacts + 1 /\ executor' = FALSE
            /\ recorded' = IF foreground # "original" THEN "wrong-foreground"
                           ELSE IF ~matches THEN "wrong-settings" ELSE recorded
            /\ UNCHANGED <<phase, foreground, ready, matches, released, closing>>
Persist == /\ contacts > 0 /\ recorded = "missing" /\ recorded' \in {"exact", "different"}
           /\ UNCHANGED <<phase, foreground, ready, matches, executor, contacts, released, closing>>
Accept == /\ phase = "unresolved" /\ (foreground = "original" \/ Weak = "binding")
          /\ (~closing \/ Weak = "fence") /\ (recorded = "exact" \/ (Weak = "witness" /\ contacts > 0))
          /\ phase' = "accepted" /\ UNCHANGED <<foreground, ready, matches, executor, contacts, recorded, released, closing>>
Release == /\ (phase \in {"accepted", "refused"} \/ (Weak = "release" /\ phase = "unresolved"))
           /\ released = "none" /\ foreground = "original" /\ released' = foreground
           /\ UNCHANGED <<phase, foreground, ready, matches, executor, contacts, recorded, closing>>

Spec == Init /\ [][ObserveReady \/ FenceClose \/ RefuseClose \/ Claim \/ Refuse \/ LoseReply \/ Replay \/ Replace \/ Dispatch \/ Persist \/ Accept \/ Release]_vars
OneContact == contacts <= 1
ExactForeground == recorded # "wrong-foreground"
ExactSettings == recorded # "wrong-settings"
AcceptanceFenced == [][phase' = "accepted" /\ phase # "accepted" => foreground = "original" /\ ~closing]_vars
RetryAfterRefusal == phase = "unresolved" /\ foreground = "original" /\ ~closing /\ recorded = "exact" => ENABLED Accept
ReceiptAfterWitness == phase = "accepted" => recorded = "exact"
ReleaseAfterWitness == released # "none" => released = "original" /\
    ((phase = "accepted" /\ recorded = "exact") \/ (phase = "refused" /\ contacts = 0))
RefusalBeforeContact == phase = "refused" => contacts = 0
=============================================================================
