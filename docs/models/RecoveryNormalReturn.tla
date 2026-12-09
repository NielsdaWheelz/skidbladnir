----------------------- MODULE RecoveryNormalReturn -----------------------
CONSTANTS MatchBirth, KeepLaunchReceipt

VARIABLES foreground, selection, receipt, originalReturned, launchReceipt, busy, releasedBy
vars == <<foreground, selection, receipt, originalReturned, launchReceipt, busy, releasedBy>>

Init == /\ foreground = "launch" /\ selection = "a"
        /\ receipt = "none" /\ originalReturned = FALSE /\ launchReceipt = FALSE
        /\ busy = FALSE /\ releasedBy = "none"

Switch == /\ foreground # "shell" /\ selection = "a"
          /\ selection' = "b"
          /\ UNCHANGED <<foreground, receipt, originalReturned, launchReceipt, busy, releasedBy>>

(* The shell can host another direct child before the launch claim settles. *)
Manual == /\ foreground # "manual"
          /\ foreground' = "manual" /\ receipt' = "none"
          /\ UNCHANGED <<selection, originalReturned, launchReceipt, busy, releasedBy>>

Return == /\ foreground # "shell"
          /\ receipt' = foreground /\ foreground' = "shell"
          /\ originalReturned' = (originalReturned \/ foreground = "launch")
          /\ launchReceipt' = (launchReceipt \/ (KeepLaunchReceipt /\ foreground = "launch"))
          /\ UNCHANGED <<selection, busy, releasedBy>>

Prepare == /\ ~busy /\ releasedBy = "none" /\ busy' = TRUE
           /\ UNCHANGED <<foreground, selection, receipt, originalReturned, launchReceipt, releasedBy>>

Settle == /\ busy /\ busy' = FALSE
          /\ UNCHANGED <<foreground, selection, receipt, originalReturned, launchReceipt, releasedBy>>

Release == /\ releasedBy = "none" /\ ~busy
           /\ (launchReceipt \/ receipt = "launch" \/ (~MatchBirth /\ receipt # "none"))
           /\ releasedBy' = IF launchReceipt THEN "launch" ELSE receipt
           /\ UNCHANGED <<foreground, selection, receipt, originalReturned, launchReceipt, busy>>

Next == Switch \/ Manual \/ Return \/ Prepare \/ Settle \/ Release
Spec == Init /\ [][Next]_vars

OnlyLaunchReleases == releasedBy # "none" => releasedBy = "launch"
NoReleaseDuringEffect == releasedBy # "none" => ~busy
ClaimCanSettle == originalReturned /\ releasedBy = "none" /\ ~busy => ENABLED Release
=============================================================================
