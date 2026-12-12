---- MODULE ArchiveDeleteBinding ----
CONSTANT Weak
VARIABLES native, question, request, deleted
vars == <<native, question, request, deleted>>

\* One app conversation may retain its identity while its native root changes.
\* The dispatch records the native id sent to the provider.
Init == /\ native = "original" /\ question = "" /\ request = "" /\ deleted = ""
Offer == /\ question = "" /\ request = "" /\ question' = native
         /\ UNCHANGED <<native, request, deleted>>
Rebind == /\ native = "original" /\ native' = "replacement"
          /\ UNCHANGED <<question, request, deleted>>
Confirm == /\ question # "" /\ request = "" /\ request' = question /\ question' = ""
           /\ UNCHANGED <<native, deleted>>
Delete == /\ request # "" /\ deleted = "" /\ (native = request \/ Weak)
          /\ deleted' = native /\ UNCHANGED <<native, question, request>>
Next == Offer \/ Rebind \/ Confirm \/ Delete
Spec == Init /\ [][Next]_vars
ExactNativeRoot == deleted = "" \/ deleted = request
NeverDeletes == deleted = ""
====
