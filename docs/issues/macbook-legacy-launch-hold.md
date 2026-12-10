# three legacy macbook launches hold the provider marks rollout

the v0.41.5 desktop changes launch journals. the [upgrade procedure](../install.md#update) requires zero unsettled entries before the first upgrade. on macbook, v0.41.3 has three incomplete drafts, each with one native launch, a recorded birth target and no first input.

one exact-key observation per draft on 2026-12-10 left `…7c02cf41` unresolved with a historical effect target and no authoritative target. `…7bae68f8` and `…47c7d70c` remain dispatching and returned `LifecycleConflict (not_sent)` without a final receipt. the original journals remain in place. sanitised evidence is in macbook's `~/.local/state/dev-server/evidence/marks-20261210-dd55cf4d/legacy-launch-observations.jsonl` with sha256 `f291fc979bf7c4ddccd650e5cf2469e02589cc7d7ce39063634745d812d429c5`.

the gateway repair in [#564](https://github.com/NielsdaWheelz/skidbladnir/pull/564) permits an exact-key recovery check after updating the destination gateway while the old desktop stays open. resolved when the old desktop can prove and settle all three original operations, or the owner explicitly disposes of the preserved journals with their effects accounted for. finish the desktop upgrade and apply the labels after this gate clears.
