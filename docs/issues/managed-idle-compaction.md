# claude compaction on return

manual compaction works on both providers. stable t3 also offers a choice when someone returns to a large, idle claude conversation and can compact before cache expiry when the user enables that setting. skid's manual action alone does not cover those cases.

at t3 v0.1.13, the stale-thread suggestion starts at 200,000 tokens and uses the reported cache lifetime or a 70-minute fallback. the separate before-expiry policy needs a known expiry, a completed eligible run and no interfering background work. the claude adapter can also receive a native resume dialog. [client rules](https://github.com/pingdotgg/t3code/blob/bc0f04da94f64b5e487c598761a43b4cf06b2ac9/packages/client-runtime/src/state/contextWindow.ts) · [host rules](https://github.com/pingdotgg/t3code/blob/bc0f04da94f64b5e487c598761a43b4cf06b2ac9/apps/server/src/orchestration-v2/IdleCompaction.ts)

close when a signed claude session can keep its context or compact once through the ordinary client after returning, a fresh or small session stays quiet, and opt-in before-expiry compaction respects the original run, provider and pending work across a restart.
