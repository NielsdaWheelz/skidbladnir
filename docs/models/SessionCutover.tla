--------------------------- MODULE SessionCutover ---------------------------
EXTENDS Naturals
CONSTANT Weak
Slots == {"native", "managed"}
None == <<>>

\* mode is a durable publication decision. fenced means *every* old ingress
\* has been excluded at its mutation boundary. A viewer connection is neither
\* a writer nor a witness. Reconnects do not change any variable here.
VARIABLES mode, fenced, epoch, boot, online, queued, inFlight, legacyRev,
          staged, seen, live, published, bindings, bindingBoot, staleWrite, wrongRoute
store == <<mode, fenced, epoch, legacyRev, published, bindings, bindingBoot>>
outside == <<boot, queued, inFlight, live>>
memory == <<online, staged, seen>>
audit == <<staleWrite, wrongRoute>>
vars == <<store, outside, memory, audit>>
EmptyProofs == [s \in Slots |-> None]
Ticket == <<boot, epoch>>

Init ==
    /\ mode = "legacy" /\ fenced = FALSE /\ epoch = 0 /\ boot = 0
    /\ online = TRUE /\ queued = None /\ inFlight = FALSE /\ legacyRev = 0
    /\ staged = None /\ seen = EmptyProofs /\ live = Slots
    /\ published = FALSE /\ bindings = {} /\ bindingBoot = 2
    /\ staleWrite = FALSE /\ wrongRoute = FALSE

QueueOld ==
    /\ online /\ mode = "legacy" /\ queued = None
    /\ queued' = Ticket
    /\ UNCHANGED <<store, boot, inFlight, live, memory, audit>>

\* An already queued request can reach the old mutator after admission closes.
\* The fence (or a replaced generation) revokes that possibility. Work already
\* dispatched must instead drain before the real fence can be acknowledged.
BeginOld ==
    /\ online /\ ~fenced /\ queued # None /\ ~inFlight /\ legacyRev < 2
    /\ (queued = Ticket \/ (Weak = "staleEpoch" /\ queued[1] = boot))
    /\ inFlight' = TRUE /\ queued' = None
    /\ staleWrite' = (staleWrite \/ queued # Ticket)
    /\ UNCHANGED <<store, boot, live, memory, wrongRoute>>
FinishOld ==
    /\ inFlight /\ legacyRev' = legacyRev + 1 /\ inFlight' = FALSE
    /\ staleWrite' = (staleWrite \/ mode = "sqlite")
    /\ UNCHANGED <<mode, fenced, epoch, published, bindings, bindingBoot,
                    boot, queued, live, memory, wrongRoute>>

Gate ==
    /\ online /\ mode = "legacy" /\ mode' = "gated"
    /\ UNCHANGED <<fenced, epoch, legacyRev, published, bindings, bindingBoot,
                    outside, memory, audit>>
Fence ==
    /\ online /\ mode = "gated" /\ ~inFlight /\ fenced' = TRUE
    /\ UNCHANGED <<mode, epoch, legacyRev, published, bindings, bindingBoot,
                    outside, memory, audit>>
Snapshot ==
    /\ online /\ mode = "gated" /\ staged' = <<boot, epoch, legacyRev>>
    /\ UNCHANGED <<store, outside, online, seen, audit>>
Observe(s) ==
    /\ online /\ mode # "legacy"
    /\ seen' = [seen EXCEPT ![s] = <<boot, s \in live>>]
    /\ UNCHANGED <<store, outside, online, staged, audit>>

\* A missing observation or an exit after observation blocks publication.
\* Positive exit evidence can discharge a missing occupant. SQL publication
\* atomically installs every surviving binding, its exact boot, and authority.
Publish ==
    /\ online /\ mode = "gated" /\ (fenced \/ Weak = "unfenced")
    /\ staged = <<boot, epoch, legacyRev>>
    /\ (Weak = "missingProof" \/ (\A s \in Slots : seen[s] = <<boot, s \in live>>))
    /\ mode' = "sqlite" /\ published' = TRUE
    /\ bindings' = live /\ bindingBoot' = boot
    /\ UNCHANGED <<fenced, epoch, legacyRev, outside, memory, audit>>

\* A prepublication abort can reopen old ingress under a new epoch. SQL stays
\* authoritative after publication, including a crash before its first write.
Rollback ==
    /\ online /\ epoch < 1 /\ ~inFlight
    /\ (mode = "gated" \/ (Weak = "rollback" /\ mode = "sqlite"))
    /\ mode' = "legacy" /\ epoch' = epoch + 1 /\ fenced' = FALSE
    /\ staged' = None /\ seen' = EmptyProofs
    /\ UNCHANGED <<legacyRev, published, bindings, bindingBoot, outside, online, audit>>

Crash ==
    /\ online /\ online' = FALSE /\ staged' = None /\ seen' = EmptyProofs
    /\ UNCHANGED <<store, outside, audit>>
Recover ==
    /\ ~online /\ online' = TRUE
    /\ UNCHANGED <<store, outside, staged, seen, audit>>

\* Only events outside the migration can end the old runtime. A new host boot
\* can reuse both numerical addresses for unrelated processes. A late packet
\* in queued retains its old boot and authority epoch.
Exit(s) ==
    /\ s \in live /\ live' = live \ {s}
    /\ UNCHANGED <<store, boot, queued, inFlight, memory, audit>>
Reboot ==
    /\ boot = 0 /\ boot' = 1 /\ live' = {} /\ inFlight' = FALSE
    /\ online' = FALSE /\ staged' = None /\ seen' = EmptyProofs
    /\ UNCHANGED <<store, queued, audit>>

UseAdopted(s) ==
    /\ online /\ mode = "sqlite" /\ s \in bindings
    /\ (s \in live \/ boot = 1)
    /\ (Weak = "addressOnly" \/
          (bindingBoot = boot /\ s \in live /\ seen[s] = <<boot, TRUE>>))
    /\ wrongRoute' = (wrongRoute \/ bindingBoot # boot \/ s \notin live)
    /\ UNCHANGED <<store, outside, memory, staleWrite>>

Next == QueueOld \/ BeginOld \/ FinishOld \/ Gate \/ Fence \/ Snapshot \/ Publish
        \/ Rollback \/ Crash \/ Recover \/ Reboot
        \/ (\E s \in Slots : Observe(s) \/ Exit(s) \/ UseAdopted(s))
Spec == Init /\ [][Next]_vars
OneAuthority == ~staleWrite
PublicationSurvives == published => mode = "sqlite"
ExactBinding == ~wrongRoute
PublicationAttested == [][(mode # "sqlite" /\ mode' = "sqlite") =>
    /\ staged = <<boot, epoch, legacyRev>>
    /\ (\A s \in Slots : seen[s] = <<boot, s \in live>>)
    /\ bindings' = live /\ bindingBoot' = boot]_vars
PreserveRunning == [][(live' = live) \/ Reboot \/ (\E s \in Slots : Exit(s))]_vars
=============================================================================
