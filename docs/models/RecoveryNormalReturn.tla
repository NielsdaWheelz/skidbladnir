----------------------- MODULE RecoveryNormalReturn -----------------------
CONSTANT MatchBirth

VARIABLES foreground, selection, receipt, busy, releasedBy
vars == <<foreground, selection, receipt, busy, releasedBy>>

Init == /\ foreground = "launch" /\ selection = "a"
        /\ receipt = "none" /\ busy = FALSE /\ releasedBy = "none"

Switch == /\ foreground # "shell" /\ selection = "a"
          /\ selection' = "b"
          /\ UNCHANGED <<foreground, receipt, busy, releasedBy>>

(* The shell can host another direct child before the launch claim settles. *)
Manual == /\ foreground = "launch" /\ receipt = "none"
          /\ foreground' = "manual"
          /\ UNCHANGED <<selection, receipt, busy, releasedBy>>

Return == /\ foreground # "shell"
          /\ receipt' = foreground /\ foreground' = "shell"
          /\ UNCHANGED <<selection, busy, releasedBy>>

Prepare == /\ ~busy /\ releasedBy = "none" /\ busy' = TRUE
           /\ UNCHANGED <<foreground, selection, receipt, releasedBy>>

Settle == /\ busy /\ busy' = FALSE
          /\ UNCHANGED <<foreground, selection, receipt, releasedBy>>

Release == /\ releasedBy = "none" /\ ~busy /\ receipt # "none"
           /\ (~MatchBirth \/ receipt = "launch")
           /\ releasedBy' = receipt
           /\ UNCHANGED <<foreground, selection, receipt, busy>>

Next == Switch \/ Manual \/ Return \/ Prepare \/ Settle \/ Release
Spec == Init /\ [][Next]_vars

OnlyLaunchReleases == releasedBy # "none" => releasedBy = "launch"
NoReleaseDuringEffect == releasedBy # "none" => ~busy
=============================================================================
