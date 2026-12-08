-------------------------- MODULE PaneWatch ---------------------------
EXTENDS Naturals, TLC

CONSTANT Fault
VARIABLES fg, owner, main, dialogs, watching, dirty, shown, life, ownerLife, shownLife
vars == <<fg, owner, main, dialogs, watching, dirty, shown, life, ownerLife, shownLife>>

Scopes == {"trust", "hooks", "update"}
Main == {"unknown", "idle", "working", "permission", "question", "auth", "error"}
Unknown == [foreground |-> 0, main |-> "unknown", dialogs |-> {}]
Current == [foreground |-> fg, main |-> IF owner = fg THEN main ELSE "unknown",
            dialogs |-> IF owner = fg THEN dialogs ELSE {}]

Init == /\ fg = 1 /\ owner = 0 /\ main = "unknown" /\ dialogs = {}
        /\ watching = FALSE /\ dirty = FALSE /\ shown = Unknown
        /\ life = 1 /\ ownerLife = 0 /\ shownLife = 0

Replace == /\ life < 3
           /\ life' = life + 1
           /\ fg' = IF Fault = "reuseIdentity" THEN 3 - fg ELSE life'
           /\ owner' = IF Fault = "staleOwner" /\ owner = fg THEN fg' ELSE 0
           /\ UNCHANGED <<main, dialogs, watching, shown, ownerLife, shownLife>>
           /\ dirty' = watching

Report(m) == /\ owner' = fg /\ main' = m /\ ownerLife' = life
             /\ dialogs' = IF owner = fg THEN dialogs ELSE {}
             /\ dirty' = watching
             /\ UNCHANGED <<fg, watching, shown, life, shownLife>>

Dialog(id, raised) ==
    LET old == IF owner = fg THEN dialogs ELSE {}
    IN /\ owner' = fg /\ ownerLife' = life
       /\ dialogs' = IF raised THEN old \cup {id} ELSE old \ {id}
       /\ main' = IF owner = fg /\ ~(Fault = "eraseMain" /\ ~raised) THEN main ELSE "unknown"
       /\ dirty' = IF Fault = "noDialogWake" THEN dirty ELSE watching
       /\ UNCHANGED <<fg, watching, shown, life, shownLife>>

Subscribe == /\ watching = FALSE /\ watching' = TRUE /\ dirty' = (Fault # "lateSubscribe")
             /\ UNCHANGED <<fg, owner, main, dialogs, shown, life, ownerLife, shownLife>>

Disconnect == /\ watching /\ watching' = FALSE /\ dirty' = FALSE
              /\ UNCHANGED <<fg, owner, main, dialogs, shown, life, ownerLife, shownLife>>

Sample == /\ watching /\ dirty /\ dirty' = FALSE
          /\ shown' = Current /\ shownLife' = life
          /\ UNCHANGED <<fg, owner, main, dialogs, watching, life, ownerLife>>

Next == Replace \/ Subscribe \/ Disconnect \/ Sample
        \/ \E m \in Main : Report(m)
        \/ \E id \in Scopes, raised \in BOOLEAN : Dialog(id, raised)

TypeOK == /\ fg \in 1..3 /\ owner \in 0..3 /\ main \in Main /\ dialogs \in SUBSET Scopes
          /\ shown \in [foreground : 0..3, main : Main, dialogs : SUBSET Scopes]
          /\ watching \in BOOLEAN /\ dirty \in BOOLEAN
          /\ life \in 1..3 /\ ownerLife \in 0..life /\ shownLife \in 0..life
NoInherit == owner = fg => ownerLife = life
SameLifeIdle == [][(Sample /\ shown.foreground = shown'.foreground /\ shown.main # "idle" /\ shown'.main = "idle") => shownLife' = shownLife]_vars
Settled == (watching /\ ~dirty) => shown = Current
ScopeClear == [][(fg' = fg /\ owner = fg /\ owner' = fg /\ dialogs' # dialogs /\ dialogs' \subseteq dialogs) => main' = main]_vars
Spec == Init /\ [][Next]_vars /\ WF_vars(Sample)
Converges == watching ~> (~watching \/ shown = Current)
======================================================================
