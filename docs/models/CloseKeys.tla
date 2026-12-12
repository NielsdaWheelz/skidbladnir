------------------------------ MODULE CloseKeys -------------------------------
CONSTANT Weak

\* Bar owns the painted grant. This model adds close's key return after an
\* ended question or first receipt. A native click moves keys immediately;
\* tmux masks the held stream on transfer. Managed keys share Bar's latch.
VARIABLES phase, origin, live, focus, keys, home, held, latch, shield, spill
vars == <<phase, origin, live, focus, keys, home, held, latch, shield, spill>>

Init ==
    /\ phase = "idle" /\ origin = "list" /\ live = FALSE /\ focus = TRUE
    /\ keys = "list" /\ home = "none" /\ held = FALSE /\ latch = FALSE
    /\ shield = FALSE /\ spill = FALSE

Open(o) ==
    /\ phase = "idle" /\ home = "none" /\ focus
    /\ phase' = "asking" /\ origin' = o /\ live' = (o # "list") /\ keys' = "list"
    /\ UNCHANGED <<focus, home, held, latch, shield, spill>>

Perform ==
    /\ phase = "asking" /\ focus /\ ~latch /\ ~held
    /\ phase' = "closing" /\ held' \in BOOLEAN /\ latch' = TRUE
    /\ UNCHANGED <<origin, live, focus, keys, home, shield, spill>>

End(refusal, blur) ==
    /\ IF refusal THEN phase = "closing" ELSE phase = "asking"
    /\ phase' = "idle" /\ focus' = IF blur THEN FALSE ELSE focus
    /\ home' = IF origin # "list" /\ live THEN "pending" ELSE "none"
    /\ keys' = IF Weak = "earlyReturn" /\ origin # "list" /\ live THEN "origin" ELSE keys
    /\ UNCHANGED <<origin, live, held, latch, shield, spill>>

Closed ==
    /\ phase = "closing" /\ phase' = "idle" /\ live' = FALSE
    /\ UNCHANGED <<origin, focus, keys, home, held, latch, shield, spill>>

Cancel ==
    /\ phase = "asking" /\ focus /\ phase' = "idle"
    /\ keys' = (IF live THEN "origin" ELSE "list") /\ held' = FALSE /\ latch' = FALSE
    /\ UNCHANGED <<origin, live, focus, home, shield, spill>>

Prefix ==
    /\ home = "pending" /\ focus /\ home' = "prefix" /\ held' = FALSE /\ latch' = FALSE
    /\ UNCHANGED <<phase, origin, live, focus, keys, shield, spill>>

Reopen ==
    /\ home = "prefix" /\ focus /\ live /\ phase' = "asking" /\ home' = "none"
    /\ UNCHANGED <<origin, live, focus, keys, held, latch, shield, spill>>

Return ==
    /\ home # "none" /\ live /\ (focus \/ Weak = "blurReturn")
    /\ home' = "none" /\ keys' = "origin" /\ held' = FALSE /\ latch' = FALSE
    /\ UNCHANGED <<phase, origin, live, focus, shield, spill>>

Click ==
    /\ live /\ origin # "list" /\ phase # "closing" /\ keys = "list"
    /\ phase' = "idle" /\ keys' = "origin" /\ home' = "none"
    /\ shield' = (held /\ (origin # "native" \/ Weak # "bareNativeClick"))
    /\ UNCHANGED <<origin, live, focus, held, latch, spill>>

Repeat ==
    /\ held /\ spill' = (spill \/ (keys = "origin" /\ ~shield) \/ (Weak = "prefixEnter" /\ home = "prefix"))
    /\ UNCHANGED <<phase, origin, live, focus, keys, home, held, latch, shield>>

\* A prefix is a non-enter, but a subsequent enter must also be consumed.
PrefixEnter ==
    /\ home = "prefix" /\ spill' = (spill \/ Weak = "prefixEnter")
    /\ UNCHANGED <<phase, origin, live, focus, keys, home, held, latch, shield>>

Focus == /\ ~focus /\ focus' = TRUE /\ UNCHANGED <<phase, origin, live, keys, home, held, latch, shield, spill>>
Release == /\ held /\ held' = FALSE /\ shield' = FALSE /\ UNCHANGED <<phase, origin, live, focus, keys, home, latch, spill>>
Quiet == /\ ~held /\ latch' = FALSE /\ UNCHANGED <<phase, origin, live, focus, keys, home, held, shield, spill>>
Lose ==
    /\ live /\ live' = FALSE /\ home' = "none" /\ keys' = "list"
    /\ phase' = IF phase = "asking" THEN "idle" ELSE phase
    /\ UNCHANGED <<origin, focus, held, latch, shield, spill>>

Next == (\E o \in {"native", "managed", "list"}: Open(o)) \/ Perform \/ Closed \/ Cancel
    \/ End(FALSE, FALSE) \/ End(FALSE, TRUE) \/ End(TRUE, FALSE)
    \/ Prefix \/ Reopen \/ Return \/ Click \/ Repeat \/ PrefixEnter \/ Focus \/ Release \/ Quiet \/ Lose
Spec == Init /\ [][Next]_vars
KeysLive == keys = "origin" => live
NoSpill == ~spill
NoBlurReturn == [][Return => focus]_vars
=============================================================================
