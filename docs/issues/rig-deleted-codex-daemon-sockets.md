# a rig teardown deleted the mac's shared codex daemon directory

on december 10, 2026, at about 01:28–01:30 pst, a rewrite of the desktop-polish rig's `stop` (`~/work/polish/rig/rig.py`, scratch, never in this repo) ran `rmtree` on `/private/tmp/codex-daemon-501`. the worker's native-owner record names the rig codex's socket inside that directory. `stop` took the socket's dirname as if it were the run's own `/tmp/skid-codex-*` dir and removed it whole. the directory held about 108 socket and lock pairs, those of the owner's live codex fleet among them. a notification at the time gave ~01:24. that time was wrong, and a correction followed at about 02:02.

a process cannot rebind an unlinked unix socket. connections that were already open keep working. a new connection to an affected server fails. a skid managed worker resolves its `rpc` link strictly, so it cannot reconnect. a new codex tui for an affected profile may not find its daemon and may start a second one. which open sessions actually lose anything is unknown.

evidence, read-only `lsof -U` at 02:01 pst: 89 processes hold sockets bound under that directory, and 87 of those paths no longer exist.
- four codex-work and codex-work2 app-server daemons, 0.175.0: 9180 and 10201 (`pid-update-loop`, from december 8 09:43), 85171 and 89614 (`app-server --listen`, from december 8 18:48–18:49);
- 51 skid managed codex app-servers, 0.174.0, `--listen unix:///tmp/skid-codex-*/rpc`, whose `rpc` links now dangle;
- 32 leftover qualification daemons under `/private/tmp/skcr.*`.

the two live paths belong to processes started after the deletion: an sm-worker codex 0.171.0 (60104, 01:38) and a skid managed app-server (24972, 01:57). codex recreated the directory at 01:30 (mode 0700), so new launches work. recounts at 02:52 and 03:46 pst found the same 87 missing paths, held by 87 processes, beside 4 and then 5 live ones. nothing has healed itself.

the rig's `stop` no longer removes anything under the shared daemon dir. it removes only exact `/tmp/skid-codex-[A-Za-z0-9_]+` directories named in its own run's app-server argv.

the mac rebooted at 12:44 pst. read-only at 13:07, all four current socket owners held existing socket paths. the original four profile daemons were gone, and no `skid-codex-*` or `skcr.*` directories remained in `/private/tmp`. the pre-reboot restart instructions no longer apply to those processes.

recovery of the 51 affected managed conversations and attachment of a new tui to the expected profile daemon remain unverified. close this record once those outcomes have been checked against the affected inventory, without replaying pending work.
