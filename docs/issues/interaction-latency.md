# measure interaction latency and remove unnecessary dependencies

the desktop browser and cli have measured first-response timings. native phone,
terminal attachment and provider response remain open in the original
[workspace review](workspace-coherence.md).

problem: the reviews praise t3's responsiveness, but static comparison cannot
identify skid's actual latency budget. a slow visible journey can arise from work
waiting on unnecessary metadata, repeated connection setup, observation cost,
layout or provider output. replacing the entire transport before measuring would
confuse those owners.

impact: perceived sluggishness and standing resource cost can distract from work;
an indiscriminate optimization may weaken target or delivery guarantees instead.

## measured desktop feedback

on 2026-11-29 a macbook ran the public binary at `065d8c3` through a real pty
with two private loopback gateways. no installed service was reachable. each
condition ran once. browser measurements end at the first matching private
tmux pane capture and include polling overhead. cli measurements end at the
first meaningful output byte. the healthy and refused cases completed in
20–27 ms. a stalled peer accepted its connection and held its inventory reply
until the normal 15-second deadline.

| observation | healthy | refused peer | stalled peer |
|---|---:|---:|---:|
| first browser frame / healthy row | 313 / 322 ms | 105 / 112 ms | 103 / 112 ms |
| open quick or full create, search or key map | 10–27 ms | 21–24 ms | 8–27 ms |
| escape from those controls | 59–79 ms | 58–76 ms | 72–84 ms |
| unrestricted human list / handle-based info | 24 / 22 ms | 22 / 24 ms | 15,024 / 15,029 ms |
| healthy scoped list / exact info | 20 / 25 ms | 20 / 21 ms | 27 / 28 ms |

bare escape depends on the outer terminal answering its capability queries.
with complete xterm replies the ordinary pty measured 75–77 ms in a separate
control. withholding size and capability replies raised it to 559–588 ms while
sending escape directly into the private pane took 103 ms. tmux 3.8 raises the
partial-key wait to 500 ms while a query is pending, even with its configured
escape time at zero. [tmux key decoder](https://github.com/tmux/tmux/blob/3.8/tty-keys.c)

interactive list and info now print one line to stderr if the read takes over
75 ms and both output streams are terminals. the timer starts before opening
the local fleet. warm held reads showed the line at 96–109 ms. the first
execution of a newly built binary showed it at 340 ms, including launch through
the mac sandbox. healthy warm reads finished at 22–28 ms with no status line.
a scoped read with 18,002 fixture entries showed progress at 106 ms, before
its first request at 681 ms. this is a stress case.

seventeen cases and two concurrent processes on one pty preserved final output,
exit status and the set of gateway requests. json, pipelines and redirected
streams keep their original bytes. peer response and scheduling still determine
completion time. native phone, attachment and provider journeys remain open.

the scoped list used to search the roster again for each machine at startup.
on the macbook, seven alternating warm starts against a private gateway measured
time to the first request. indexing each published roster brought the median
from 269 to 32 ms at 14,000 computers. that computer view encoded to 4,102,228
bytes inside the 4 mib join limit. at four computers both revisions reached the
gateway in about 8 ms. the 18,002-computer fixture took 540 and 44 ms respectively
and encoded to 5,274,814 bytes. local reads accept this oversized fixture.

mac notification setup uses the same 75 ms terminal indication while waiting for
the app’s reply. freezing the private helper previously left the command silent
for 3.01 s. a newly signed cli showed the indication at 212 ms. the final run
under concurrent host checks showed it at 89–311 ms. in one run the window was
already ordered at 12 ms while the helper held its confirmation, so the line
describes the outstanding reply. the macbook used a private, zero-alpha appkit window and a real pty.

## desktop group navigation

on 2026-11-29 the macbook ran a private gateway with 1,024 sessions, each in
a different group. its inventory was 340,889 bytes of the 1,048,576 bytes
allowed per machine. in a 120-column terminal, stepping from all to the first
group took 586–814 ms across four runs before the change. the tab strip
remeasured every remaining label each time it hid one. measuring their widths
once and subtracting each hidden tab took 38–42 ms across two runs. times
start at the keypress and end at the first matching private tmux frame.

at 110 available cells, the strip alone took 2.04–2.38 s for the middle group
of 1,024 and 0.27–0.32 ms after the change. each layout allocates one integer
per tab for its widths. at four groups the new strip took 5–10 µs. the native
runs also exercised a second-cell click on a wide character, an 18-column
window and the banked usage detail with a private zero-balance fixture.

## outstanding 400 ms measurements

the v0.40 maintenance patch scopes exact start, attach and close to the
selected host and pane. on the macbook, seven exited writer records raised
the stock attach median to 1,139 ms. the candidate served the first rendered
marker in 41 ms median and 44 ms worst across ten visits. ten authenticated
exact closes took at most 230 ms for preview and confirmation combined.

the native start fixture ran the authenticated gateway, pinned tmux and a
local shell profile. nine warm starts reached a rendered marker within 319 ms.
the first trial took longer than 400 ms. a held-gateway cli rehearsal verified
progress during slow start, attach and close on a real pty. cold provider
startup, wan completion and physical phone touch-to-frame still need separate
measurements. a handset run resolves the phone gap when it measures from
each action to progress and from warm attach to the first usable frame.

five launches per version of the desktop browser against two loopback inventory peers measured time to the first useful rows. the control took 115–410 ms and the parent-cycle fix took 176–421 ms. one launch in each set exceeded 400 ms. five samples show the miss and leave its cause open. [desktop parent-cycle rehearsal](https://github.com/NielsdaWheelz/skidbladnir/pull/336)

a follow-up alternated eight launches of each public binary through a real macbook pty with two private loopback peers. at `9e4a876`, the first inventory request arrived in 62–81 ms. its first healthy row appeared in 75–93 ms, median 82 ms. at `d82ab00`, those ranges were 66–365 ms and 77–377 ms. the first execution of the newly built current binary, in a separate trial, showed a healthy row at 321 ms. the earlier misses still have no phase trace.

holding both replies for 140 and 250 ms gave the current browser a checking frame at 74 and 115 ms across two runs. the first healthy row appeared at 225 and 250 ms. five instrumented launches spent under 0.6 ms on each of the two fleet reads and under 0.04 ms reading empty quota bindings. the usage read supplies remembered quota while peers are offline. its cost with populated history remains unmeasured. on first execution, 232 ms elapsed before the launcher began its fleet read.

the phone gateway permits 256 children and 32 kib of path text per folder listing. two private api 35 emulator runs compared the current rankings with a shared matcher. both versions ran in the same process and alternated order. typing the second character of a filter into each mounted field exposed a new top result. its draw was joined to the compositor's actual display frame. the listings contained 24 or 256 children and 336 or 3,642 path bytes. the group field used the same number of observed labels.

across 128 edits after warm-up, input to result took 27–222 ms. at 24 entries the current and proposed median times were 74 and 60 ms for groups, 69 and 65 ms for folders. at 256, median group time rose from 77 to 87 ms in the first run and from 51 to 60 ms in the second. in that comparison the folder field ranked twice per edit to preserve the scroll anchor and display the rows. its median ranking cpu fell from 1.00 to 0.59 ms and from 1.16 to 0.74 ms. paired end-to-end folder differences changed direction between runs. the group field ranks once, with roughly unchanged cpu.

on first mounting the 256-folder screen, the current code took 134.6 ms in run one and the proposed code took 410.7 ms in run two. alternating implementations on the already mounted field then gave 85.4 and 146.9 ms respectively. the 410.7 ms sample included 43.1 ms before key dispatch, 317.9 ms from dispatch to the result draw and 49.8 ms until presentation. ranking used 1.94 ms of thread cpu. all 152 edits, including warm-ups, have display timestamps. the candidate preserved ordering, literal choices and hidden-folder behavior. it was set aside. the running app keeps the original ranking. these measurements establish neither physical-device timing nor a 400 ms bound for every first edit.

the folder picker at `e32733f6` computes one ranking per edit and keeps it only while the folder is mounted. the comparison used the original picker at `7fbea9af`. on a private api 35 emulator, the first edit and median of the next four at 32 children measured 40 and 39 ms before and 80 and 44 ms after. at 256 they measured 58 and 42 ms before and 43 and 38 ms after. these runs used a focused folder field, a real key event, a marker on the new first result and the focused sheet’s actual compositor frame. the two builds ran successively on the same virtual display. the group field was outside this change.

on 2026-11-30, an api 35 emulator traced four native presses per revision through their displayed frames. on the first remote card, the press outline appeared at 160 ms on `0029ef21`, 170 ms on the remembered prototype `bb4b8949` and 175 ms on the direct version `5f3c1ef8`. the first destination rail appeared at 757, 804 and 897 ms from touch-down, or 601, 656 and 748 ms from release. the subsequent local rail and two session sheets appeared at 217–281, 213–272 and 298–318 ms from touch-down respectively. an earlier baseline quick tap took 2,078 ms to the rail draw, the last endpoint recorded on that run. each revision had one cold entry on a software-rendered emulator, with host one-minute load sampled near the runs at 12–29 on 18 logical cpus. the private gateway fixture declined the terminal socket. closing the cold-entry gap requires separately timing press feedback, rail presentation and first usable output on a supported handset.

if a desktop launch again exceeds 400 ms, capture process entry, gateway receipt and first useful frame on that run. to diagnose the slow phone sample, compare independent first edits after mounting the 256-folder field, and capture ui-thread scheduling, result draw and presentation on the same edit. a supported handset measurement remains open.

## known source facts and existing issues

- the desktop dashboard already reads/publishes each peer independently in
  `internal/sessionui/inventory.go`; one unavailable host is not a mandatory
  fleet-wide rendering barrier. cli complete-list collection is a different
  operation (`internal/fleetclient/client.go`).
- notification entry alone waits for rich inventory before attaching; ordinary
  card entry does not. repair the
  [identity/metadata boundary](phone-entry-metadata-latency.md), not a fake
  placeholder session or a second cache claiming current controls.
- hub observation inventories peers every five seconds; clients and recovery add
  work. batch/settled-detection improvements already exist. the
  [energy issue](tmux-exec-overhead.md) retains observed improvement and unresolved
  controlled measurement. do not cite its old runaway samples as current behavior.
- [keyboard resizing](terminal-resize-churn.md) can cause repeated shared-window
  repaint. it is an input-geometry publication issue, not proof of slow networking.
- the go fleet client disables keep-alives; android disables automatic connection
  retry. any transport tuning must preserve the explicit no-replay contract and
  distinguish observations from effects. the review measured no benefit from
  changing either setting (`internal/fleetclient/config.go`, `GatewayClient.kt`).

## useful t3 mechanisms

compact navigation state, bounded thread windows, incremental reconnect, output
subscriptions only when needed, and active-candidate recovery queries reduce work
before animation is considered. its performance documentation distinguishes encoded
payload limits from actual memory/network measurement
([performance contracts](https://github.com/pingdotgg/t3code/blob/6c9adfb2739205244b84e607736f6fd8b4611e69/docs/internals/performance-regressions.md)).
route prechecks share a 500 ms head start so a failed lan route need not consume a
full serial timeout before another route is tried
([connection driver](https://github.com/pingdotgg/t3code/blob/6c9adfb2739205244b84e607736f6fd8b4611e69/packages/client-runtime/src/connection/driver.ts#L48)).
these are source mechanisms, not measured comparative speed; skid does not need
t3's history paging or route scheduler without the corresponding requirement.
