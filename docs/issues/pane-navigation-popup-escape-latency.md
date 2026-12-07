# checkout popup escape missed the pane navigation latency gate

on macbook, `17e6ad1f` opened the selected owned checkout diff in 121.80 ms.
a lone escape restored the original sidebar during the subsequent wait, after
the 400 ms deadline. the native shell received no bytes. the named rehearsal
`skid-pane-nav-owned-file-popup-diagnostic` exited 1 and removed its private
gateway, fixture and detached checkout.

the pinned tmux parser can extend an isolated partial escape to 500 ms while
terminal queries are pending, even with `escape-time 0`. the test used an outer
tmux seat and recorded the grid. it did not establish which parser held escape
or whether a supported physical emulator would reproduce the delay.

resolve by capturing the same lone escape from seat input to the restored
sidebar on a supported emulator, with terminal query traffic recorded. if the
delay reproduces, repair the input owner responsible for it. pass the under
400 ms maximum over ten observations and verify the guest inbox stays empty.
