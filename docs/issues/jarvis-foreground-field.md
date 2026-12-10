# coordinate the jarvis and skid foreground cutover

- skid inventory rows replace `activeCommand` with `foreground` and add `foregroundUnknown` on the row and each raw pane. released jarvis rejects the new fields in its strict `AgentTerminal` and `_RawPane` models. patched jarvis rejects `activeCommand` from released skid. omitted fields make both failures depend on the row's contents.
- merge the companion in cut 16's release window and deploy both together. each host must receive the skid release carrying cut 3 before starting the patched jarvis. [jarvis draft pr #422](https://github.com/NielsdaWheelz/jarvis/pull/422)
- resolved when jarvis on each host parses `skid list --json` with a pane running `sleep 600` and with `foregroundUnknown`, including unknown evidence on an update-only imported row.
