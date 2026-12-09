# recovery gestures exceed 400 ms on android

on the private android dashboard, selecting a pending recovery slot can leave the previous screen visible for more than 400 ms. the catalog can be stalled independently of the enrolled host that publishes the row. the session recovery acceptance test requires ten consecutive presented acknowledgments per changed path.

the macbook ran the unchanged android tree `100cce69045ae628a522cdeca101954dac9dc2a8` in an isolated api-35 emulator on the apple m5 pro metal renderer. the real dashboard received a strict pending row over its ordinary transport, with the other peer and the catalog stalled. the observer calibrated visible text from device compositor pixels and independently read accessibility bounds. each run recorded tap, action, composition, first legible text and settled text on the same guest clock.

| feedback visible within 400 ms | stock | scoped dialog animation disabled | acknowledgment on the selected row | both changes |
| --- | ---: | ---: | ---: | ---: |
| choose a conversation | 2/10 | 6/10 | 10/10 | 10/10 |
| back from chooser | 10/10 | 9/10 | 7/10 | 10/10 |
| review discard | 4/10 | 6/10 | 10/10 | 10/10 |
| back from discard | 9/10 | 10/10 | 9/10 | 9/10 |

the stock chooser reached a meaningful heading or loading text in a median 434 ms. four trials still lacked the expected glyphs in a capture begun after 400 ms. the selected-row experiment acknowledged opening in at most 255 ms and displayed the discard question in at most 262 ms. three chooser dismissals missed the proven upper bound, with a maximum of 725 ms.

the combined candidate passed 39/40. trial six of returning from discard reached the app’s dismiss callback at 419.4 ms. the expected dashboard control was still absent from a capture begun at 449.5 ms and present by 477.2 ms. the other three paths had maxima of 366, 172 and 194 ms. the candidates remain in the named evidence.

the same four desktop gestures passed 10/10 each on the macbook binary and pinned tmux with a real xterm in an isolated display. maxima were 114, 112, 33 and 82 ms respectively. the pty bridge must forward the terminal's actual pixel dimensions as well as its rows and columns. forcing zero pixel dimensions caused a half-second escape delay in this fixture.

reproduce with the named sources under `~/.local/state/dev-server/evidence/skid-macbook-reboot-20261208/recovery-presented-r1/`. use the macbook's `rehearse-worktree`. android runs `skid-recovery-presented-android-{9,10,11,12}` and desktop run `skid-recovery-presented-desktop-8` retain their original receipts, raw bounds and calibration captures. the final android result has sha256 `0cd7b6d3a7689ac01cee3472aeba670ecdd18393826a1f71e8a0b772ab766825`. its receipt `d97e65a82c0a16e32ac0ad637cfc6bf985e453c0875de959e7357d727cee6c6e` records exit 1 and checkout removal. the desktop receipt records exit 0 and checkout removal. its reopened result has sha256 `03ec870dbf54634212179f6cd109d2cef69b855e028139b6081e9741d1f949e3`.

for the isolated discard miss, capture actual touch down and up dispatch, main-thread scheduling, and the frame presented after the dismiss callback. all three belong on the same monotonic timeline.

close this issue after all four mobile controls meet the bound on the same renderer and the remaining public paths have their own measurements. those include fresh entry, an exact or stale saved choice, an openable warm receipt, an input-ready attach and a confirmed close against a private real gateway. the display peer in this trial refused writes. physical handset and foreground mac windows were untouched.
