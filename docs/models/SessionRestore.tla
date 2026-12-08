--------------------------- MODULE SessionRestore ---------------------------
EXTENDS Naturals
CONSTANTS CheckIncarnation, CheckEffectOwner

\* One host, one writer scope, one predecessor operation key and one fresh
\* operation key. The origin generation is part of each immutable key. The
\* restore procedure mints generation 1 independently of the copied store.
VARIABLES gen, row, saved, pending, effects, effectsAtFence, local, provider, fenced, canProve,
          route, fresh, observation
vars == <<gen, row, saved, pending, effects, effectsAtFence, local, provider, fenced, canProve,
          route, fresh, observation>>
Init ==
    /\ gen = 0 /\ row = "absent" /\ saved = "none" /\ pending = "none"
    /\ effects = 0 /\ effectsAtFence = 0 /\ local = FALSE /\ provider = FALSE /\ fenced = FALSE /\ canProve \in BOOLEAN
    /\ route = "gated" /\ fresh = FALSE /\ observation = "none"

Backup ==
    /\ gen = 0 /\ saved = "none" /\ row \in {"absent", "reserved"}
    /\ saved' = row
    /\ UNCHANGED <<gen, row, pending, effects, effectsAtFence, local, provider, fenced,
                    canProve, route, fresh, observation>>

\* Both entrances need the generation guard. PUT may arrive late with an
\* absent row. The scheduler can see a restored reservation without a PUT.
OldPut ==
    /\ (gen = 0 \/ (~CheckIncarnation /\ route = "free" /\ ~fresh))
    /\ row = "absent" /\ row' = "reserved"
    /\ UNCHANGED <<gen, saved, pending, effects, effectsAtFence, local, provider, fenced,
                    canProve, route, fresh, observation>>
ArmOld ==
    /\ (gen = 0 \/ (~CheckIncarnation /\ route = "free" /\ ~fresh))
    /\ row = "reserved" /\ pending = "none"
    /\ row' = "dispatching"
    /\ pending' = IF gen = 0 THEN "predecessor" ELSE "reissued"
    /\ UNCHANGED <<gen, saved, effects, effectsAtFence, local, provider, fenced,
                    canProve, route, fresh, observation>>
Spawn ==
    /\ pending # "none" /\ effects < 2 /\ pending' = "none"
    /\ ~(CheckEffectOwner /\ fenced /\ pending = "predecessor")
    /\ effects' = effects + 1 /\ local' = TRUE /\ provider' = TRUE
    /\ UNCHANGED <<gen, row, saved, effectsAtFence, fenced, canProve, route, fresh, observation>>
RecordOld ==
    /\ gen = 0 /\ row = "dispatching" /\ local /\ row' = "opened"
    /\ UNCHANGED <<gen, saved, pending, effects, effectsAtFence, local, provider, fenced,
                    canProve, route, fresh, observation>>

\* Neither a pending external effect nor the provider's writer lease rolls
\* back when durable skid rows do. A missing launch can have already completed.
Restore ==
    /\ gen = 0 /\ saved # "none" /\ gen' = 1 /\ row' = saved
    /\ UNCHANGED <<saved, pending, effects, effectsAtFence, local, provider, fenced,
                    canProve, route, fresh, observation>>
ReadOld ==
    /\ gen = 1
    /\ observation' = IF canProve /\ local /\ provider THEN "witnessed" ELSE "unknown"
    /\ UNCHANGED <<gen, row, saved, pending, effects, effectsAtFence, local, provider, fenced,
                    canProve, route, fresh>>
Fence ==
    /\ gen = 1 /\ ~fenced /\ fenced' = TRUE
    /\ effectsAtFence' = effects
    /\ UNCHANGED <<gen, row, saved, pending, effects, local, provider, canProve,
                    route, fresh, observation>>
ExitLocal ==
    /\ local /\ local' = FALSE
    /\ UNCHANGED <<gen, row, saved, pending, effects, effectsAtFence, provider, fenced,
                    canProve, route, fresh, observation>>
ReleaseProvider ==
    /\ ~local /\ provider /\ provider' = FALSE
    /\ UNCHANGED <<gen, row, saved, pending, effects, effectsAtFence, local, fenced,
                    canProve, route, fresh, observation>>

\* Evidence covers the entire affected writer scope, including a worker absent
\* from this snapshot. A process or pid alone cannot release provider custody.
Reconcile ==
    /\ gen = 1 /\ fenced /\ canProve /\ ~fresh /\ pending \in {"none", "predecessor"}
    /\ (local = provider)
    /\ route' = IF local THEN "adopted" ELSE "free"
    /\ UNCHANGED <<gen, row, saved, pending, effects, effectsAtFence, local, provider, fenced,
                    canProve, fresh, observation>>
StartFresh ==
    /\ gen = 1 /\ route = "free" /\ ~fresh /\ fresh' = TRUE
    /\ UNCHANGED <<gen, row, saved, pending, effects, effectsAtFence, local, provider, fenced,
                    canProve, route, observation>>
Next == Backup \/ OldPut \/ ArmOld \/ Spawn \/ RecordOld \/ Restore \/ ReadOld
        \/ Fence \/ ExitLocal \/ ReleaseProvider \/ Reconcile \/ StartFresh
Spec == Init /\ [][Next]_vars

AtMostOneOldEffect == effects <= 1
OldKeysObserveOnly == gen = 1 => row = saved
TruthfulObservation == observation = "witnessed" => effects > 0
FreshAfterProof == fresh => fenced /\ canProve /\ ~local /\ ~provider /\ pending \in {"none", "predecessor"}
NoDispatchAfterFence == fenced => effects = effectsAtFence
=============================================================================
