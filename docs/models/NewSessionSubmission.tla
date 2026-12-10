---- MODULE NewSessionSubmission ----
EXTENDS Naturals
CONSTANT Weak
VARIABLES draft, shown, trust, flight, used, key, memory
vars == <<draft, shown, trust, flight, used, key, memory>>
Kinds == {"terminal", "fresh", "saved"}
Drafts == [kind : Kinds, rev : 1..2]
NoDraft == [kind |-> "none", rev |-> 0]
NoTrust == [draft |-> NoDraft, key |-> 0]
NoFlight == [draft |-> NoDraft, key |-> 0, attached |-> FALSE]
Init == /\ draft \in Drafts /\ shown = NoDraft /\ trust = NoTrust /\ flight = NoFlight
        /\ used = {} /\ key = 1 /\ memory = NoDraft
Inspect == /\ draft.kind = "fresh" /\ flight = NoFlight
           /\ trust' = [draft |-> draft, key |-> key]
           /\ UNCHANGED <<draft, shown, flight, used, key, memory>>
Paint == /\ shown' = draft /\ UNCHANGED <<draft, trust, flight, used, key, memory>>
Edit(d) == /\ flight = NoFlight /\ d # draft
           /\ draft' = d /\ trust' = IF Weak = "keep-verdict" THEN trust ELSE NoTrust
           /\ UNCHANGED <<shown, flight, used, key, memory>>
Put == /\ draft # NoDraft /\ flight = NoFlight
       /\ (draft = shown \/ Weak = "launch-first")
       /\ (draft.kind # "fresh" \/ trust = [draft |-> draft, key |-> key])
       /\ flight' = [draft |-> draft, key |-> key, attached |-> TRUE]
       /\ draft' = NoDraft /\ used' = used \cup {key}
       /\ memory' = IF Weak = "memory-early" /\ draft.kind = "fresh" THEN draft ELSE memory
       /\ UNCHANGED <<shown, trust, key>>
Leave(d) == /\ flight # NoFlight /\ draft' = d
            /\ flight' = [flight EXCEPT !.attached = FALSE]
            /\ UNCHANGED <<shown, trust, used, key, memory>>
Refusal == /\ flight # NoFlight /\ key < 2
           /\ draft' = IF (draft = NoDraft /\ flight.attached) \/ Weak = "reopen-over"
                       THEN flight.draft ELSE draft
           /\ flight' = NoFlight /\ key' = IF Weak = "keep-key" THEN key ELSE key + 1
           /\ shown' = NoDraft /\ trust' = NoTrust
           /\ UNCHANGED <<used, memory>>
Birth(eligible) == /\ flight # NoFlight /\ key < 2
                   /\ memory' = IF eligible /\ flight.draft.kind = "fresh" THEN flight.draft ELSE memory
                   /\ key' = key + 1 /\ flight' = NoFlight /\ trust' = NoTrust
                   /\ UNCHANGED <<draft, shown, used>>
Next == Inspect \/ Paint \/ Put \/ Refusal \/ (\E b \in BOOLEAN : Birth(b))
        \/ (\E d \in Drafts : Edit(d) \/ Leave(d))
Spec == Init /\ [][Next]_vars
GrantBeforePut == [][Put => draft = shown]_vars
NoRefusedReuse == (flight = NoFlight) => key \notin used
TrustBound == (flight = NoFlight /\ trust # NoTrust) => trust.draft = draft /\ trust.key = key
NoClobber == [][(Refusal /\ draft # NoDraft) => UNCHANGED draft]_vars
MemoryOnlyAfterCreation == [][(memory' # memory) => Birth(TRUE) /\ flight.draft.kind = "fresh"]_vars
NeverGranted == flight = NoFlight
====
