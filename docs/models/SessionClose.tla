----------------------------- MODULE SessionClose -----------------------------
EXTENDS Naturals

(*
One confirmed parent and child, each on its own host. Both displayed occupant
generations are 1. A second birth under the parent is outside that consent.
Unadmitted or undelivered control messages stutter. A runtime guard refusal
records a definite pre-effect result. "applied" awaits a durable close receipt.
Exact terminal exit can hide that generation's row without proving provider
exit. The writer remains held and the family waits for full proof.
Consent and the decision survive the root restart. The client has no
execution step after consent. No clocks or delivery fairness.
*)
CONSTANTS RequireAllPrepared, AdvanceOnTerminalOnly
P == "parent"
C == "child"
Hosts == {P, C}

VARIABLES consent, attempt, committed, host, admission, birth
vars == <<consent, attempt, committed, host, admission, birth>>

Init ==
    /\ consent = "unconfirmed" /\ attempt = 1 /\ committed = FALSE
    /\ host = [h \in Hosts |-> [fence |-> 0, cancelledOld |-> FALSE,
            phase |-> "ready", live |-> 1, killed |-> 0,
            row |-> TRUE, writerHeld |-> TRUE, providerProof |-> FALSE]]
    /\ admission = "open" /\ birth = "unseen"

Confirm ==
    /\ consent = "unconfirmed" /\ consent' = "confirmed"
    /\ UNCHANGED <<attempt, committed, host, admission, birth>>

Restart ==
    /\ consent = "confirmed" /\ consent' = "restarted"
    /\ UNCHANGED <<attempt, committed, host, admission, birth>>

(*
Prepare messages can arrive after the coordinator replaces attempt 1.
The original operation id cannot acquire a fence after its abort arrives.
*)
Prepare(h, i) ==
    /\ consent # "unconfirmed" /\ i \in 1..attempt /\ host[h].fence = 0
    /\ ~(i = 1 /\ host[h].cancelledOld)
    /\ host[h].live = 1 /\ host[h].phase = "ready"
    /\ h # P \/ admission \in {"open", "cancelled"}
    /\ host' = [host EXCEPT ![h].fence = i]
    /\ UNCHANGED <<consent, attempt, committed, admission, birth>>

Supersede ==
    /\ consent # "unconfirmed" /\ attempt = 1 /\ ~committed /\ attempt' = 2
    /\ UNCHANGED <<consent, committed, host, admission, birth>>

AbortOld(h) ==
    /\ attempt = 2 /\ ~host[h].cancelledOld
    /\ host' = [host EXCEPT ![h].cancelledOld = TRUE,
                           ![h].fence = IF @ = 1 THEN 0 ELSE @]
    /\ UNCHANGED <<consent, attempt, committed, admission, birth>>

ReserveBirth ==
    /\ admission = "open" /\ host[P].fence = 0
    /\ host[P].live = 1 /\ host[P].phase = "ready"
    /\ admission' = "reserved"
    /\ UNCHANGED <<consent, attempt, committed, host, birth>>

DecideBirth(outcome) ==
    /\ admission = "reserved" /\ birth = "unseen"
    /\ outcome \in {"born", "aborted"} /\ birth' = outcome
    /\ UNCHANGED <<consent, attempt, committed, host, admission>>

SettleBirth ==
    /\ admission = "reserved" /\ birth # "unseen"
    /\ admission' = IF birth = "born" THEN "linked" ELSE "cancelled"
    /\ UNCHANGED <<consent, attempt, committed, host, birth>>

Commit ==
    /\ consent # "unconfirmed" /\ ~committed /\ host[C].fence = attempt
    /\ ~RequireAllPrepared \/ host[P].fence = attempt
    /\ committed' = TRUE
    /\ UNCHANGED <<consent, attempt, host, admission, birth>>

Dispatch(h) ==
    /\ committed /\ host[h].fence = attempt /\ host[h].phase = "ready"
    /\ h = C \/ host[C].phase = "closed"
          \/ (AdvanceOnTerminalOnly /\ host[C].phase = "terminal_only")
    /\ host' = [host EXCEPT ![h].phase = "intent"]
    /\ UNCHANGED <<consent, attempt, committed, admission, birth>>

(*
One irreversible runtime command with an authority-side generation guard.
Crash may lose the reply on either side of the effect.
*)
Kill(h) ==
    /\ host[h].phase = "intent" /\ host[h].live = 1
    /\ host' = [host EXCEPT ![h].killed = host[h].live,
                            ![h].live = 0, ![h].phase = "applied"]
    /\ UNCHANGED <<consent, attempt, committed, admission, birth>>

(* The authority finds no matching generation before any interrupt or kill.
   If this reply is lost before it is recorded, Crash from intent covers it. *)
RefuseChanged(h) ==
    /\ host[h].phase = "intent" /\ host[h].live # 1
    /\ host' = [host EXCEPT ![h].phase = "refused"]
    /\ UNCHANGED <<consent, attempt, committed, admission, birth>>

RecordTerminalOnly(h) ==
    /\ host[h].phase \in {"applied", "unknown", "absent"} /\ host[h].killed = 1
    /\ ~host[h].providerProof
    /\ host' = [host EXCEPT ![h].phase = "terminal_only", ![h].row = FALSE]
    /\ UNCHANGED <<consent, attempt, committed, admission, birth>>

ObserveProviderExit(h) ==
    /\ host[h].phase \in {"applied", "unknown", "absent", "terminal_only"}
    /\ host[h].killed = 1 /\ ~host[h].providerProof
    /\ host' = [host EXCEPT ![h].providerProof = TRUE]
    /\ UNCHANGED <<consent, attempt, committed, admission, birth>>

RecordReply(h) ==
    /\ host[h].phase \in {"applied", "unknown", "absent", "terminal_only"}
    /\ host[h].providerProof
    /\ host' = [host EXCEPT ![h].phase = "closed", ![h].row = FALSE,
                            ![h].writerHeld = FALSE]
    /\ UNCHANGED <<consent, attempt, committed, admission, birth>>

Crash(h) ==
    /\ host[h].phase \in {"intent", "applied"}
    /\ host' = [host EXCEPT ![h].phase = "unknown"]
    /\ UNCHANGED <<consent, attempt, committed, admission, birth>>

ObserveAbsence(h) ==
    /\ host[h].phase = "unknown" /\ host[h].live # 1
    /\ host' = [host EXCEPT ![h].phase = "absent"]
    /\ UNCHANGED <<consent, attempt, committed, admission, birth>>

(*
An external loss, address reuse, and a recovery recipe predating close.
Restoring that recipe stands for resurrecting the original logical session.
*)
ExternalLoss(h) ==
    /\ host[h].live = 1 /\ host' = [host EXCEPT ![h].live = 0]
    /\ UNCHANGED <<consent, attempt, committed, admission, birth>>

Replace(h) ==
    /\ host[h].live # 2 /\ host' = [host EXCEPT ![h].live = 2]
    /\ UNCHANGED <<consent, attempt, committed, admission, birth>>

RestoreOld(h) ==
    /\ host[h].live = 0 /\ host[h].phase = "ready"
    /\ host' = [host EXCEPT ![h].live = 1]
    /\ UNCHANGED <<consent, attempt, committed, admission, birth>>

Next ==
    \/ Confirm \/ Restart \/ Supersede \/ Commit \/ ReserveBirth \/ SettleBirth
    \/ \E outcome \in {"born", "aborted"} : DecideBirth(outcome)
    \/ \E h \in Hosts :
        (\E i \in 1..attempt : Prepare(h, i)) \/ AbortOld(h) \/ Dispatch(h)
        \/ Kill(h) \/ RefuseChanged(h) \/ RecordReply(h) \/ Crash(h) \/ ObserveAbsence(h)
        \/ RecordTerminalOnly(h) \/ ObserveProviderExit(h)
        \/ ExternalLoss(h) \/ Replace(h) \/ RestoreOld(h)

Spec == Init /\ [][Next]_vars

Reviewed == consent = "unconfirmed" =>
    /\ ~committed /\ \A h \in Hosts : host[h].fence = 0 /\ host[h].killed = 0
AllPrepared == committed => \A h \in Hosts : host[h].fence = attempt
NoUnreviewedBirth == host[C].killed # 0 => admission \in {"open", "cancelled"}
ParentLast == host[P].phase # "ready" => host[C].phase = "closed"
Cancellation == /\ admission = "cancelled" => birth = "aborted"
                /\ \A h \in Hosts : host[h].cancelledOld => host[h].fence # 1
ExactReceipt == \A h \in Hosts :
    /\ host[h].killed \in {0, 1}
    /\ host[h].phase = "closed" => host[h].killed = 1 /\ host[h].providerProof
    /\ host[h].phase = "refused" => host[h].killed = 0 /\ host[h].live # 1
TerminalOnlyHidesRow == \A h \in Hosts :
    host[h].phase = "terminal_only" => host[h].killed = 1 /\ ~host[h].row
WriterHeldUntilClosed == \A h \in Hosts :
    /\ host[h].writerHeld <=> host[h].phase # "closed"
    /\ host[h].phase = "closed" => ~host[h].row
NoResurrection == \A h \in Hosts : host[h].killed = 1 => host[h].live # 1
=============================================================================
