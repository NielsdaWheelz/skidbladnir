# desktop bar cut 2 exceeds its line target

against `origin/main` at `243d3369`, `count.py` measures 12,833 production
lines and 4,068 decision arms before cut 2, and 12,627 lines and 4,009 arms
after it. the cut removes 206 lines and 59 arms across the changed go files.
applying the line delta to the code map's approximate 1,646-line scope leaves
about 1,440 lines (87%), roughly 780 above the 660-line target (40%).

the review found no refactor that closes the gap. further reductions require
owner decisions about which behaviour to give up.

- keep or remove recovery of an in-flight parent move, including stop and
  finish (about 200 lines).
- keep or remove the clickable, windowed option strip (about 90 lines).
- keep four levels of quota evidence or decide which details narrow windows
  may omit.

all three behaviours ship in this cut. close this issue when the mapped
scope, including replacement code, is near 660 production lines and the
grant, custody, and content journeys pass.
