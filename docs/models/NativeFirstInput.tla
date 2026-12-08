--------------------------- MODULE NativeFirstInput ---------------------------
EXTENDS Naturals

CONSTANT Weak

VARIABLES phase, foreground, effects, target, archive
vars == <<phase, foreground, effects, target, archive>>

Init ==
  /\ phase = "held"
  /\ foreground = "original"
  /\ effects = 0
  /\ target = "none"
  /\ archive = "absent"

Replace ==
  /\ foreground = "original"
  /\ foreground' = "replacement"
  /\ UNCHANGED <<phase, effects, target, archive>>

Claim ==
  /\ phase = "held" /\ foreground = "original"
  /\ phase' = "claimed"
  /\ UNCHANGED <<foreground, effects, target, archive>>

Attempt ==
  /\ phase = "claimed" \/ (Weak = "retry" /\ phase = "unresolved")
  /\ foreground = "original" \/ Weak = "reroute"
  /\ effects < 2
  /\ phase' = "unresolved"
  /\ effects' = effects + 1
  /\ target' = foreground
  /\ UNCHANGED <<foreground, archive>>

Loss ==
  /\ phase = "claimed"
  /\ phase' = "unresolved"
  /\ UNCHANGED <<foreground, effects, target, archive>>

Refuse ==
  /\ phase \in {"held", "claimed"} /\ effects = 0
  /\ phase' = "refused"
  /\ UNCHANGED <<foreground, effects, target, archive>>

Persist ==
  /\ effects > 0 /\ archive = "absent"
  /\ archive' \in {"exact", "other"}
  /\ UNCHANGED <<phase, foreground, effects, target>>

Confirm ==
  /\ phase = "unresolved" /\ effects > 0
  /\ (archive = "exact" /\ target = "original") \/ Weak = "terminalAck"
  /\ phase' = "accepted"
  /\ UNCHANGED <<foreground, effects, target, archive>>

Next == Replace \/ Claim \/ Attempt \/ Loss \/ Refuse \/ Persist \/ Confirm

Spec == Init /\ [][Next]_vars

TypeOK ==
  /\ phase \in {"held", "claimed", "unresolved", "accepted", "refused"}
  /\ foreground \in {"original", "replacement"}
  /\ effects \in 0..2
  /\ target \in {"none", "original", "replacement"}
  /\ archive \in {"absent", "exact", "other"}

Once == effects <= 1
ExactRecipient == effects > 0 => target = "original"
HonestAcceptance == phase = "accepted" => effects = 1 /\ target = "original" /\ archive = "exact"
HonestRefusal == phase = "refused" => effects = 0

=============================================================================
