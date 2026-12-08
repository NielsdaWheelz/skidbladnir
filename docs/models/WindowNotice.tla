----------------------------- MODULE WindowNotice -----------------------------
EXTENDS Naturals

CONSTANTS FenceAction, FenceReply, FenceTimer, ChooseSole, FenceOrigin, TerminalOnce, KeepLate, LateFirst
VARIABLES c, r
vars == <<c, r>>

\* One closed-only list, two account/filter bindings, two possible affected
\* sources, three catalog reads. source 0 represents a complete response.
\* Catalog and receipt machines share only their projection onto the row.
None == <<0, 0>>
Init ==
    /\ c = [scope |-> 1, read |-> 1, busy |-> TRUE, list |-> TRUE,
            facts |-> "cold", source |-> 0, origin |-> 0,
            selected |-> None, painted |-> None, badAction |-> FALSE, badRead |-> FALSE]
    /\ r = [op |-> 0, pending |-> FALSE, brief |-> 0, failed |-> 0, timers |-> {},
            effects |-> {}, late |-> {}, dismissed |-> {}, badExpiry |-> FALSE, foreign |-> FALSE]

\* Overlay origin is fixed on open. 0 is closed, 3 is a noncatalog view.
CatalogVisible == c.list /\ (FenceOrigin => c.origin \in {0, c.scope})
Partial == c.facts = "partial"
ActionKey == IF CatalogVisible /\ Partial /\ ~c.busy THEN <<c.scope, c.source>> ELSE None
CatalogRow == IF ~CatalogVisible THEN "quiet"
              ELSE CASE Partial -> "warning" [] c.facts = "cold" -> "initial load"
                     [] OTHER -> "quiet"
Row == CASE r.failed # 0 -> "failure" [] r.brief # 0 -> "receipt"
         [] r.late # {} /\ (LateFirst \/ CatalogRow # "warning") -> "late failure"
         [] OTHER -> CatalogRow
DismissKey(id) == <<3, id>>
FirstKey == IF r.late # {} THEN DismissKey(CHOOSE id \in r.late: TRUE) ELSE ActionKey

\* A fresh query/account discards old evidence. A refresh within its binding
\* retains the last observed completeness; the warning survives in-flight.
Start(scope) ==
    /\ c.read < 3
    /\ c' = [c EXCEPT !.read = @ + 1, !.busy = TRUE, !.scope = scope,
             !.facts = IF scope = c.scope THEN @ ELSE "cold",
             !.source = IF scope = c.scope THEN @ ELSE 0,
             !.selected = None]
    /\ UNCHANGED r

Page(id, source) ==
    /\ id \in 1..c.read /\ c.busy /\ (FenceReply => id = c.read)
    /\ c' = [c EXCEPT !.facts = IF source = 0 THEN "complete" ELSE "partial",
             !.source = source, !.busy = FALSE, !.badRead = id # c.read]
    /\ UNCHANGED r

View ==
    /\ c' = [c EXCEPT !.list = ~@, !.origin = 0, !.selected = None, !.painted = None]
    /\ UNCHANGED r
OpenOrClose ==
    /\ c' = [c EXCEPT !.origin = IF @ # 0 THEN 0 ELSE IF c.list THEN c.scope ELSE 3,
             !.selected = IF c.origin # 0 THEN None ELSE FirstKey,
             !.painted = None]
    /\ UNCHANGED r
Choose ==
    /\ ChooseSole /\ c.origin # 0 /\ ActionKey # None
    /\ c' = [c EXCEPT !.selected = ActionKey, !.painted = None]
    /\ UNCHANGED r
Paint ==
    /\ c.origin # 0
    /\ c' = [c EXCEPT !.painted = c.selected]
    /\ UNCHANGED r
Enter ==
    /\ c.origin # 0 /\ c.painted[1] \in 1..2
    /\ (FenceAction => c.painted = c.selected /\ c.painted = ActionKey)
    /\ c' = [c EXCEPT !.badAction = c.painted # c.selected \/ c.painted # ActionKey,
             !.origin = 0, !.painted = None, !.selected = None,
             !.list = FALSE]
    /\ UNCHANGED r

\* Dismiss a superseded effect's reported failure only by its visible issue
\* key. dismissed is a model witness; consumption of the effect id suffices.
SelectLate(id) ==
    /\ c.origin # 0 /\ id \in r.late
    /\ c' = [c EXCEPT !.selected = DismissKey(id), !.painted = None]
    /\ UNCHANGED r
Dismiss(id) ==
    /\ c.origin # 0 /\ id \in r.late /\ DismissKey(id) = c.selected /\ c.selected = c.painted
    /\ r' = [r EXCEPT !.late = @ \ {id}, !.dismissed = @ \cup {id}]
    /\ c' = [c EXCEPT !.selected = None, !.painted = None]

Command(effect) ==
    /\ r.op < 2
    /\ r' = [r EXCEPT !.op = @ + 1, !.pending = TRUE, !.brief = 0, !.failed = 0,
             !.effects = IF effect THEN @ \cup {r.op + 1} ELSE @]
    /\ UNCHANGED c
\* A foreign window can return the same local command number. A duplicate
\* can return a well-formed success after this window already accepted failure.
Reply(id, local, outcome) ==
    /\ id \in 1..r.op
    /\ LET current == local /\ id = r.op
           publish == (FenceReply => current) /\ (TerminalOnce => r.pending)
       IN r' = IF publish THEN
            [r EXCEPT !.pending = FALSE, !.foreign = ~local, !.effects = @ \ {id},
             !.brief = IF outcome = "brief" THEN id ELSE 0,
             !.failed = IF outcome = "failure" THEN id ELSE 0,
             !.timers = IF outcome = "brief" THEN @ \cup {id} ELSE @]
            ELSE IF local /\ id # r.op /\ id \in r.effects THEN
            [r EXCEPT !.effects = @ \ {id},
             !.late = IF KeepLate /\ outcome = "failure" THEN @ \cup {id} ELSE @]
            ELSE r
    /\ UNCHANGED c
Expire(id) ==
    /\ id \in r.timers
    /\ LET clear == ~FenceTimer \/ r.brief = id
       IN r' = [r EXCEPT !.brief = IF clear THEN 0 ELSE @, !.timers = @ \ {id},
                !.badExpiry = clear /\ r.brief # 0 /\ r.brief # id]
    /\ UNCHANGED c

Next == (\E s \in 1..2: Start(s)) \/ (\E id \in 1..3, s \in 0..2: Page(id, s))
        \/ View \/ OpenOrClose \/ Choose \/ Paint \/ Enter \/ (\E effect \in BOOLEAN: Command(effect))
        \/ (\E id \in 1..2, local \in BOOLEAN, outcome \in {"quiet","brief","failure"}: Reply(id, local, outcome))
        \/ (\E id \in 1..2: Expire(id) \/ SelectLate(id) \/ Dismiss(id))
Spec == Init /\ [][Next]_vars /\ (\A id \in 1..2: WF_vars(Expire(id)))

ExactDispatch == ~c.badAction
CurrentReplies == ~c.badRead /\ ~r.foreign /\ {r.brief, r.failed} \subseteq {0, r.op}
OwnExpiry == ~r.badExpiry
HiddenListQuiet == ~c.list /\ r.late = {} /\ r.brief = 0 /\ r.failed = 0 => Row = "quiet"
PartialWarns == CatalogVisible /\ Partial /\ r.late = {} /\ r.brief = 0 /\ r.failed = 0 => Row = "warning"
InvocationScope == c.origin # 0 /\ c.origin # c.scope => CatalogRow = "quiet" /\ ActionKey = None
\* In a stable view, a lone eligible action is at most three actual steps away.
\* Check each successor for progress; the user's selection is always optional.
SoleRecoverable == c.origin # 0 /\ ActionKey # None =>
    CASE c.selected # ActionKey -> ENABLED (Choose /\ c'.selected = ActionKey)
      [] c.painted # ActionKey -> ENABLED (Paint /\ c'.painted = ActionKey)
      [] OTHER -> ENABLED (Enter /\ ~c'.list /\ ~c'.badAction)
LateVisible == r.late # {} /\ r.brief = 0 /\ r.failed = 0 => Row = "late failure"
NoReopen == r.late \cap r.dismissed = {}
LateFocus == [][(c.origin = 0 /\ c'.origin # 0 /\ r.late # {}) =>
    c'.selected \in {DismissKey(id): id \in r.late}]_vars
LateRecorded == [][\A id \in r.effects: id # r.op /\ Reply(id, TRUE, "failure") => id \in r'.late]_vars
LateOrigin == [][\A id \in r'.late \ r.late:
    id \in r.effects /\ id # r.op /\ Reply(id, TRUE, "failure") /\
    <<r'.pending,r'.brief,r'.failed>> = <<r.pending,r.brief,r.failed>>]_vars
LateDismissed == [][\A id \in r.late \ r'.late: Dismiss(id)]_vars
FailureWins == r.failed # 0 => Row = "failure"
FailureUntilCommand == [][(r.failed # 0 /\ r'.op = r.op) => r'.failed = r.failed]_vars
BriefWins == r.brief # 0 => Row = "receipt"
BriefClears == \A id \in 1..2: (r.brief = id) ~> (r.brief # id)
HonestRefresh == [][(c.read' # c.read /\ c.scope' = c.scope) => c.facts' = c.facts]_vars
=============================================================================
