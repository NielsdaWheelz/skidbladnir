---------------------------- MODULE BirthOffer -----------------------------
EXTENDS Naturals
CONSTANTS Mode, MaxRevision
(* One pane, one unchanged provider process, two native threads, one operation.
   These four views describe the provider's actual input receiver. *)
Views == {"a-writable", "b-writable", "a-modal", "a-read-only"}
CanOpen(view) == view = "a-writable"
EmptySample == [rev |-> 0, usable |-> FALSE]
EmptyReply == [history |-> "none", granted |-> FALSE, atView |-> "none",
               atRev |-> 0, witnessRev |-> 0]

VARIABLES phase, view, rev, crashed, commitView, history, sample, reply
vars == <<phase, view, rev, crashed, commitView, history, sample, reply>>

Init == /\ phase = "dispatched" /\ view = "a-writable" /\ rev = 1
        /\ crashed = FALSE /\ commitView = "none" /\ history = "none"
        /\ sample = EmptySample /\ reply = EmptyReply

(* Birth publication is durable. Both rewrites are on the host; the provider
   remains alive even when the host process crashes between its two commits. *)
RecordBirth == /\ phase = "dispatched" /\ CanOpen(view)
               /\ phase' = "birth-recorded"
               /\ UNCHANGED <<view, rev, crashed, commitView, history, sample, reply>>
Crash == /\ phase = "birth-recorded" /\ phase' = "recovering" /\ crashed' = TRUE
         /\ sample' = EmptySample
         /\ UNCHANGED <<view, rev, commitView, history, reply>>
CommitOperation == /\ phase \in {"birth-recorded","recovering"}
                   /\ phase' = "committed" /\ history' = "opened" /\ commitView' = view
                   /\ UNCHANGED <<view, rev, crashed, sample, reply>>

(* A modal, a read-only fallback and a thread switch all change the same
   birth-bound revision. No participant infers a transition from the PID. *)
ProviderChange == /\ phase # "dispatched" /\ rev < MaxRevision
                  /\ \E v \in Views \ {view}: view' = v
                  /\ rev' = rev + 1
                  /\ UNCHANGED <<phase, crashed, commitView, history, sample, reply>>

ReadProvider == /\ phase = "committed" /\ sample = EmptySample
                /\ sample' = [rev |-> rev, usable |-> CanOpen(view)]
                /\ UNCHANGED <<phase, view, rev, crashed, commitView, history, reply>>

(* One response/authorization instant, optionally after a slow catalog read.
   'saved' reuses the durable birth handle regardless of today's focus.
   'cached' accepts a previously usable sample without rechecking its revision.
   'rewrite' mutates historical success when the current offer is withheld. *)
Respond == /\ phase = "committed" /\ (Mode = "saved" \/ sample # EmptySample)
           /\ LET grant == CASE Mode = "saved" -> history = "opened"
                                [] Mode = "cached" -> sample.usable
                                [] OTHER -> sample.usable /\ sample.rev = rev
                  answer == IF Mode = "rewrite" /\ ~grant THEN "unverified" ELSE history
                  witness == IF Mode = "saved" THEN 1 ELSE sample.rev
              IN /\ reply' = [history |-> answer, granted |-> grant, atView |-> view,
                               atRev |-> rev, witnessRev |-> witness]
                 /\ history' = answer
           /\ sample' = EmptySample
           /\ UNCHANGED <<phase, view, rev, crashed, commitView>>

Next == RecordBirth \/ Crash \/ CommitOperation \/ ProviderChange \/ ReadProvider \/ Respond
Spec == Init /\ [][Next]_vars

HistoricalSuccess == /\ (phase = "committed" => history = "opened")
                     /\ reply.history \in {"none","opened"}
SoundAtIssue == reply.granted => CanOpen(reply.atView)
FreshAtIssue == reply.granted => reply.witnessRev = reply.atRev

(* Coverage, specific adverse interleavings and the intentional horizon. These
   assertions are negated existential witnesses; a violation demonstrates one. *)
NoWrongThread == ~(reply.granted /\ reply.atView = "b-writable")
NoModalOffer == ~(reply.granted /\ reply.atView = "a-modal")
NoReadOnlyOffer == ~(reply.granted /\ reply.atView = "a-read-only")
NoCrashStaleOffer == ~(crashed /\ commitView = "b-writable" /\ reply.granted /\ reply.atView = "b-writable")
NoStaleABA == ~(reply.granted /\ CanOpen(reply.atView) /\ reply.witnessRev # reply.atRev)
NoCrashHeldReplay == ~(crashed /\ commitView = "b-writable" /\ reply.history = "opened" /\
                       ~reply.granted /\ reply.atView = "b-writable")
NoUsableOffer == ~reply.granted
LaterStillUsable == reply.granted => CanOpen(view)
=============================================================================
