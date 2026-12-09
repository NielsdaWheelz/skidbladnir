-------------------------- MODULE ManagedTaskStop ---------------------------
EXTENDS Naturals
CONSTANT Weak
(* A changed current host disables Send, abstracting refusal; it does not
   model the refusal receipt. This is safety only: a crash before Send may
   remain unresolved forever. Eventual observation requires surviving remote
   evidence and fair communication; neither is asserted here. The original
   caller's continued intent, membership, authorization, and provider effects
   are outside this model. *)
Scopes == {"task-a", "task-b"}
Hosts == {"host-a", "host-b"}
Expected(s) == IF s = "task-a" THEN "host-a" ELSE "host-b"
Input(s) == IF s = "task-a" THEN "input-a" ELSE "input-b"
None == "none"
VARIABLES scope, firstScope, planScope, planHost, planInput, currentHost, alive, sent, sentHost, sends, sendsAtCrash,
          remoteScope, remoteHost, remoteInput, freezes, remoteDone, observedScope, observedHost, observedInput, adoptedScope, adoptedHost, adoptedInput
vars == <<scope, firstScope, planScope, planHost, planInput, currentHost, alive, sent, sentHost, sends, sendsAtCrash,
          remoteScope, remoteHost, remoteInput, freezes, remoteDone, observedScope, observedHost, observedInput, adoptedScope, adoptedHost, adoptedInput>>

Init ==
    /\ scope = None /\ firstScope = None /\ planScope = None /\ planHost = None /\ planInput = None
    /\ currentHost = "host-a" /\ alive = TRUE /\ sent = FALSE /\ sentHost = None
    /\ sends = 0 /\ sendsAtCrash = 0
    /\ remoteScope = None
    /\ remoteHost = None /\ remoteInput = None /\ freezes = 0 /\ remoteDone = FALSE
    /\ observedScope = None /\ observedHost = None /\ observedInput = None
    /\ adoptedScope = None /\ adoptedHost = None /\ adoptedInput = None

(* One key, two competing scopes. A retry may observe, not rebind. *)
Claim(s) ==
    /\ alive /\ s \in Scopes
    /\ scope = None \/ (Weak = "scope" /\ scope # s)
    /\ firstScope' = IF firstScope = None THEN s ELSE firstScope
    /\ scope' = s
    /\ UNCHANGED <<planScope, planHost, planInput, currentHost, alive, sent, sentHost, sends, sendsAtCrash, remoteScope,
                    remoteHost, remoteInput, freezes, remoteDone, observedScope, observedHost, observedInput, adoptedScope, adoptedHost, adoptedInput>>
Plan ==
    /\ alive /\ scope # None /\ planScope = None
    /\ planScope' = scope /\ planHost' = Expected(scope) /\ planInput' = Input(scope)
    /\ currentHost' = Expected(scope)
    /\ UNCHANGED <<scope, firstScope, alive, sent, sentHost, sends, sendsAtCrash, remoteScope, remoteHost, remoteInput,
                    freezes, remoteDone, observedScope, observedHost, observedInput, adoptedScope, adoptedHost, adoptedInput>>
Drift ==
    /\ alive /\ planScope # None
    /\ currentHost' = IF currentHost = "host-a" THEN "host-b" ELSE "host-a"
    /\ UNCHANGED <<scope, firstScope, planScope, planHost, planInput, alive, sent, sentHost, sends, sendsAtCrash, remoteScope,
                    remoteHost, remoteInput, freezes, remoteDone, observedScope, observedHost, observedInput, adoptedScope, adoptedHost, adoptedInput>>
Crash ==
    /\ alive /\ scope # None /\ alive' = FALSE /\ sendsAtCrash' = sends
    /\ UNCHANGED <<scope, firstScope, planScope, planHost, planInput, currentHost, sent, sentHost, sends,
                    remoteScope, remoteHost, remoteInput, freezes, remoteDone, observedScope, observedHost, observedInput, adoptedScope, adoptedHost, adoptedInput>>

(* The remote owner commits one claim before its effect. After a local crash,
   recovery observes that claim; it cannot dispatch a replacement. *)
Send ==
    /\ planScope # None
    /\ (alive /\ ~sent) \/ (Weak = "resend" /\ ~alive /\ sends < 2)
    /\ currentHost = planHost \/ Weak = "host"
    /\ sent' = TRUE /\ sends' = sends + 1
    /\ sentHost' = IF Weak = "host" THEN currentHost ELSE planHost
    /\ UNCHANGED <<scope, firstScope, planScope, planHost, planInput, currentHost, alive,
                    sendsAtCrash, remoteScope, remoteHost, remoteInput, freezes, remoteDone,
                    observedScope, observedHost, observedInput, adoptedScope, adoptedHost, adoptedInput>>

Freeze ==
    /\ sent
    /\ remoteScope = None \/ (Weak = "remote-fence" /\ freezes < 2)
    /\ remoteScope' = planScope
    /\ remoteHost' = sentHost /\ remoteInput' = planInput
    /\ freezes' = freezes + 1
    /\ UNCHANGED <<scope, firstScope, planScope, planHost, planInput, currentHost, alive, sent, sentHost, sends, sendsAtCrash,
                    remoteDone, observedScope, observedHost, observedInput, adoptedScope, adoptedHost, adoptedInput>>
Complete ==
    /\ remoteScope # None /\ ~remoteDone /\ remoteDone' = TRUE
    /\ UNCHANGED <<scope, firstScope, planScope, planHost, planInput, currentHost, alive, sent, sentHost, sends, sendsAtCrash,
                    remoteScope, remoteHost, remoteInput, freezes, observedScope, observedHost, observedInput, adoptedScope, adoptedHost, adoptedInput>>
(* An unrelated reply may arrive; adoption requires exact source and scope. *)
Observe(stale) ==
    /\ remoteDone /\ observedScope = None
    /\ observedScope' = remoteScope /\ observedInput' = remoteInput
    /\ observedHost' = IF stale THEN
                            (IF remoteHost = "host-a" THEN "host-b" ELSE "host-a")
                         ELSE remoteHost
    /\ UNCHANGED <<scope, firstScope, planScope, planHost, planInput, currentHost, alive, sent, sentHost, sends, sendsAtCrash,
                    remoteScope, remoteHost, remoteInput, freezes, remoteDone, adoptedScope, adoptedHost, adoptedInput>>
Adopt ==
    /\ observedScope # None /\ adoptedScope = None
    /\ Weak = "adoption" \/ (observedScope = planScope /\ observedHost = planHost /\ observedInput = planInput)
    /\ adoptedScope' = observedScope /\ adoptedHost' = observedHost /\ adoptedInput' = observedInput
    /\ UNCHANGED <<scope, firstScope, planScope, planHost, planInput, currentHost, alive, sent, sentHost, sends, sendsAtCrash,
                    remoteScope, remoteHost, remoteInput, freezes, remoteDone, observedScope, observedHost, observedInput>>

Next == Plan \/ Drift \/ Crash \/ Send \/ Freeze \/ Complete \/ Adopt \/ Observe(TRUE) \/ Observe(FALSE)
        \/ (\E s \in Scopes : Claim(s))
Spec == Init /\ [][Next]_vars
ScopeFixed == scope = None \/ scope = firstScope
SingleFreeze == freezes <= 1
NoFreshAfterCrash == alive \/ sends = sendsAtCrash
ExactTarget == remoteScope = None \/ (remoteScope = planScope /\ remoteHost = planHost /\ remoteInput = planInput)
ExactAdoption == adoptedScope = None \/ (remoteDone /\ adoptedScope = planScope /\ adoptedHost = planHost /\ adoptedInput = planInput)
=============================================================================
