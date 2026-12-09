------------------------------ MODULE MixedHistory -----------------------------
EXTENDS Naturals, Sequences

CONSTANTS CutFrontier, CutAnchors
Native == <<"n1", "n2", "n3">>
App == <<"a1", "a2">>

VARIABLES adjacent, native, app, remaining, shown
vars == <<adjacent, native, app, remaining, shown>>

Init == /\ adjacent \in SUBSET (1..Len(App))
        /\ native = 1
        /\ app = 1
        /\ remaining \in 1..2
        /\ shown = <<>>

EmitApp == /\ remaining > 0
           /\ app <= Len(App)
           /\ native = app + 1
           /\ shown' = Append(shown, [id |-> App[app],
                 order |-> IF CutAnchors \/ app \in adjacent THEN "placed" ELSE "unknown"])
           /\ app' = app + 1
           /\ remaining' = remaining - 1
           /\ UNCHANGED <<adjacent, native>>

EmitNative == /\ remaining > 0
              /\ native <= Len(Native)
              /\ app > native - 1
              /\ shown' = Append(shown, [id |-> Native[native], order |-> "native"])
              /\ native' = native + 1
              /\ remaining' = remaining - 1
              /\ UNCHANGED <<adjacent, app>>

NextPage == /\ remaining = 0
            /\ native <= Len(Native)
            /\ remaining' \in 1..2
            /\ app' = IF CutFrontier /\ app > 1 /\ native = app THEN app - 1 ELSE app
            /\ UNCHANGED <<adjacent, native, shown>>

Finished == /\ native = Len(Native) + 1
            /\ UNCHANGED vars

Next == EmitApp \/ EmitNative \/ NextPage \/ Finished
Spec == Init /\ [][Next]_vars /\ WF_vars(Next)

IDs(records) == [k \in DOMAIN records |-> records[k].id]
NoRepeat == \A i,j \in DOMAIN shown : shown[i].id = shown[j].id => i = j
NativeOrder == IDs(SelectSeq(shown, LAMBDA r : r.order = "native")) = SubSeq(Native, 1, native - 1)
AppCustody == IDs(SelectSeq(shown, LAMBDA r : r.order # "native")) = SubSeq(App, 1, app - 1)
ExactOrder == \A i \in 1..Len(App) : \A k \in DOMAIN shown :
                 shown[k].id = App[i] => ((shown[k].order = "placed") <=> (i \in adjacent))
Complete == <> (native = Len(Native) + 1 /\ app = Len(App) + 1)
=============================================================================
