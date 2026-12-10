---------------------------- MODULE LaunchReceipt ----------------------------
\* One desktop launch intent and its durable receipt (desktop-bar.md §6.5, D7).
\* The receipt seals key k1 with request bytes b1, is synced, then PUT. Any
\* unobserved or stalled key resolves by re-PUTting b1 under k1. The host owns
\* idempotence: one record per key, bound to the first bytes it accepted.
\* Host cancellation is SessionLaunch.tla's
\* CancelAdmission; this model assumes its tombstone, and a weak config drops it.
EXTENDS Naturals
CONSTANTS Weak, MaxLoss, MaxCrash

Keys == {"k1", "k2"}        \* k2 is reachable only in the fresh-key weak variant
Bytes == {"b1", "b2"}       \* b2: the same intent encoded again
Sealed == "b1"
None == "none"
Absent == [ph |-> "absent", by |-> None, own |-> None]
Final == {"opened", "refused", "canceled"}

VARIABLES
    disk,     \* receipt file: none | volatile (written, not synced) | durable | retired (deleted after settling)
    mark,     \* a hypothetical Phase field: prepared | dispatched (written only in the trustPrepared variant)
    pc,       \* client: editing | sealed | await | down | adopted | settled | abandoned | lost
    key,      \* the key the client holds for this intent
    view,     \* last reply the client holds
    net,      \* PUTs in flight, <<key, bytes>>; a request may be delayed, dropped, or overtaken
    rec,      \* host: one record per key: phase, bound bytes, owning device
    driving,  \* host: keys with a PUT handler past reserve (lost on gateway restart)
    tomb,     \* host: cancellation tombstone for k1's child admission (the parent closed)
    stale,    \* host store incarnation rotated by a restore
    replaced, \* the pinned destination enrollment can no longer be reached
    parentLost, \* the pinned parent enrollment can no longer be reached
    invalid,  \* a definite pre-reservation rejection of the immutable request
    me,       \* this desktop's device identity, as the host sees it
    losses, crashes,
    sent, births, everCanceled, reput, lostParentReadFinal   \* ghosts
env == <<tomb, stale, me, replaced, invalid, parentLost>>
faults == <<losses, crashes>>
ghosts == <<sent, births, everCanceled, reput, lostParentReadFinal>>
vars == <<disk, mark, pc, key, view, net, rec, driving, env, faults, ghosts>>

Init ==
    /\ disk = "none" /\ mark = "prepared" /\ pc = "editing" /\ key = "k1" /\ view = None
    /\ net = {} /\ rec = [k \in Keys |-> Absent] /\ driving = {}
    /\ invalid \in BOOLEAN /\ replaced = FALSE /\ parentLost = FALSE
    /\ tomb = FALSE /\ stale = FALSE /\ me = "old"
    /\ losses = 0 /\ crashes = 0
    /\ sent = {} /\ births = [k \in Keys |-> 0] /\ everCanceled = FALSE /\ reput = FALSE
    /\ lostParentReadFinal = FALSE

\* ---------------------------------------------------------------- client

Seal ==
    /\ pc = "editing"
    /\ disk' = "volatile" /\ pc' = "sealed"
    /\ UNCHANGED <<mark, key, view, net, rec, driving, env, faults, ghosts>>

Sync ==
    /\ pc = "sealed" /\ disk = "volatile"
    /\ disk' = "durable"
    /\ UNCHANGED <<mark, pc, key, view, net, rec, driving, env, faults, ghosts>>

Send(k, b) ==
    /\ net' = net \cup {<<k, b>>}
    /\ sent' = sent \cup {<<k, b>>}
    /\ view' = None

\* The file is synced before the PUT.
FirstPut ==
    /\ pc = "sealed"
    /\ disk = "durable" \/ (Weak = "putBeforeSync" /\ disk = "volatile")
    /\ ~parentLost
    /\ Send(key, Sealed)
    /\ pc' = "await"
    /\ UNCHANGED <<disk, mark, key, rec, driving, env, faults, births, everCanceled, reput, lostParentReadFinal>>

\* A hypothetical Phase field, rewritten after the PUT. Only trustPrepared writes it.
Mark ==
    /\ Weak = "trustPrepared"
    /\ pc = "await" /\ mark = "prepared" /\ disk = "durable"
    /\ mark' = "dispatched"
    /\ UNCHANGED <<disk, pc, key, view, net, rec, driving, env, faults, ghosts>>

RePutViews ==
    CASE Weak = "noRePut" -> {}
      [] Weak = "onlyUnobserved" -> {"unobserved"}
      [] OTHER -> {"unobserved", "reserved"}

\* D7. An unobserved or stalled key resolves by re-PUTting the sealed bytes
\* under the same key. The host fingerprints and deduplicates.
RePut ==
    /\ pc = "await" /\ view \in RePutViews
    /\ ~parentLost
    /\ LET k == IF Weak = "freshKey" THEN "k2" ELSE key
           b == IF Weak = "reseal" THEN "b2" ELSE Sealed
       IN Send(k, b) /\ key' = k
    /\ reput' = TRUE
    /\ UNCHANGED <<disk, mark, pc, rec, driving, env, faults, births, everCanceled, lostParentReadFinal>>

\* Recovery reads capabilities, then GETs. Unobserved under an incarnation the
\* client already saw rotated is "gone": absent after the rotation, so never
\* creatable (put answers ErrIncarnation). capsAfterGet reads them afterwards.
HostView(k) ==
    IF replaced THEN "notOwned"
    ELSE IF rec[k].ph = "absent" THEN (IF stale /\ Weak # "capsAfterGet" THEN "gone" ELSE "unobserved")
    ELSE IF rec[k].own # me THEN "notOwned"
    ELSE rec[k].ph

\* The failed parent reservation forbids a PUT. Recheck the destination
\* and preserve any final disposition it can still establish.
CheckLostParent ==
    /\ parentLost
    /\ \/ pc = "sealed" /\ disk = "durable"
       \/ pc = "await" /\ view \in RePutViews
    /\ pc' = "await"
    /\ LET read == HostView(key) IN
       /\ lostParentReadFinal' = (read \in Final)
       /\ view' = IF Weak # "discardFinal" /\ read \in Final THEN read ELSE "parentLost"
    /\ UNCHANGED <<disk, mark, key, net, rec, driving, env, faults, sent, births, everCanceled, reput>>

\* GET never fingerprints. A conflicting PUT reply is resolved by GET.
GetViews == {None, "conflict", "unresolved"} \cup ({"unobserved", "reserved"} \ RePutViews)
Get ==
    /\ pc = "await" /\ view \in GetViews
    /\ LET read == HostView(key) IN
       view' = CASE view = "conflict" /\ read = "unobserved" -> "rejected"
                 [] view = "conflict" /\ read = "reserved" -> None
                 [] OTHER -> read
    /\ UNCHANGED <<disk, mark, pc, key, net, rec, driving, env, faults, ghosts>>

Adopt ==
    /\ pc = "await" /\ view = "opened"
    /\ pc' = "adopted" /\ disk' = "retired"
    /\ UNCHANGED <<mark, key, view, net, rec, driving, env, faults, ghosts>>

\* A key absent after a rotation can never be created: the host answers
\* ErrIncarnation, and a delayed original PUT gets the same.
Settle ==
    /\ pc = "await"
    /\ \/ view \in {"refused", "canceled", "gone", "rejected"}
       \/ view = "unobserved" /\ stale /\ Weak = "capsAfterGet"
       \/ view = "unobserved" /\ Weak = "settleUnobserved"
    /\ pc' = "settled"
    /\ disk' = IF Weak = "keepRefused" THEN disk ELSE "retired"
    /\ UNCHANGED <<mark, key, view, net, rec, driving, env, faults, ghosts>>

\* ErrLaunchOwner: the record exists under the old device. The outcome is
\* unknowable from here, not refused.
Abandon ==
    /\ pc = "await" /\ view \in {"notOwned", "parentLost"}
    /\ pc' = "abandoned" /\ disk' = "retired"
    /\ UNCHANGED <<mark, key, view, net, rec, driving, env, faults, ghosts>>

Crash ==
    /\ crashes < MaxCrash
    /\ pc \in {"sealed", "await", "settled"} /\ disk \in {"volatile", "durable"}
    /\ pc' = "down" /\ view' = None
    /\ disk' = IF disk = "volatile" THEN "none" ELSE disk
    /\ crashes' = crashes + 1
    /\ UNCHANGED <<mark, key, net, rec, driving, env, losses, ghosts>>

\* Recovery starts from the durable receipt with a GET. trustPrepared reads
\* Phase = prepared as "never sent" and discards the receipt unasked.
Restart ==
    /\ pc = "down"
    /\ IF disk = "durable"
         THEN IF Weak = "trustPrepared" /\ mark = "prepared"
                THEN pc' = "settled" /\ disk' = "retired"
                ELSE pc' = "await" /\ UNCHANGED disk
         ELSE pc' = "lost" /\ UNCHANGED disk
    /\ UNCHANGED <<mark, key, view, net, rec, driving, env, faults, ghosts>>

\* ---------------------------------------------------------------- host

\* A reply reaches the client only if it is up and still holds that key.
Deliver(v, k) ==
    \/ /\ view' = IF pc = "await" /\ k = key THEN v ELSE view
       /\ UNCHANGED losses
    \/ /\ losses < MaxLoss /\ losses' = losses + 1
       /\ UNCHANGED view

\* PUT /v2/launches/{op} (lifecycle/launch.go put and reserve).
Process(m) ==
    LET k == m[1]  b == m[2]  r == rec[k] IN
    /\ m \in net
    /\ net' = net \ {m}
    /\ \/ /\ r.ph = "absent" /\ (stale \/ invalid)  \* definite rejection before reserve
          /\ Deliver("conflict", k) /\ UNCHANGED <<rec, driving>>
       \/ /\ r.ph = "absent" /\ ~invalid /\ ~stale /\ k = "k1" /\ tomb  \* reserve reads the canceled admission
          /\ rec' = [rec EXCEPT ![k] = [ph |-> "canceled", by |-> b, own |-> me]]
          /\ Deliver("canceled", k) /\ UNCHANGED driving
       \/ /\ r.ph = "absent" /\ ~invalid /\ ~stale /\ ~(k = "k1" /\ tomb)
          /\ rec' = [rec EXCEPT ![k] = [ph |-> "reserved", by |-> b, own |-> me]]
          /\ driving' = driving \cup {k}
          /\ UNCHANGED <<view, losses>>
       \/ /\ r.ph # "absent" /\ r.own # me                                \* ErrLaunchOwner
          /\ Deliver("notOwned", k) /\ UNCHANGED <<rec, driving>>
       \/ /\ r.ph # "absent" /\ r.own = me /\ r.by # b                    \* ErrLaunchConflict (fingerprint)
          /\ Deliver("conflict", k) /\ UNCHANGED <<rec, driving>>
       \/ /\ r.ph = "reserved" /\ r.own = me /\ r.by = b                  \* an identical PUT drives a stalled reservation
          /\ driving' = driving \cup {k}
          /\ UNCHANGED <<rec, view, losses>>
       \/ /\ r.ph \notin {"absent", "reserved"} /\ r.own = me /\ r.by = b  \* an identical PUT observes
          /\ Deliver(r.ph, k) /\ UNCHANGED <<rec, driving>>
    /\ UNCHANGED <<disk, mark, pc, key, env, crashes, ghosts>>

Drop(m) ==
    /\ m \in net /\ losses < MaxLoss
    /\ net' = net \ {m} /\ losses' = losses + 1
    /\ UNCHANGED <<disk, mark, pc, key, view, rec, driving, env, crashes, ghosts>>

\* arm + dispatch: at most one birth per record.
Drive(k) ==
    /\ k \in driving
    /\ driving' = driving \ {k}
    /\ IF rec[k].ph = "reserved"
         THEN \E out \in {"opened", "refused"} :
                /\ rec' = [rec EXCEPT ![k].ph = out]
                /\ births' = [births EXCEPT ![k] = @ + (IF out = "opened" THEN 1 ELSE 0)]
                /\ Deliver(out, k)
         ELSE /\ Deliver(rec[k].ph, k) /\ UNCHANGED <<rec, births>>
    /\ UNCHANGED <<disk, mark, pc, key, net, env, crashes, sent, everCanceled, reput, lostParentReadFinal>>

\* The gateway restarts between reserve and arm. Nothing sweeps the row.
HostCrash ==
    /\ crashes < MaxCrash /\ driving # {}
    /\ driving' = {} /\ crashes' = crashes + 1
    /\ UNCHANGED <<disk, mark, pc, key, view, net, rec, env, losses, ghosts>>

\* CancelBirth (lifecycle/admission.go): the parent closes before the child
\* is armed. Writes a tombstone even when no launch row exists yet.
Cancel ==
    /\ ~everCanceled /\ ~stale /\ rec["k1"].ph \in {"absent", "reserved"}
    /\ tomb' = TRUE /\ everCanceled' = TRUE
    /\ rec' = IF rec["k1"].ph = "reserved" THEN [rec EXCEPT !["k1"].ph = "canceled"] ELSE rec
    /\ UNCHANGED <<disk, mark, pc, key, view, net, driving, stale, me, replaced, invalid, parentLost, faults, sent, births, reput, lostParentReadFinal>>

\* Negative control: a retention sweep deletes the tombstone.
Forget ==
    /\ Weak = "forgetTombstone" /\ tomb
    /\ tomb' = FALSE
    /\ UNCHANGED <<disk, mark, pc, key, view, net, rec, driving, stale, me, replaced, invalid, parentLost, faults, ghosts>>

\* RotateRestored (lifecycle/restore.go): reserved launch rows become unresolved.
Restore ==
    /\ ~stale
    /\ stale' = TRUE /\ driving' = {}
    /\ rec' = [k \in Keys |-> IF rec[k].ph = "reserved" THEN [rec[k] EXCEPT !.ph = "unresolved"] ELSE rec[k]]
    /\ UNCHANGED <<disk, mark, pc, key, view, net, tomb, me, replaced, invalid, parentLost, faults, ghosts>>

\* Assumption A-restore: an unresolved row that was never armed settles as refused.
Resolve(k) ==
    /\ rec[k].ph = "unresolved"
    /\ rec' = [rec EXCEPT ![k].ph = "refused"]
    /\ UNCHANGED <<disk, mark, pc, key, view, net, driving, env, faults, ghosts>>

\* The desktop re-pairs: its device id, the launch owner, changes.
Reenroll ==
    /\ me = "old" /\ me' = "new"
    /\ UNCHANGED <<disk, mark, pc, key, view, net, rec, driving, tomb, stale, replaced, invalid, parentLost, faults, ghosts>>

\* Replacement severs access to the original host, even before its first row.
ReplaceHost ==
    /\ ~replaced /\ replaced' = TRUE
    /\ UNCHANGED <<disk, mark, pc, key, view, net, rec, driving, tomb, stale, me, invalid, parentLost, faults, ghosts>>

LoseParent ==
    /\ ~parentLost /\ parentLost' = TRUE
    /\ UNCHANGED <<disk, mark, pc, key, view, net, rec, driving, tomb, stale, me, invalid, replaced, faults, ghosts>>

Client == Seal \/ Sync \/ FirstPut \/ Mark \/ RePut \/ Get \/ CheckLostParent \/ Adopt \/ Settle \/ Abandon \/ Restart
Host == (\E m \in net : Process(m)) \/ (\E k \in Keys : Drive(k) \/ Resolve(k))
Next == Client \/ Host \/ Crash \/ HostCrash \/ Cancel \/ Forget \/ Restore \/ Reenroll \/ ReplaceHost \/ LoseParent
    \/ (\E m \in net : Drop(m))

Spec == Init /\ [][Next]_vars
\* Each host step is fair on its own: a busy client cannot starve Drive.
FairSpec == Spec /\ WF_vars(Client) /\ WF_vars(\E m \in net : Process(m))
    /\ \A k \in Keys : WF_vars(Drive(k)) /\ WF_vars(Resolve(k))

\* ---------------------------------------------------------------- properties

Used == {k \in Keys : \E b \in Bytes : <<k, b>> \in sent}
NeverBorn(k) ==
    \/ rec[k].ph \in {"refused", "canceled"}
    \/ rec[k].ph = "absent" /\ (invalid \/ stale \/ (k = "k1" /\ tomb))

\* The host binds every key this receipt used to the sealed bytes.
KeyBound == \A k \in Keys : rec[k].by \in {None, Sealed}
\* Every PUT, first or recovery, carries the sealed bytes.
SealedRePut == \A m \in sent : m[2] = Sealed
\* At most one birth for this intent (hence per key).
Once == births["k1"] + births["k2"] <= 1
\* A host record exists only for a receipt that survives a crash.
Custody == \A k \in Keys : rec[k].ph # "absent" => disk \in {"durable", "retired"}
\* The file is deleted only once the outcome is final and a birth was adopted,
\* or custody ends because an enrolled host or the device identity is lost.
RetiredSettled == disk = "retired" =>
    \/ pc = "abandoned" /\ (parentLost \/ replaced \/ \E k \in Used : rec[k].ph # "absent" /\ rec[k].own # me)
    \/ \A k \in Used : (rec[k].ph = "opened" /\ pc = "adopted") \/ NeverBorn(k)
LostParentPreservesFinal == pc = "abandoned" /\ view = "parentLost" => ~lostParentReadFinal
\* SessionLaunch.tla's CanceledNeverBorn, seen from the receipt.
CanceledHonoured == everCanceled => births["k1"] = 0

\* Every receipt is eventually deleted, unless it never became durable.
Settles == <>(disk = "retired" \/ pc = "lost")

\* Witness (expected to fail): recovery by re-PUT reaches an adopted birth.
NoRecoveredBirth == ~(reput /\ pc = "adopted" /\ births["k1"] = 1)
=============================================================================
