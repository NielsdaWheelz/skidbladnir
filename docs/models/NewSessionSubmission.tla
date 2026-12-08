------------------------- MODULE NewSessionSubmission -------------------------
EXTENDS Naturals

VARIABLES state, draft, prepare, pending, sent, memory, nextPrepare, nextID
vars == <<state, draft, prepare, pending, sent, memory, nextPrepare, nextID>>
NoRevision == 0
NoDraft == [target |-> "none", kind |-> "none"]
Kinds == {"fresh", "scratch", "native", "terminal", "retained", "multiple", "recovered"}
Drafts == [target : {"a", "b"}, kind : Kinds]
Eligible(d) == d.kind \in {"fresh", "scratch", "native"}
NeedsRevision(d) == d.kind \in {"fresh", "scratch"}
Request(d, id, r, a) == [selection |-> d, id |-> id, revision |-> r, approved |-> a]
NoRequest == Request(NoDraft, 0, NoRevision, FALSE)
Init == /\ state = "editing" /\ draft \in Drafts
        /\ prepare = NoRevision /\ pending = NoRequest /\ sent = NoRequest
        /\ memory = NoDraft /\ nextPrepare = 0 /\ nextID = 0

Edit(d) == /\ state = "editing" /\ draft' = d
           /\ UNCHANGED <<state, prepare, pending, sent, memory, nextPrepare, nextID>>
Enter == /\ state = "editing" /\ nextPrepare < 2 /\ nextID < 2
         /\ IF NeedsRevision(draft)
            THEN /\ state' = "preparing" /\ prepare' = nextPrepare + 1
                 /\ nextPrepare' = prepare' /\ UNCHANGED <<pending, sent, nextID>>
            ELSE /\ state' = "submitted" /\ nextID' = nextID + 1
                 /\ pending' = Request(draft, nextID', NoRevision, FALSE)
                 /\ sent' = pending' /\ UNCHANGED <<prepare, nextPrepare>>
         /\ UNCHANGED <<draft, memory>>
Answer(ticket, outcome) ==
    /\ state = "preparing" /\ ticket = prepare
    /\ prepare' = NoRevision
    /\ IF outcome = "failed"
       THEN /\ state' = "editing" /\ pending' = NoRequest /\ sent' = NoRequest
            /\ UNCHANGED nextID
       ELSE /\ nextID' = nextID + 1
            /\ pending' = Request(draft, nextID', ticket, FALSE)
            /\ IF outcome = "trust"
               THEN /\ state' = "trust" /\ sent' = NoRequest
               ELSE /\ state' = "submitted" /\ sent' = pending'
    /\ UNCHANGED <<draft, memory, nextPrepare>>
Approve == /\ state \in {"trust", "trustUnknown"}
           /\ state' = "submitted" /\ pending' = [pending EXCEPT !.approved = TRUE]
           /\ sent' = pending' /\ UNCHANGED <<draft, prepare, memory, nextPrepare, nextID>>
Cancel == /\ state \in {"preparing", "trust"}
          /\ state' = "editing" /\ prepare' = NoRevision /\ pending' = NoRequest
          /\ UNCHANGED <<draft, sent, memory, nextPrepare, nextID>>
Transition(from, to) ==
    /\ state = from /\ state' = to
    /\ UNCHANGED <<draft, prepare, pending, sent, memory, nextPrepare, nextID>>
Refused == /\ state = "submitted" /\ state' = "editing"
           /\ pending' = NoRequest /\ sent' = NoRequest
           /\ UNCHANGED <<draft, prepare, memory, nextPrepare, nextID>>
Created == /\ state \in {"submitted", "unresolved"} /\ state' = "closed"
           /\ memory' = IF Eligible(sent.selection) THEN sent.selection ELSE memory
           /\ UNCHANGED <<draft, prepare, pending, sent, nextPrepare, nextID>>
Reopen == /\ state = "closed" /\ state' = "editing"
          /\ pending' = NoRequest /\ sent' = NoRequest
          /\ UNCHANGED <<draft, prepare, memory, nextPrepare, nextID>>
Next == Enter \/ Approve \/ Cancel \/ Created \/ Refused \/ Reopen
     \/ (\E d \in Drafts : Edit(d))
     \/ (\E i \in 1..2, r \in {"failed", "trust", "ready"} : Answer(i,r))
     \/ Transition("trust", "trustUnknown")
     \/ Transition("trustUnknown", "parkedApproval") \/ Transition("parkedApproval", "trustUnknown")
     \/ Transition("submitted", "unresolved")
     \/ Transition("unresolved", "parked") \/ Transition("parked", "unresolved")
     \/ Transition("unresolved", "submitted")
Spec == Init /\ [][Next]_vars

Frozen == (sent # NoRequest) => pending = sent /\ sent.id = nextID
Shown == (pending # NoRequest) => pending.selection = draft
RevisionBeforeDispatch == (sent # NoRequest /\ NeedsRevision(sent.selection)) =>
                           sent.revision \in 1..nextPrepare
MemoryOnlyAfterCreation == [][(memory' # memory => Created /\ Eligible(sent.selection))]_vars
NoStalePreparation == [][(state = "preparing" /\ state' \in {"trust", "submitted"}
                         => pending'.revision = prepare)]_vars
NextIDOnlyAfterPrepare == [][(nextID' # nextID /\ NeedsRevision(draft) =>
                               state = "preparing" /\ pending'.revision = prepare)]_vars
NoReplayRewrite == [][(sent # NoRequest /\ sent' # NoRequest => sent' = sent)]_vars
=============================================================================
