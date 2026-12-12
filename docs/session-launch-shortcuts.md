# create a desktop session

the [desktop bar contract](desktop-bar.md#65-create) owns the question, approval and receipt. creating from a live pane does not hide or resize it.

| entry | initial draft |
|---|---|
| `N` or `ctrl+] n` | last proved fresh agent profile, interface and machine, with that machine's remembered directory |
| `n` in the list | terminal on the default machine in `~` |
| `c` or `ctrl+] c` | machine, terminal or profile and interface, cwd and group from the exact selected row, live reader or shell drawer |

a clone copies setup, not name, parent, conversation, private settings or trust. native clone opens the question immediately and reads the exact live pane's setup. no guess from the previous inventory's cwd. managed clone verifies the focused writer and configured profile against the source account binding. a stale or incomplete sample cannot launch.

`tab` and `shift+tab` move between present slots. arrows choose or suggest. an explicit eligible field stays set when its default changes. enter performs the named verb from any slot only after the current complete frame has painted. an unavailable interface or dirs slot has no effect. in directory, `ctrl+t` opens worktrees with the draft suspended. esc restores the same draft and enter changes its directory. choosing a path does not implicitly resume a saved writer. saved conversations retain their separate exact reopen flow.

create starts empty. it has no initial prompt, attachments, model fan-out, base branch, layout approval or captured window. worktrees and defaults are separate places.

the same painted question grants both ordinary creation and the affirmative trust choice. claude trust inspection starts as soon as its inputs settle. an old reply cannot approve changed inputs. the question shows the exact approval roots and whether consent is account- or launch-scoped. a clipped root cannot be approved. no ends the draft without launching. after yes, the desktop must observe all required grants before sealing. a lost grant reply can be checked under its existing decision id without another grant.

an admitted native prefix moves keys to the browser and discards the same-write tail. escape returns to a still-live origin. every enter arms the bar's 750 ms latch. a new foreground launch visits its exact observed destination. standalone managed `skid enter` loops into that destination and keeps its original caller. a retired, blurred or superseded question cannot move focus on late success.

the owner first seals and syncs its keyed launch receipt. recovery observes or re-puts the identical bytes under that key. esc can leave a pending launch without canceling host custody. its row can check the original key, but recovery never takes the keys from the current surface. a proved field refusal can return its foreground draft with a fresh key. remember settings only after a proved fresh agent birth, not when a writer-in-use refusal returns an existing writer.

## verification boundaries

- [pane routing](models/PaneRoute.tla) and [bar](models/Bar.tla) cover key ownership, read-time paint grants and discarded tails.
- [form](models/NewSessionForm.tla) covers sticky and hidden fields, parking and approval of a bounded two-root set. one bounded revision stands for the desktop's exact host, draft and placement scope.
- [submission](models/NewSessionSubmission.tla) covers handoff from a grant to exact receipt custody, fresh keys on refusal, no late question overwrite, and memory only after creation.
- [receipt](models/LaunchReceipt.tla) covers storage, recovery and replay. the model does not prove tty ordering, filesystem durability or latency on the machine. macbook qualification supplies those controls.

tlc `ee917f6` exhausted 644 form states, 1,291 submission states, 30,840 bar states and 15,686 receipt states. all six create form controls and all six submission controls reached their intended counterexample, including both approval roots becoming approved and a granted launch being reached. use the receipt model's documented `-deadlock` setting for intentional final states.
