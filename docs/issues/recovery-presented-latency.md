# recovery presentation and warm terminal latency

the android recovery chooser and discard controls now meet the 400 ms gate on the private emulator. the desktop warm terminal paths have passed. android's warm terminal paths remain open. an attached terminal must show an input-capable frame. a closed terminal must have an exact confirmed receipt and its row must disappear.

## recovery controls

a private api-35 arm64 emulator ran on the macbook's apple m5 pro metal renderer with a stalled peer and catalog. android's real input service delivered each tap. screenrecord's winscope timestamps aligned the independently decoded display frames with the app's monotonic touch clock to within 0.12 ms. scoring recognized device-rendered glyphs and registered each raster against the independent session name when the dashboard's status banner changed its position.

| visible feedback | stock within 400 ms | selected-row acknowledgment and scoped dialog animation within 400 ms | candidate maximum |
| --- | ---: | ---: | ---: |
| choose a conversation | 7/10 | 10/10 | 62 ms |
| back from chooser | 8/10 | 10/10 | 262 ms |
| review discard | 6/10 | 10/10 | 38 ms |
| back from discard | 9/10 | 10/10 | 216 ms |

the first candidate only changed the two recovery dialogs and their initiating row. stock maxima were 501, 942, 1,535 and 490 ms. earlier trials repeatedly requested full-frame android screenshots. one late discard dismissal delivered touch-up at 522 ms. the passive runs preserve the original gesture, callback and frame clocks without interposing a screenshot request on input delivery.

macbook evidence under `~/.local/state/dev-server/evidence/` includes `skid-recovery-presented-android-compositor-15` and `skid-recovery-presented-android-video-16`. reopened check hashes are `713b8b9be76f4846538a9dc5ccb10b3caef73cbd09a533628e522045e3ab1009` and `5d56319d868e4959e4da1df3ed3f64c2d76979d95371a6732dd86d6435680962`. both private guests, adb servers, user-data directories and detached checkouts were removed. the final code scopes announcements to the selected row and retains keyboard focus on the original button. its independent macbook rerun, `skid-recovery-presented-android-video-17`, passed 10/10 on each gesture with maxima of 189, 364, 73 and 158 ms. the reproduced score has sha256 `8ce7239092a59c49eaa9a44026ac4e1449d3d5dfe34b0d117bb1199c51313bec`. the guest, private adb server, data directory and checkout were removed. the same two source files passed the uninstrumented android build and unit tests in `skid-recovery-android-qualified-controls-2`. `skid-recovery-presented-android-focus-3` checked editable search, keyboard focus after dismissal, and cancellation without a write. both instrumented rehearsals used the same product patch, sha256 `8a12e5de1be58ca9d4a2ca85cf4f29b059c62bcc667144e88f7dac95ef375d78`.

the same four desktop controls passed 10/10 on the macbook binary with pinned tmux and a private xterm display. maxima were 114, 112, 33 and 82 ms. the pty bridge must forward the terminal's pixel dimensions as well as its rows and columns. reopened `skid-recovery-presented-desktop-8/desktop.json` has sha256 `03ec870dbf54634212179f6cd109d2cef69b855e028139b6081e9741d1f949e3`. the private display and checkout were removed.

## desktop warm terminal operations

on commit `2460e83e`, the macbook desktop cli ran in a private xterm against an enrolled gateway and pinned tmux. one unrelated shell remained alive in the original raw tmux server. a second enrolled peer stalled throughout. after one calibration, ten consecutive keyboard trials met the 400 ms bound on each operation.

| operation | required observation | maximum |
| --- | --- | ---: |
| create | presented new live row or shell, plus the original openable launch receipt | 233.3 ms |
| attach | first rendered input-capable shell frame | 117.6 ms |
| close | original operation confirmed closed and the exact row disappeared | 109.1 ms |

every create also showed its native shell by 233.3 ms. every attach delivered the next slash to the exact requested shell, verified by 136.0 ms. all eleven final close receipts, including calibration, identified the original instance and exit proof. a read during an executing close can return `dispatch_unconfirmed` while the durable operation is still closing. only the confirmed original receipt counted. the unrelated shell, server epoch and config inode survived all trials.

the earlier empty-workspace runs exercised a different runtime condition. closing the last shell stopped the raw tmux server. the next create took up to 480.8 ms to show the shell in the quiet r9 run. a separate diagnostic measured up to 77.1 ms rewriting an unchanged private tmux configuration. the fix reuses matching private bytes and preserves atomic replacement on missing, unreadable or changed configuration. cold-start latency remains unqualified.

macbook evidence is under `~/.local/state/dev-server/evidence/skid-desktop-real-warm-r16-20261208/`. reopened `desktop.json` has sha256 `29be5fa7d6a989c4516e2020e89a61da7b4ba4353a2f7bc08bb0bc5032ff3a7e` and `final-close-evidence.json` has sha256 `e734627220f99a8179ddadbe427bda4e1c692cf19de635f8085bf25c0d43873c`. the browser, container, private jobs and home were removed. both detached checkouts were removed. the outer receipt has sha256 `424a812de1a76f084622bd03bd1823af9be60110c7c63b3a36d374d9d72dcc50`.

## real terminal behavior

`skid-recovery-presented-gateway-5` enrolled the private emulator against an awake real mac gateway and paused a second isolated peer. in each trial the phone opened a fresh real shell, sent a slash through the accessory keyboard, detached, then submitted a confirmed leaf close. trial 9 showed “closure unconfirmed · check the original close”. that state requires reading the same operation. the private host verified actual delivery in nine distinct shells and canonical closed receipts for the first eight.

after the initial calibration, the first seven measured attach input-ready callbacks occurred at 8,075, 1,459, 739, 603, 933, 3,133 and 3,836 ms from touch-down. each already missed the presentation deadline. their close callbacks occurred at 159, 149, 104, 328, 119, 183 and 639 ms. these are callback measurements. only a compositor frame paired with the receipt can establish a presented success. concurrent host work affected this diagnostic. it does not establish the source of the delay.

the reopened `verified-operations.json` hash is `ae90a716e3b267af453a65638cb9063d72e50e1838a8ed6c9d2a5d96b1d78b63`. the outer receipt `685909b0336de014d62e8464af9d17b714c0be460d544d0f5225b48a8b492df4` records exit 1 and checkout removal. private gateway jobs, runtime processes, emulator, adb server and data directories were removed.

repeat each changed path from the first genuine input event through meaningful presented feedback on the qualified tree. establish ten consecutive warm samples for an openable create, an input-ready attach, and confirmed leaf close with row removal. check exact and stale saved selection against real authority separately and verify the resulting native writer. the fixtures live in `~/.local/state/dev-server/evidence/skid-macbook-reboot-20261208/recovery-presented-r{1,2}/`. the macbook emulator trials use a private display. physical handset presentation remains unmeasured.
