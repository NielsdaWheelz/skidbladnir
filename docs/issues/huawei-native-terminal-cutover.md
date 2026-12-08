# huawei native terminal cutover deferred

huawei was offline during the v0.39.0 cutover window on 2026-12-07. the owner approved upgrading the reachable fleet first. huawei's tmux servers still need a drain check, and native pane attachment there depends on the new tmux capability and gateway.

when huawei returns, check the installed gateway and the existing default and private tmux servers. preserve running panes until they exit, then use the same guarded retirement and install procedure as the reachable fleet. close this issue after the host reports the signed release or newer and a desktop visit proves the expected pane binding and native input.

[cutover contract](../native-terminal-controls.md)
