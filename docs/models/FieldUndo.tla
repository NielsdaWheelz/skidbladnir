---- MODULE FieldUndo ----
\* One shared composer draft, two writers. A is this view, with a local undo and
\* redo memory; B is another client. Atoms carry identity, so erasing or reviving
\* one is observable. A's ordinary edits insert or delete only A's own atoms, so
\* a B atom can leave the shared draft, or a B deletion be reverted, only through
\* A's undo, redo or a joined typing step.
\* Abstraction: a flush against a stale revision is a conflict, and A adopts the
\* server's draft. The reader really keeps its draft and settles three ways
\* (ComposerSettlement models that); here a conflict only has to change A's doc
\* underneath its memory.
\* Guard: before any memory operation, the doc must still be the newest step's
\* after-state; otherwise both stacks are dropped. JoinGuard applies the same
\* check before typing extends the newest step.
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS AIds, BIds, MaxStack, Guard, JoinGuard

VARIABLES srv, current, doc, dirty, undo, redo, usedA, usedB, goneA, goneB

vars == <<srv, current, doc, dirty, undo, redo, usedA, usedB, goneA, goneB>>

Atoms(s) == {s[i] : i \in 1..Len(s)}
Ins(s, i, x) == SubSeq(s, 1, i - 1) \o <<x>> \o SubSeq(s, i, Len(s))
Del(s, i) == SubSeq(s, 1, i - 1) \o SubSeq(s, i + 1, Len(s))
Top(st) == st[Len(st)]
Pop(st) == SubSeq(st, 1, Len(st) - 1)
Push(st, x) == IF Len(st) = MaxStack THEN Append(Tail(st), x) ELSE Append(st, x)

\* The memory still describes the doc: its newest step ended here.
Fresh == undo = <<>> \/ Top(undo).to = doc

Init ==
    /\ srv = <<>> /\ current = TRUE
    /\ doc = <<>> /\ dirty = FALSE
    /\ undo = <<>> /\ redo = <<>>
    /\ usedA = {} /\ usedB = {} /\ goneA = {} /\ goneB = {}

\* An ordinary edit starts a step and drops redo. A stale memory goes first.
Record(next) ==
    /\ doc' = next /\ dirty' = TRUE
    /\ undo' = Push(IF Guard /\ ~Fresh THEN <<>> ELSE undo, [from |-> doc, to |-> next])
    /\ redo' = <<>>

AInsert ==
    \E x \in AIds \ usedA, i \in 1..(Len(doc) + 1) :
        /\ Record(Ins(doc, i, x)) /\ usedA' = usedA \cup {x}
        /\ UNCHANGED <<srv, current, usedB, goneA, goneB>>

\* Typing inside an open word extends the newest step instead of starting one.
\* Without its guard the join keeps a from-state older than a foreign change.
AJoin ==
    \E x \in AIds \ usedA, i \in 1..(Len(doc) + 1) :
        /\ undo # <<>>
        /\ ~JoinGuard \/ Top(undo).to = doc
        /\ doc' = Ins(doc, i, x) /\ dirty' = TRUE
        /\ undo' = [undo EXCEPT ![Len(undo)] = [from |-> Top(undo).from, to |-> Ins(doc, i, x)]]
        /\ redo' = <<>> /\ usedA' = usedA \cup {x}
        /\ UNCHANGED <<srv, current, usedB, goneA, goneB>>

ADelete ==
    \E i \in 1..Len(doc) :
        /\ doc[i] \in AIds
        /\ Record(Del(doc, i)) /\ goneA' = goneA \cup {doc[i]}
        /\ UNCHANGED <<srv, current, usedA, usedB, goneB>>

AUndo ==
    /\ undo # <<>>
    /\ IF ~Guard \/ Top(undo).to = doc
       THEN /\ doc' = Top(undo).from /\ dirty' = TRUE
            /\ undo' = Pop(undo) /\ redo' = Append(redo, Top(undo))
            /\ goneA' = goneA \cup (Atoms(doc) \ Atoms(Top(undo).from))
       ELSE /\ undo' = <<>> /\ redo' = <<>> /\ UNCHANGED <<doc, dirty, goneA>>
    /\ UNCHANGED <<srv, current, usedA, usedB, goneB>>

ARedo ==
    /\ redo # <<>>
    /\ IF ~Guard \/ Top(redo).from = doc
       THEN /\ doc' = Top(redo).to /\ dirty' = TRUE
            /\ redo' = Pop(redo) /\ undo' = Push(undo, Top(redo))
            /\ goneA' = goneA \cup (Atoms(doc) \ Atoms(Top(redo).to))
       ELSE /\ undo' = <<>> /\ redo' = <<>> /\ UNCHANGED <<doc, dirty, goneA>>
    /\ UNCHANGED <<srv, current, usedA, usedB, goneB>>

\* The flush is a compare-and-swap: it lands only if no other write came first.
\* current abstracts "the revision this draft was based on is still the latest".
AFlush ==
    /\ dirty
    /\ IF current
       THEN /\ srv' = doc /\ dirty' = FALSE /\ UNCHANGED <<doc, current>>
       ELSE /\ doc' = srv /\ current' = TRUE /\ dirty' = FALSE
            /\ UNCHANGED srv
    /\ UNCHANGED <<undo, redo, usedA, usedB, goneA, goneB>>

\* A clean view adopts the host's draft; a dirty one waits for its flush.
AObserve ==
    /\ ~dirty
    /\ doc' = srv /\ current' = TRUE
    /\ UNCHANGED <<srv, dirty, undo, redo, usedA, usedB, goneA, goneB>>

BInsert ==
    \E x \in BIds \ usedB, i \in 1..(Len(srv) + 1) :
        /\ srv' = Ins(srv, i, x) /\ current' = FALSE
        /\ usedB' = usedB \cup {x}
        /\ UNCHANGED <<doc, dirty, undo, redo, usedA, goneA, goneB>>

BDelete ==
    \E i \in 1..Len(srv) :
        /\ srv' = Del(srv, i) /\ current' = FALSE
        /\ goneB' = goneB \cup {srv[i]}
        /\ UNCHANGED <<doc, dirty, undo, redo, usedA, usedB, goneA>>

Next == AInsert \/ AJoin \/ ADelete \/ AUndo \/ ARedo \/ AFlush \/ AObserve
        \/ BInsert \/ BDelete

Spec == Init /\ [][Next]_vars

\* Everything the other client committed and did not delete is still shared.
NoForeignErase == (usedB \ goneB) \subseteq Atoms(srv)

\* Nothing the other client deleted comes back, unless this view's own delete,
\* undo or redo removed it too. The guard compares values, so it cannot tell
\* two coincident removals apart, and undoing this view's removal restores the
\* atom. TLC finds both traces (a coincident delete, a coincident undo) when
\* goneA is left out.
NoForeignRevive == (goneB \ goneA) \cap Atoms(srv) = {}

\* With no other writer, the guard never refuses this view's own steps.
OwnStepsUsable == usedB = {} /\ goneB = {} =>
    /\ (undo # <<>> => Top(undo).to = doc)
    /\ (redo # <<>> => Top(redo).from = doc)

TypeOK ==
    /\ current \in BOOLEAN /\ dirty \in BOOLEAN
    /\ Len(undo) <= MaxStack
====
