------------------------ MODULE RecoveryStableGroup -------------------------
EXTENDS Naturals

CONSTANTS Stable, Exact, ChildFirst, MaxEpoch
VARIABLES epoch, online, revision, linked, plan, prepared, done
vars == <<epoch, online, revision, linked, plan, prepared, done>>
Slots == {"parent", "child"}

Init == /\ epoch = [s \in Slots |-> 0] /\ online = Slots
        /\ revision = 0 /\ linked = TRUE /\ plan = <<>>
        /\ prepared = {} /\ done = {}

Lose(s) == /\ s \in online \ done
           /\ online' = online \ {s}
           /\ UNCHANGED <<epoch, revision, linked, plan, prepared, done>>

Rebind(s) == /\ s \notin online \cup done /\ epoch[s] < MaxEpoch
             /\ online' = online \cup {s}
             /\ epoch' = [epoch EXCEPT ![s] = @ + 1]
             /\ UNCHANGED <<revision, linked, plan, prepared, done>>

Edit == /\ prepared = {} /\ done = {} /\ revision = 0
        /\ linked' = ~linked /\ revision' = revision + 1
        /\ UNCHANGED <<epoch, online, plan, prepared, done>>

Preview == /\ plan = <<>> /\ "parent" \in online
           /\ LET includes == linked /\ (Stable \/ epoch["parent"] = 0)
              IN /\ includes => "child" \in online
                 /\ plan' = [epochs |-> epoch, rev |-> revision, child |-> includes,
                              owed |-> linked]
           /\ UNCHANGED <<epoch, online, revision, linked, prepared, done>>

Prepare(s) == /\ plan # <<>> /\ s \in online \ prepared /\ plan.rev = revision
              /\ s = "child" => (plan.child /\ "parent" \in prepared)
              /\ Exact => epoch[s] = plan.epochs[s]
              /\ prepared' = prepared \cup {s}
              /\ UNCHANGED <<epoch, online, revision, linked, plan, done>>

Execute(s) == /\ plan # <<>> /\ s \in (prepared \cap online) \ done
              /\ plan.child => "child" \in prepared
              /\ Exact => epoch[s] = plan.epochs[s]
              /\ (ChildFirst /\ s = "parent" /\ plan.child) => "child" \in done
              /\ done' = done \cup {s}
              /\ UNCHANGED <<epoch, online, revision, linked, plan, prepared>>

Abort == /\ plan # <<>> /\ done = {} /\ plan' = <<>> /\ prepared' = {}
         /\ UNCHANGED <<epoch, online, revision, linked, done>>

Next == Edit \/ Preview \/ Abort \/ \E s \in Slots: Lose(s) \/ Rebind(s) \/ Prepare(s) \/ Execute(s)
Spec == Init /\ [][Next]_vars

CompletePlan == IF plan = <<>> THEN TRUE ELSE plan.owed => plan.child
ExactEffect == \A s \in done: epoch[s] = plan.epochs[s]
SafeOrder == IF "parent" \in done THEN plan.child => "child" \in done ELSE TRUE
=============================================================================
