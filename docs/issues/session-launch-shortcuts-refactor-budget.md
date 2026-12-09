# launch shortcut refactor budget

the joined implementation exceeds the [spec’s](../session-launch-shortcuts.md) budget for replacing existing paths. the owner directed us to finish the work without blocking on this miss if the reduction is not feasible within scope. the counts remain useful for a later cleanup. the decision does not authorize deployment.

at `61d40d58`, the 21 frozen candidate symbols went from 1,189 to 1,185 nonblank lines and from 268 to 278 control sites at their old names. that excludes moved helpers and therefore understates cost. for example, `parkNative` went from 28 lines to 37 including its two extracted parts, and `startTerminal` went from 46 to 60 including its prepared sender. a control site here is an `if`, `for` or `case`. boolean guards are counted separately.

across all 33 changed production go files at `d2e6268e`, including new behavior, nonblank lines grew from 13,456 to 14,917. control sites and short-circuit guards grew from 4,337 to 4,776. compare those commits to `ffcd26a9`, excluding test files and counting moved code once. this broader census is not the replaced-path denominator.

after the live focus and resize fixes at `ab19267c`, 34 production go files grew from 13,654 to 15,270 nonblank lines and from 4,385 to 4,868 control sites and short-circuit guards. the whole go diff, including existing test updates, adds 2,017 lines and deletes 276.

a later refactor can close the gap with a comparable census. do not enlarge this change or weaken its behavior to meet the count.
