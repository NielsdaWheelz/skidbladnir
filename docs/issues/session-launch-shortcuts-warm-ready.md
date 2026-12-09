# warm shell readiness can exceed 400 ms

the shortcut and confirmation acknowledge input promptly. the exact new terminal frame still misses the warm readiness target on a busy macbook. the feature is not deployed.

a paired rehearsal on december 8 used the same tty and launch fixture. the earlier `d2e6268e` produced 29 readiness observations and missed 400 ms 11 times, peaking at 1,274 ms. `ab19267c` missed 4 of 30 and peaked at 1,630 ms. all four were in the browser. direct entry passed 10 of 10, peaking at 284 ms rounded up. the largest confirmation feedback time in either run was 75 ms rounded up. an earlier candidate sample spent 418 ms in a single host launch put. another delay was after terminal connection began, not before dispatch. the paired run shows the tail precedes the focus fix. it does not establish the cause of the slowest sample or qualify the target.

reproduce with the warm-confirm live journey in the [qualification spec](../session-launch-shortcuts.md). qualify on the final revision with at least ten exact frames per warm shell entry route under the 400 ms bound. if an outlier persists, separate host receipt time, first terminal bytes and local paint before optimizing. do not trade away receipt durability or admit keys before paint.

a browser-only repeat under continued host load missed 5 of 20, with all confirmation feedback below 52 ms and a 2,346 ms peak for exact readiness. retain the temporary journeys until qualification closes.
