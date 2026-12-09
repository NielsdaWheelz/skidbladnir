# native codex trust interrupts qualification

on macbook at `d2e6268e`, a signed native codex composer showed “trust this folder?” during repeated cancel checks. the inner tmux grid also showed the trust screen. a raw guest received only the expected post-cancel keys. the same prompt appeared without pressing a shortcut on both `d2e6268e` and the pre-change `ffcd26a9`. invoking the fixture’s wrapper by absolute path proved it supplied its temporary project-trust override, but the prompt still appeared. these runs cannot establish a cancel regression or qualify native composer restoration.

reproduce with a disposable signed native work directory and a partial, unsent prompt. establish a stable composer, then open and cancel the form repeatedly. after each cancel, splice one character at a known caret and undo it. the paired control runs are `skid-session-launch-shortcuts-{d2e6268e,ffcd26a9}-native-no-chord` under `~/.local/state/dev-server/evidence` on macbook.

resolution requires ten consecutive successful cancels per native route, with the same composer, text and caret restored and zero create requests. also prove the bytes received by the resumed guest so a terminal replay defect can be distinguished from provider state.
