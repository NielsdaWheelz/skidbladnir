-------------------------- MODULE ReaderSurface --------------------------
(* DesktopFrame owns the rectangle; ReaderFocus owns rank within Pending.
   This model checks the stage tenant's one input owner and async fences. *)
CONSTANTS None, Weak
Readers == {"a", "b"}
Homes == {"draft", "pending", "transcript"}
Pages == {"picker", "diff", "file"}
Surfaces == Homes \cup Pages \cup {"ask"}
Sizes == {"split", "whole"}
Redacted == [mark |-> None, fresh |-> FALSE]

VARIABLES reader, home, surface, size, item, shown, hit, reply
vars == <<reader, home, surface, size, item, shown, hit, reply>>
Scope == <<reader, surface>>
Mark == <<Scope, size, item>>

Init ==
    /\ reader = "a" /\ home = "draft" /\ surface = "draft"
    /\ size = "split" /\ item = "one"
    /\ shown = Redacted /\ hit = Redacted /\ reply = Redacted

\* Invalidation records that a physical capture crossed a transition,
\* even if a later frame has the same scope, geometry and selected item.
FencePaint ==
    /\ shown' = [shown EXCEPT !.fresh = FALSE]
    /\ hit' = [hit EXCEPT !.fresh = FALSE]

Visit(r, h, s) ==
    /\ reader' = r /\ home' = h /\ surface' = s
    /\ FencePaint /\ reply' = [reply EXCEPT !.fresh = FALSE]
    /\ UNCHANGED <<size, item>>

Focus(s) == surface \in Homes /\ s # surface /\ Visit(reader, s, s)
Open(s) == surface \in Homes /\ Visit(reader, home, s)
Nested == surface = "diff" /\ Visit(reader, home, "file")
Esc ==
    /\ surface \in (Pages \cup {"ask"})
    /\ Visit(reader, home, IF surface = "file" THEN "diff"
                           ELSE IF Weak = "return" THEN "draft" ELSE home)
Resize(s) ==
    /\ s # size /\ size' = s /\ FencePaint
    /\ UNCHANGED <<reader, home, surface, item, reply>>
Reorder(i) ==
    /\ surface = "picker" /\ i # item /\ item' = i /\ FencePaint
    /\ UNCHANGED <<reader, home, surface, size, reply>>

Paint ==
    /\ shown' = [mark |-> Mark, fresh |-> TRUE]
    /\ UNCHANGED <<reader, home, surface, size, item, hit, reply>>
Press ==
    /\ hit = Redacted /\ shown # Redacted /\ hit' = shown
    /\ UNCHANGED <<reader, home, surface, size, item, shown, reply>>
ClickGrants == hit # Redacted /\ shown.fresh /\ hit.mark = Mark
               /\ (hit.fresh \/ Weak = "click")
Release == hit # Redacted /\ hit' = Redacted /\ UNCHANGED <<reader, home, surface, size, item, shown, reply>>

Read ==
    /\ surface \in Pages /\ reply = Redacted
    /\ reply' = [mark |-> Scope, fresh |-> TRUE]
    /\ UNCHANGED <<reader, home, surface, size, item, shown, hit>>
ReadGrants == reply # Redacted /\ reply.mark = Scope /\ (reply.fresh \/ Weak = "reply")
Settle == reply # Redacted /\ reply' = Redacted /\ UNCHANGED <<reader, home, surface, size, item, shown, hit>>

WritesPaste ==
    CASE surface \in {"draft", "picker", "ask"} -> surface
      [] Weak = "paste" /\ surface \notin Homes -> "draft"
      [] OTHER -> None

Next ==
    \/ \E h \in Homes: Focus(h)
    \/ \E s \in {"picker", "diff", "ask"}: Open(s)
    \/ \E r \in Readers \ {reader}: Visit(r, "draft", "draft")
    \/ Nested \/ Esc \/ \E s \in Sizes: Resize(s)
    \/ \E i \in {"one", "two"}: Reorder(i)
    \/ Paint \/ Press \/ Release \/ Read \/ Settle
Spec == Init /\ [][Next]_vars

TypeOK == /\ reader \in Readers /\ home \in Homes /\ surface \in Surfaces /\ size \in Sizes
          /\ item \in {"one", "two"}
          /\ surface \in Homes => surface = home
OnePasteOwner == WritesPaste \in {surface, None}
FreshClick == ClickGrants => hit.fresh /\ shown.mark = hit.mark
FreshRead == ReadGrants => reply.fresh
ExactReturn == [][Esc => reader' = reader /\ home' = home /\ size' = size /\
                          surface' = (IF surface = "file" THEN "diff" ELSE home)]_vars
CanOpenAndClick == ~(surface = "picker" /\ ClickGrants /\ ReadGrants)
=============================================================================
