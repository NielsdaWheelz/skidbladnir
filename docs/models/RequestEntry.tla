---- MODULE RequestEntry ----
\* Scope: one focused request card. The native protocol owns receipts.
\* An entry Enter may keep a file, note or other answer, but never sends.
\* View publishes the surface, request variant and edit revision. The
\* reader rechecks those facts and the window consumes held Enter bursts.
EXTENDS Naturals
CONSTANTS CheckPaint, CheckQuiet

VARIABLES surface, revision, shape, shown, held, kept, sent

vars == <<surface, revision, shape, shown, held, kept, sent>>
Current == <<surface, revision, shape>>

Init == /\ surface = "form" /\ revision = 0 /\ shape = 0
        /\ shown = Current /\ held = FALSE /\ kept = FALSE /\ sent = {}

Paint == /\ shown' = Current
         /\ UNCHANGED <<surface, revision, shape, held, kept, sent>>

Edit == /\ surface # "sending" /\ revision < 2 /\ revision' = revision + 1
        /\ held' = FALSE /\ kept' = FALSE /\ UNCHANGED <<surface, shape, shown, sent>>

OpenEntry == /\ surface = "form" /\ surface' = "entry"
             /\ held' = FALSE /\ kept' = FALSE /\ UNCHANGED <<revision, shape, shown, sent>>

Amend == /\ shape = 0 /\ shape' = 1
         /\ UNCHANGED <<surface, revision, shown, held, kept, sent>>

Quiet == /\ held' = FALSE /\ kept' = FALSE
         /\ UNCHANGED <<surface, revision, shape, shown, sent>>

Enter == /\ held' = TRUE
         /\ IF surface # "sending" /\ (~CheckPaint \/ shown = Current)
               /\ (~CheckQuiet \/ ~held)
            THEN IF surface = "entry"
                 THEN /\ surface' = "form" /\ kept' = TRUE /\ UNCHANGED sent
                 ELSE /\ surface' = "sending" /\ UNCHANGED kept
                      /\ sent' = sent \cup {<<shown = Current, kept>>}
            ELSE UNCHANGED <<surface, kept, sent>>
         /\ UNCHANGED <<revision, shape, shown>>

Next == Paint \/ Edit \/ OpenEntry \/ Amend \/ Quiet \/ Enter
Spec == Init /\ [][Next]_vars

ExactPaint == \A done \in sent : done[1]
NoKeptRepeat == \A done \in sent : ~done[2]
====
