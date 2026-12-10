# desktop session shortcuts

one prefix for a browser native stage or a managed reader, including standalone managed `skid enter`. an ordinary direct native pane keeps its terminal input. android and provider controls retain their own shortcuts.

| keys | result |
|---|---|
| `ctrl+] n` | open the bar's remembered create draft in place. |
| `ctrl+] c` | open a create draft with the exact focused work's setup. |
| `ctrl+] d` | detach from work. a drawer returns to its reader and a standalone visit returns to its caller. |
| `ctrl+] x` | ask the desktop bar to close the exact focused session or branch. a drawer targets its shell. a saved reader without a live writer cannot close one. |
| `ctrl+] b` | go back one managed reader link. |
| `ctrl+] ctrl+]` | send one literal prefix to a terminal or cancel a chat prefix. |
| bare `x` | ask to close from a selected browser row. in work it remains ordinary input. |

the prefix captures the current origin and owns one suffix. paste, blur and origin change disarm it. tab and arrows follow normal pane navigation. terminal reports and paired releases remain with their recipient. native close and create move the keys without zooming the stage. rejected suffixes do not acquire the stage's keys.

see [create](session-launch-shortcuts.md), [pane navigation](desktop-pane-navigation.md) and [the bar's close and key contracts](desktop-bar.md#47-keys-across-panes). the [bar](models/Bar.tla) checks input grants and [close keys](models/CloseKeys.tla) checks return custody. use the live tty journey for actual bytes and latency.
