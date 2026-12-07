# managed pane input needs an ingress fence

the managed desktop can identify the first ready frame's tty write. its input
gate currently sees decoded bubble tea events at dispatch. ultraviolet can
deliver an event from an earlier tty read after that write. an early key can
reach a different reader if its delivery crosses the grant.

the pinned bubble tea event loop renders between updates. its input loop drains
a private ultraviolet decoder buffer, and the message reaching the model has no
tty read identity. bubble tea 2.2.0 and current ultraviolet expose the same
boundary to callers. a renderer write marker establishes output order only. [the runnable model](../models/PaneIngress.tla) checks eight states with read-time admission. its weak configuration reaches a guest effect after acquire early, paint, then dispatch.

to reproduce, keep a different managed tab cached and arrange for the managed
decoder to retain a key from the read that selected the tab. release delivery
after the first destination frame writes. record the reader effect and the
seat order. this deterministic platform case is still pending live qualification.

resolved when a key acquired before the ready frame, including the unread
portion of the selecting read, is discarded with a visible notice, and the
first key acquired after that frame reaches the exact new reader. verify that
focus reports, terminal replies, ordinary tab input and same-reader bursts
continue through their existing owners.
