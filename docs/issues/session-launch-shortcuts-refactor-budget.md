# launch shortcut refactor budget

the joined implementation exceeds the [spec’s](../session-launch-shortcuts.md) budget for replacing existing paths. do not activate it on the strength of functional tests alone.

at `61d40d58`, the 21 frozen candidate symbols went from 1,189 to 1,185 nonblank lines and from 268 to 278 control sites at their old names. that excludes moved helpers and therefore understates cost. for example, `parkNative` went from 28 lines to 37 including its two extracted parts, and `startTerminal` went from 46 to 60 including its prepared sender. a control site here is an `if`, `for` or `case`. boolean guards are counted separately.

across all 33 changed production go files at `d2e6268e`, including new behavior, nonblank lines grew from 13,456 to 14,917. control sites and short-circuit guards grew from 4,337 to 4,776. compare those commits to `ffcd26a9`, excluding test files and counting moved code once. this broader census is not the replaced-path denominator.

resolution requires a joined revision that meets both replaced-path limits with a reproducible census, or an explicit owner decision to change the budget before activation.
