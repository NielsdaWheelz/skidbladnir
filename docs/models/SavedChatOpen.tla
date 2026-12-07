----------------------------- MODULE SavedChatOpen -----------------------------
EXTENDS FiniteSets, Naturals
CONSTANT LegacyPaneWitness
Clients == {"a", "b"}
None == "none"
VARIABLES phase, claim, owners, acquired, archived, restored, pane, focus, target
vars == <<phase, claim, owners, acquired, archived, restored, pane, focus, target>>

Init == /\ phase = [i \in Clients |-> "new"] /\ claim = None /\ owners = {}
        /\ acquired = {} /\ archived \in BOOLEAN /\ restored = {}
        /\ pane = {} /\ focus = {} /\ target = {}

ObserveFree(i) == /\ phase[i] = "new" /\ owners = {}
                  /\ phase' = [phase EXCEPT ![i] = "selected"]
                  /\ UNCHANGED <<claim, owners, acquired, archived, restored, pane, focus, target>>
Reserve(i) == /\ phase[i] = "selected" /\ claim = None /\ owners = {}
              /\ claim' = i /\ phase' = [phase EXCEPT ![i] = "reserved"]
              /\ UNCHANGED <<owners, acquired, archived, restored, pane, focus, target>>
Launch(i) == /\ claim = i /\ phase[i] = "reserved"
             /\ phase' = [phase EXCEPT ![i] = "started"] /\ pane' = pane \cup {i}
             /\ UNCHANGED <<claim, owners, acquired, archived, restored, focus, target>>
Restore(i) == /\ phase[i] = "started" /\ archived
              /\ archived' = FALSE /\ restored' = restored \cup {i}
              /\ UNCHANGED <<phase, claim, owners, acquired, pane, focus, target>>
NativeAcquire == /\ owners = {} /\ ~archived /\ owners' = {"native"}
                 /\ UNCHANGED <<phase, claim, acquired, archived, restored, pane, focus, target>>
Resume(i) == /\ phase[i] = "started" /\ ~archived
             /\ IF owners = {}
                   THEN /\ owners' = {i} /\ acquired' = acquired \cup {i}
                        /\ phase' = [phase EXCEPT ![i] = "won"] /\ focus' = focus \cup {i}
                   ELSE /\ phase' = [phase EXCEPT ![i] = "lost"]
                        /\ UNCHANGED <<owners, acquired, focus>>
             /\ UNCHANGED <<claim, archived, restored, pane, target>>
Confirm(i) == /\ claim = i /\ i \in pane
              /\ phase[i] \in {"started", "won", "lost"}
              /\ (LegacyPaneWitness \/ i \in owners)
              /\ phase' = [phase EXCEPT ![i] = "created"] /\ claim' = None
              /\ UNCHANGED <<owners, acquired, archived, restored, pane, focus, target>>
Busy(i) == /\ claim = i /\ phase[i] = "lost"
           /\ phase' = [phase EXCEPT ![i] = IF i \in restored THEN "restored_busy" ELSE "busy"]
           /\ claim' = None
           /\ UNCHANGED <<owners, acquired, archived, restored, pane, focus, target>>
Release(p) == /\ p \in owners /\ owners' = owners \ {p} /\ focus' = focus \ {p}
              /\ UNCHANGED <<phase, claim, acquired, archived, restored, pane, target>>
ChangeFocus(i) == /\ i \in focus /\ focus' = focus \ {i}
                  /\ UNCHANGED <<phase, claim, owners, acquired, archived, restored, pane, target>>
Route(i) == /\ i \in owners \cap focus /\ phase[i] = "created"
            /\ target' = target \cup {i}
            /\ UNCHANGED <<phase, claim, owners, acquired, archived, restored, pane, focus>>
Next == NativeAcquire \/ (\E p \in Clients \cup {"native"} : Release(p))
        \/ (\E i \in Clients : ObserveFree(i) \/ Reserve(i) \/ Launch(i) \/ Restore(i)
                           \/ Resume(i) \/ Confirm(i) \/ Busy(i) \/ ChangeFocus(i) \/ Route(i))
Spec == Init /\ [][Next]_vars
OneWriter == Cardinality(owners) <= 1
Receipts == /\ \A i \in Clients : phase[i] = "created" => i \in acquired
            /\ \A i \in Clients : phase[i] = "restored_busy" => i \in restored /\ ~archived
            /\ \A i \in Clients : phase[i] = "busy" => i \notin restored
            /\ target \subseteq acquired
Reservation == {i \in Clients : phase[i] \in {"reserved","started","won","lost"}} =
                  (IF claim = None THEN {} ELSE {claim})
=============================================================================
