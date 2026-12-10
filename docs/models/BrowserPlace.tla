--------------------------- MODULE BrowserPlace ----------------------------
EXTENDS Naturals, TLC
CONSTANT Weak
VARIABLE s
vars == <<s>>

\* Bar owns the gesture/paint proof. This boundary accepts an outcome only
\* with that proof, while page custody and effects belong to their owners.
Views == {"list", "visit", "worktrees", "defaults"}
Questions == {"none", "create", "remove", "edit"}
Roots == {"base", "a", "b"}
Scopes == {"machine", "project"}
Drafts == [dir : Roots, group : {"derived", "explicit"}, trust : BOOLEAN]
EmptyDraft == [dir |-> "base", group |-> "derived", trust |-> FALSE]
SetDir(d, dir) == IF d.dir = dir THEN d ELSE [d EXCEPT !.dir = dir, !.trust = FALSE]
None == "none"
Page == s.view \in {"worktrees", "defaults"}
Selected == IF s.pick = 1 THEN "a" ELSE "b"
MaxPick(n) == IF s.pick > n THEN s.pick ELSE n

Init == s = [view |-> "list", origin |-> "list", originLive |-> FALSE,
             page |-> 0, question |-> None, draft |-> EmptyDraft, parked |-> FALSE,
             grant |-> FALSE, pick |-> 0, rows |-> 0, pending |-> 0,
             editScope |-> "machine", writeCount |-> 0,
             defaults |-> [p \in Scopes |-> [model |-> p, enabled |-> FALSE]],
             roots |-> Roots \ {"base"}]

Visit ==
    /\ s.view = "list" /\ s.question = None
    /\ s' = [s EXCEPT !.view = "visit", !.originLive = TRUE]
StartCreate(d) ==
    /\ ~Page /\ s.question = None /\ d \in Drafts
    /\ s' = [s EXCEPT !.question = "create", !.draft = d, !.grant = FALSE]
OpenPage(p) ==
    /\ s.page < 2 /\ ~Page
    /\ IF p = "worktrees" THEN s.question = "create" ELSE s.question = None
    /\ s' = [s EXCEPT !.view = p, !.origin = s.view, !.page = @ + 1,
             !.question = None, !.grant = FALSE, !.rows = 0, !.pick = 0,
             !.parked = p = "worktrees" /\ Weak # "drop park"]
RetireOrigin ==
    /\ Page /\ s.origin = "visit" /\ s.originLive
    /\ s' = [s EXCEPT !.originLive = FALSE]
Return(root) ==
    /\ Page /\ s.question = None
    /\ root = None \/ (s.view = "worktrees" /\ root \in s.roots /\ s.pick > 0 /\ root = Selected)
    /\ s' = [s EXCEPT !.view = IF s.parked THEN "list"
                               ELSE IF s.originLive \/ Weak = "return dead" THEN s.origin ELSE "list",
             !.question = IF s.parked THEN "create" ELSE None,
             !.draft = IF s.parked /\ root # None THEN SetDir(@, root) ELSE @,
             !.parked = FALSE, !.grant = FALSE]
CancelQuestion ==
    /\ s.question # None
    /\ s' = [s EXCEPT !.question = None, !.grant = FALSE]

ReadPage ==
    /\ Page /\ s.pending = 0
    /\ s' = [s EXCEPT !.pending = s.page]
Reply ==
    /\ s.pending > 0
    /\ s' = [s EXCEPT !.pending = 0,
             !.rows = IF Page /\ (s.pending = s.page \/ Weak = "late reply") THEN 2 ELSE @,
             !.pick = IF Page /\ (s.pending = s.page \/ Weak = "late reply") THEN MaxPick(1) ELSE @]
Move(n) ==
    /\ Page /\ s.question = None /\ s.rows > 0 /\ n \in 0..3
    /\ s' = [s EXCEPT !.pick = IF n < 1 THEN 1 ELSE IF n > s.rows THEN s.rows ELSE n]

Ask(q, scope) ==
    /\ Page /\ s.question = None /\ s.pick > 0
    /\ IF q = "remove" THEN s.view = "worktrees" /\ Selected \in s.roots ELSE s.view = "defaults"
    /\ s' = [s EXCEPT !.question = q, !.editScope = scope, !.grant = FALSE]
Grant ==
    /\ s.question \in {"remove", "edit"} /\ ~s.grant
    /\ s' = [s EXCEPT !.grant = TRUE]
Confirm(root) ==
    /\ s.question \in {"remove", "edit"}
    /\ s.grant \/ Weak = "held enter"
    /\ IF s.question = "remove" THEN root \in s.roots /\ (root = Selected \/ Weak = "other root")
       ELSE s.writeCount < 2
    /\ LET target == IF Weak = "wrong scope"
                     THEN CHOOSE p \in Scopes : p # s.editScope ELSE s.editScope
       IN s' = [s EXCEPT !.question = None, !.grant = FALSE,
                !.roots = IF s.question = "remove" THEN @ \ {root} ELSE @,
                !.writeCount = IF s.question = "edit" THEN @ + 1 ELSE @,
                !.defaults[target].enabled = IF s.question = "edit" THEN ~@ ELSE @]

Next ==
    \/ Visit \/ \E d \in Drafts : StartCreate(d)
    \/ \E p \in {"worktrees", "defaults"} : OpenPage(p)
    \/ RetireOrigin \/ \E r \in s.roots \cup {None} : Return(r) \/ CancelQuestion
    \/ ReadPage \/ Reply \/ \E n \in 0..3 : Move(n)
    \/ \E q \in {"remove", "edit"}, p \in Scopes : Ask(q, p)
    \/ Grant \/ \E r \in s.roots \cup {None} : Confirm(r)
Spec == Init /\ [][Next]_vars

ParkCustody == s.parked = (s.view = "worktrees")
ReturnCustody == ~Page /\ ~s.originLive => s.view # "visit"
CursorInFrame == IF s.rows = 0 THEN s.pick = 0 ELSE s.pick \in 1..s.rows
QuestionsOnTheirPage ==
    /\ s.question = "remove" => s.view = "worktrees"
    /\ s.question = "edit" => s.view = "defaults"
    /\ s.question = "create" => ~Page

KeepParkedDraft == [][s.parked /\ s'.parked => s'.draft = s.draft]_vars
ReturnDraft ==
    [][s.parked /\ ~s'.parked =>
          s'.question = "create" /\ ~s'.grant /\
          (s'.draft = s.draft \/ (Selected \in s.roots /\ s'.draft = SetDir(s.draft, Selected)))]_vars
StaleReplyInert ==
    [][s.pending > 0 /\ s'.pending = 0 /\ (~Page \/ s.pending # s.page) =>
          <<s'.rows, s'.pick>> = <<s.rows, s.pick>>]_vars
GrantBeforeEffect ==
    [][(s'.roots # s.roots \/ s'.writeCount # s.writeCount) => s.grant]_vars
ExactRemoval == [][s'.roots # s.roots => s'.roots = s.roots \ {Selected}]_vars
OneLineExactScope ==
    [][s'.writeCount # s.writeCount => s.question = "edit" /\
          s'.defaults = [s.defaults EXCEPT ![s.editScope].enabled = ~@]]_vars

NeverReturnsAfterRemoval == ~(s.view = "list" /\ s.question = "create" /\
                              s.roots = {"b"} /\ s.draft.dir = "b" /\ s.draft.group = "explicit")
NeverWritesDefault == s.writeCount = 0
=============================================================================
