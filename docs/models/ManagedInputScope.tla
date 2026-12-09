-------------------------- MODULE ManagedInputScope ---------------------------
EXTENDS Naturals, FiniteSets
CONSTANT Weak
(*
Two distinct input ids; input 1 starts turn 1. Input 2 can steer into it or
start turn 2. The turns can overlap. "fence" means that the effect owner can
atomically check exact active turn AND exclusive input membership while
interrupting. That is an implementation obligation, not a property of an
ordinary interrupt RPC or of a preceding metadata read.
*)
Inputs == {1, 2}
Turns == {1, 2}
VARIABLES second, ended, available, acked, disposed, fence, stop,
          questionKind, questionID, reported, reportKind
vars == <<second, ended, available, acked, disposed, fence, stop,
          questionKind, questionID, reported, reportKind>>
Turn(i) == IF i = 1 THEN 1 ELSE second
Members(t) == {i \in Inputs : Turn(i) = t}
Init ==
    /\ second = 0 /\ ended = {} /\ available = {} /\ acked = {}
    /\ disposed = FALSE /\ fence \in BOOLEAN /\ stop = "none"
    /\ questionKind = "none" /\ questionID = 0
    /\ reported = 0 /\ reportKind = "none"

BindSecond(t) ==
    /\ ~disposed /\ second = 0 /\ t \notin ended /\ second' = t
    /\ UNCHANGED <<ended, available, acked, disposed, fence, stop,
                   questionKind, questionID, reported, reportKind>>
Seal(t) ==
    /\ ended' = ended \cup {t} /\ available' = available \cup Members(t)
Finish(t) ==
    /\ ~disposed /\ Members(t) # {} /\ t \notin ended /\ Seal(t)
    /\ UNCHANGED <<second, acked, disposed, fence, stop,
                   questionKind, questionID, reported, reportKind>>
SelectStop ==
    /\ ~disposed /\ stop = "none" /\ 1 \notin ended /\ Members(1) = {1}
    /\ stop' = "selected"
    /\ UNCHANGED <<second, ended, available, acked, disposed, fence,
                   questionKind, questionID, reported, reportKind>>
ApplyStop ==
    /\ ~disposed /\ stop = "selected"
    /\ IF (fence \/ Weak = "noFence") /\ 1 \notin ended /\
          (Members(1) = {1} \/ Weak = "stale")
       THEN /\ stop' = "applied" /\ Seal(1)
       ELSE /\ stop' = "refused" /\ UNCHANGED <<ended, available>>
    /\ UNCHANGED <<second, acked, disposed, fence,
                   questionKind, questionID, reported, reportKind>>

Read(i) ==
    /\ ~disposed /\ i \in available
    /\ available' = IF Weak = "consume" THEN available \ {i} ELSE available
    /\ UNCHANGED <<second, ended, acked, disposed, fence, stop,
                   questionKind, questionID, reported, reportKind>>
Ack(i) ==
    /\ ~disposed /\ i \in available /\ acked' = acked \cup {i}
    /\ available' = available \ (IF Weak = "ackTurn" THEN Members(Turn(i)) ELSE {i})
    /\ UNCHANGED <<second, ended, disposed, fence, stop,
                   questionKind, questionID, reported, reportKind>>
Dispose ==
    /\ ~disposed /\ disposed' = TRUE /\ available' = {}
    /\ UNCHANGED <<second, ended, acked, fence, stop,
                   questionKind, questionID, reported, reportKind>>

Ask(kind, id) ==
    /\ ~disposed /\ questionKind = "none"
    /\ CASE kind = "input" -> Turn(id) # 0 /\ Turn(id) \notin ended
         [] kind = "turn" -> Members(id) # {} /\ id \notin ended
         [] OTHER -> id = 0
    /\ questionKind' = kind /\ questionID' = id
    /\ UNCHANGED <<second, ended, available, acked, disposed, fence, stop,
                   reported, reportKind>>
Relevant(i) == CASE questionKind = "input" -> questionID = i
                 [] questionKind = "turn" -> questionID = Turn(i)
                 [] OTHER -> FALSE
ReportQuestion(i) ==
    /\ ~disposed /\ reported = 0 /\ Turn(i) # 0 /\ Turn(i) \notin ended
    /\ questionKind # "none" /\ (Relevant(i) \/ Weak = "question")
    /\ reported' = i /\ reportKind' = questionKind
    /\ UNCHANGED <<second, ended, available, acked, disposed, fence, stop,
                   questionKind, questionID>>

Next == SelectStop \/ ApplyStop \/ Dispose \/ Ask("session", 0)
        \/ (\E i \in Inputs : Ask("input", i) \/ Read(i) \/ Ack(i) \/ ReportQuestion(i))
        \/ (\E t \in Turns : Ask("turn", t) \/ BindSecond(t) \/ Finish(t))
Spec == Init /\ [][Next]_vars

StopHonest == stop = "applied" => fence /\ Members(1) = {1}
Retained == available = (IF disposed THEN {} ELSE {i \in Inputs : Turn(i) \in ended} \ acked)
AttentionHonest == reported # 0 => Relevant(reported) /\ reportKind = questionKind
=============================================================================
