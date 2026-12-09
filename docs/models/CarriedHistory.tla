---------------------------- MODULE CarriedHistory ----------------------------
CONSTANTS CutIdentity, CutRawScope, CutGap

Visitors == {"old", "active"}
Modes == {"same-app", "fork"}
RawOrigins == {"none", "old", "active"}
Key(visit) == <<IF CutIdentity THEN "" ELSE visit, "shared-item-id">>

VARIABLES mode, retained, currentCovered, visible, gap, selected, raw
vars == <<mode, retained, currentCovered, visible, gap, selected, raw>>

Init == /\ mode = "original"
        /\ retained \in BOOLEAN
        /\ currentCovered = FALSE
        /\ visible = {}
        /\ gap = FALSE
        /\ selected = "none"
        /\ raw = "none"

Carry == /\ mode = "original"
         /\ mode' \in Modes
         /\ UNCHANGED <<retained, currentCovered, visible, gap, selected, raw>>

Reopen == /\ mode \in Modes
          /\ currentCovered' = TRUE
          /\ visible' = {"active"} \cup (IF retained THEN {"old"} ELSE {})
          /\ gap' = ~CutGap
          /\ UNCHANGED <<mode, retained, selected, raw>>

Inspect == /\ currentCovered
           /\ selected' \in Visitors
           /\ raw' = IF selected' = "active" \/ CutRawScope
                         \/ (mode = "same-app" /\ selected' \in visible)
                     THEN selected' ELSE "none"
           /\ UNCHANGED <<mode, retained, currentCovered, visible, gap>>

Next == Carry \/ Reopen \/ Inspect
Spec == Init /\ [][Next]_vars

TypeOK == /\ mode \in Modes \cup {"original"}
          /\ currentCovered \in BOOLEAN /\ gap \in BOOLEAN /\ retained \in BOOLEAN
          /\ visible \subseteq Visitors /\ selected \in RawOrigins /\ raw \in RawOrigins
Separate == \A v,w \in visible : Key(v) = Key(w) => v = w
OriginalScope == raw # "none" => raw = selected /\ raw \in visible
                                /\ (raw = "old" => mode = "same-app")
PriorUnknown == currentCovered => gap
=============================================================================
