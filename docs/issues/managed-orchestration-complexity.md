# managed orchestration caller reduction

the owner deferred the 5× reduction while qualification and cutover proceed. the shortfall leaves more caller-side state and control flow to maintain.

the measured skid paths grew from 1,052 to 1,759 lines and 251 to 404 decisions at `766b262e`. the measured jarvis paths grew from 2,326 to 2,583 lines and 346 to 407 decisions at `8d21d1e6`. the [cutover record](managed-orchestration-cutover.md#complexity) retains the measurement scope and manifests.

close when both caller cohorts reach one fifth of their baseline lines and decisions, including moved code, with the exact delivery, recovery and custody contracts still verified.
