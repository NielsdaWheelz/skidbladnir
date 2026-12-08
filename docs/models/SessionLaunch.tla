---------------------------- MODULE SessionLaunch ----------------------------
EXTENDS Naturals
CONSTANT Weak

Clients == {"desktop", "cli"}
Ids == {"a", "b"}
Args == {"new", "resume", "resume-edited"}
None == "none"
Keys == Ids \cup {"saved"}
Key(i, a) == IF a = "new" THEN i ELSE "saved"

\* Two callers can retain the same UUID, even with different arguments. Both
\* resume choices select the same canonical thread but have unequal settings.
VARIABLES idOf, argOf, args, phase, claim, target, ticket, effects, live, reply,
          external, fenced, canceled, providerCustody
recovery == <<external, fenced, canceled, providerCustody>>
vars == <<idOf, argOf, args, phase, claim, target, ticket, effects, live, reply, recovery>>
choices == <<idOf, argOf>>

\* One authenticated parent admission on this destination binds its immutable
\* parent lifetime, admission generation and expected child launch UUID "a".
\* A different parent generation is a different key. Launch "b" is unrelated.
Admitted(i) == i # "a" \/ ~canceled \/ Weak = "forgetTombstone"
\* Adapter a has a complete historical non-acceptance witness; b only has
\* present-time observations. Missing adapters/evidence grant no recovery.
Complete(i) == i = "a"
\* The resume fixture can attest current provider custody independently of
\* historical acceptance. The edited-resume fixture has no such witness.
CustodyAvailable(i) == args[i] = "resume"
AwaitingProof(i) == phase[i] \in {"dispatching", "unresolved"}

Init ==
    /\ idOf \in [Clients -> Ids]
    /\ argOf \in [Clients -> Args]
    /\ args = [i \in Ids |-> None]
    /\ phase = [i \in Ids |-> "absent"]
    /\ claim = [k \in Keys |-> None]
    /\ target = [i \in Ids |-> None]
    /\ ticket = [i \in Ids |-> None]
    /\ effects = [i \in Ids |-> 0]
    /\ live = [i \in Ids |-> 0]
    /\ reply = [c \in Clients |-> None]
    /\ external = {} /\ fenced = {} /\ canceled = FALSE /\ providerCustody = {}

\* This commit precedes contact. It reserves the UUID and the writer together.
Reserve(c) ==
    LET i == idOf[c]  a == argOf[c]  k == Key(i, a) IN
    /\ phase[i] = "absent" /\ claim[k] = None /\ Admitted(i)
    /\ args' = [args EXCEPT ![i] = a]
    /\ phase' = [phase EXCEPT ![i] = "reserved"]
    /\ claim' = [claim EXCEPT ![k] = i]
    /\ UNCHANGED <<choices, target, ticket, effects, live, reply, recovery>>

\* A matching existing incarnation can be adopted by a second resume. Fresh
\* requests do not share a writer key. A competing pending claim must settle.
Reattach(c) ==
    LET i == idOf[c]  a == argOf[c]  owner == claim[Key(i, a)] IN
    /\ phase[i] = "absent" /\ a # "new" /\ owner \in Ids /\ Admitted(i)
    /\ phase[owner] = "created" /\ live[owner] = 1 /\ owner \in providerCustody /\ args[owner] = a
    /\ args' = [args EXCEPT ![i] = a]
    /\ phase' = [phase EXCEPT ![i] = "reattached"]
    /\ target' = [target EXCEPT ![i] = owner]
    /\ UNCHANGED <<choices, claim, ticket, effects, live, reply, recovery>>

\* Only the executor winning the durable reserved -> dispatching transition
\* receives permission to spawn. The permission is lost on gateway restart.
Arm(i) ==
    /\ phase[i] = "reserved" /\ claim[Key(i, args[i])] = i
    /\ phase' = [phase EXCEPT ![i] = "dispatching"]
    /\ ticket' = [ticket EXCEPT ![i] = "armed"]
    /\ UNCHANGED <<choices, args, claim, target, effects, live, reply, recovery>>

\* A delayed executor already given the dispatch may run after its gateway
\* crashes. It acts on the independent permit, without consulting the receipt.
Handoff(i) ==
    /\ phase[i] = "dispatching" /\ ticket[i] = "armed" /\ i \notin fenced
    /\ external' = external \cup {i}
    /\ ticket' = [ticket EXCEPT ![i] = "spent"]
    /\ UNCHANGED <<choices, args, phase, claim, target, effects, live, reply, fenced, canceled, providerCustody>>

Spawn(i) ==
    /\ i \in external /\ effects[i] < 2
    /\ effects' = [effects EXCEPT ![i] = @ + 1]
    /\ live' = [live EXCEPT ![i] = @ + 1]
    /\ external' = external \ {i} /\ providerCustody' = providerCustody \cup {i}
    /\ UNCHANGED <<choices, args, phase, claim, target, ticket, reply, fenced, canceled>>

\* Gateway death invalidates only the local ticket. External permits, durable
\* claims, cancellation tombstones and the provider's effects survive.
Crash ==
    /\ \E i \in Ids : ticket[i] # None
    /\ ticket' = [i \in Ids |-> None]
    /\ UNCHANGED <<choices, args, phase, claim, target, effects, live, reply, recovery>>

\* Restart can establish that the gateway no longer knows the result. It
\* does not settle the external permit or transfer writer custody.
MarkUnresolved(i) ==
    LET k == Key(i, args[i]) IN
    /\ phase[i] = "dispatching" /\ ticket[i] = None /\ claim[k] = i
    /\ phase' = [phase EXCEPT ![i] = "unresolved"]
    /\ claim' = IF Weak = "dropUnknownClaim" THEN [claim EXCEPT ![k] = None] ELSE claim
    /\ UNCHANGED <<choices, args, target, ticket, effects, live, reply, recovery>>

\* Observing a matching provider/thread and incarnation is distinct from
\* spawning. This positive witness is available even after a reply was lost.
Confirm(i) ==
    /\ AwaitingProof(i) /\ live[i] = 1 /\ i \in providerCustody
    /\ claim[Key(i, args[i])] = i
    /\ phase' = [phase EXCEPT ![i] = "created"]
    /\ target' = [target EXCEPT ![i] = i]
    /\ UNCHANGED <<choices, args, claim, ticket, effects, live, reply, recovery>>

Exit(i) ==
    /\ live[i] > 0 /\ live' = [live EXCEPT ![i] = @ - 1]
    /\ UNCHANGED <<choices, args, phase, claim, target, ticket, effects, reply, recovery>>

\* A provider daemon may retain its writer even after the local worker exits.
ReleaseProvider(i) ==
    /\ i \in providerCustody /\ live[i] = 0
    /\ providerCustody' = providerCustody \ {i}
    /\ UNCHANGED <<choices, args, phase, claim, target, ticket, effects, live, reply, external, fenced, canceled>>

\* This action abstracts affirmative proof of release of the exact generation
\* and its surviving writer lease. Absence of a PID, elapsed time or loss of
\* the gateway does not enable it. A historical created receipt stays created.
ProveExit(i) ==
    LET k == Key(i, args[i]) IN
    /\ claim[k] = i /\ effects[i] > 0 /\ live[i] = 0
    /\ ticket[i] # "armed" /\ i \notin external /\ i \notin providerCustody
    /\ claim' = [claim EXCEPT ![k] = None]
    /\ phase' = [phase EXCEPT ![i] = IF AwaitingProof(i) THEN "ended-unconfirmed" ELSE @]
    /\ UNCHANGED <<choices, args, target, ticket, effects, live, reply, recovery>>

\* A positive external fence excludes every delayed executor for this launch.
\* Fencing an unconsumed permit does not stop a running provider. The fenced
\* receipt is durable and scoped to the exact generation. Timeouts cannot
\* execute this action. A transport without a fence can stutter indefinitely.
FenceExecutor(i) ==
    /\ AwaitingProof(i) /\ i \notin fenced
    /\ external' = external \ {i} /\ fenced' = fenced \cup {i}
    /\ ticket' = [ticket EXCEPT ![i] = None]
    /\ UNCHANGED <<choices, args, phase, claim, target, effects, live, reply, canceled, providerCustody>>

\* After the fence, a complete adapter witness can prove *never accepted*,
\* including promptly exited effects. A negative live-process lookup cannot.
\* Receipt plus claim release is one transaction. Never re-arm this launch id.
ProveNoBirth(i) ==
    LET k == Key(i, args[i]) IN
    /\ AwaitingProof(i) /\ claim[k] = i
    /\ (i \in fenced \/ Weak = "unfencedAbsence")
    /\ ((Complete(i) /\ effects[i] = 0) \/ (Weak = "liveOnly" /\ live[i] = 0))
    /\ phase' = [phase EXCEPT ![i] = "not-born"]
    /\ claim' = [claim EXCEPT ![k] = None]
    /\ UNCHANGED <<choices, args, target, ticket, effects, live, reply, recovery>>

\* Separate proof: this exact launch can no longer act, and neither its local
\* executor nor its provider retains a writer. History may still be unknowable.
\* This releases the writer claim without ever certifying that nothing started.
ProveQuiescent(i) ==
    LET k == Key(i, args[i]) IN
    /\ AwaitingProof(i) /\ claim[k] = i /\ i \in fenced /\ ~Complete(i)
    /\ CustodyAvailable(i) /\ live[i] = 0
    /\ (i \notin providerCustody \/ Weak = "localExit")
    /\ phase' = [phase EXCEPT ![i] = "quiesced-unknown"]
    /\ claim' = [claim EXCEPT ![k] = None]
    /\ UNCHANGED <<choices, args, target, ticket, effects, live, reply, recovery>>

\* Exact cancellation may arrive before the original child request. A single
\* destination transaction seals the admission even when no launch row exists.
\* A dispatching child remains pending until its independent proof settles.
CancelAdmission ==
    LET i == "a"  k == Key(i, args[i]) IN
    /\ ~canceled /\ phase[i] \in {"absent", "reserved", "not-born"}
    /\ canceled' = TRUE
    /\ phase' = IF phase[i] = "reserved" THEN [phase EXCEPT ![i] = "canceled"] ELSE phase
    /\ claim' = IF phase[i] = "reserved" THEN [claim EXCEPT ![k] = None] ELSE claim
    /\ UNCHANGED <<choices, args, target, ticket, effects, live, reply, external, fenced, providerCustody>>

\* A read or identical PUT observes the same durable result. A changed PUT
\* conflicts. The client may lose any response and keep its original request.
Observe(c) ==
    LET i == idOf[c] IN
    /\ (phase[i] # "absent" \/ (i = "a" /\ canceled))
    /\ reply' = [reply EXCEPT ![c] = IF phase[i] = "absent" THEN "canceled" ELSE
                      IF args[i] # argOf[c] THEN "conflict" ELSE phase[i]]
    /\ UNCHANGED <<choices, args, phase, claim, target, ticket, effects, live, recovery>>

LoseReply(c) ==
    /\ reply[c] # None /\ reply' = [reply EXCEPT ![c] = None]
    /\ UNCHANGED <<choices, args, phase, claim, target, ticket, effects, live, recovery>>

\* Negative control. A client resends its original UUID and immutable bytes.
\* Mistaking a lost executor ticket for nondispatch grants a second spawn.
Retry(c) ==
    LET i == idOf[c] IN
    /\ Weak = "retry" /\ i \notin fenced /\ phase[i] = "dispatching" /\ args[i] = argOf[c]
    /\ ticket[i] = None /\ effects[i] < 2
    /\ ticket' = [ticket EXCEPT ![i] = "armed"]
    /\ UNCHANGED <<choices, args, phase, claim, target, effects, live, reply, recovery>>

Next == Crash \/ CancelAdmission
    \/ (\E c \in Clients : Reserve(c) \/ Reattach(c) \/ Observe(c) \/ LoseReply(c) \/ Retry(c))
    \/ (\E i \in Ids : Arm(i) \/ Handoff(i) \/ Spawn(i) \/ MarkUnresolved(i) \/ Confirm(i) \/ Exit(i) \/ ProveExit(i)
                    \/ ReleaseProvider(i) \/ FenceExecutor(i) \/ ProveNoBirth(i) \/ ProveQuiescent(i))
Spec == Init /\ [][Next]_vars

AtMostOneDispatch == \A i \in Ids : effects[i] <= 1
ExclusiveWriter == \A i \in Ids : (live[i] > 0 \/ i \in providerCustody) => claim[Key(i, args[i])] = i
ReceiptWitness == \A i \in Ids : phase[i] \in {"created", "reattached"} =>
    /\ target[i] \in Ids /\ effects[target[i]] = 1 /\ phase[target[i]] = "created"
    /\ args[target[i]] = args[i]
    /\ (phase[i] = "reattached" => target[i] # i /\ effects[i] = 0)
ReplyIdentity == \A c \in Clients : reply[c] # None =>
    ((reply[c] = "conflict") <=> (args[idOf[c]] # None /\ args[idOf[c]] # argOf[c]))
NeverBorn == \A i \in Ids : phase[i] = "not-born" => effects[i] = 0
ValidAbsence == \A i \in Ids : phase[i] = "not-born" => Complete(i) /\ i \in fenced
RecoveryClaim == \A i \in Ids :
    /\ (AwaitingProof(i) => claim[Key(i, args[i])] = i)
    /\ (phase[i] \in {"not-born", "quiesced-unknown"} => claim[Key(i, args[i])] # i)
    /\ (phase[i] = "quiesced-unknown" => i \in fenced /\ CustodyAvailable(i))
CanceledNeverBorn == canceled => effects["a"] = 0 /\ phase["a"] # "reattached"
\* Enabledness checks availability once *all* evidence is present, without
\* promising the environment can eventually obtain the evidence.
CanSettle == \A i \in Ids :
    (AwaitingProof(i) /\ Complete(i) /\ i \in fenced /\ effects[i] = 0)
        => ENABLED ProveNoBirth(i)
ArgsStable == [][\A i \in Ids : args[i] # None => args'[i] = args[i]]_vars
=============================================================================
