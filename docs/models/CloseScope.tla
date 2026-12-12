------------------------------ MODULE CloseScope ------------------------------
EXTENDS Naturals
CONSTANT Weak

\* The painted view is a prediction. The host seals currently verifiable
\* participants after the keyed write. Inventory publication and host births
\* are independent. Exact per-participant exit is owned by SessionClose.
Root == "root"
Scopes == {s \in SUBSET {Root, "a", "b"} : Root \in s}
VARIABLES phase, observed, host, predicted, sealed, authority, ended, reported
vars == <<phase, observed, host, predicted, sealed, authority, ended, reported>>

Init ==
    /\ phase = "idle" /\ observed = {Root} /\ host = {Root}
    /\ predicted = {} /\ sealed = {} /\ authority = {} /\ ended = {}
    /\ reported = <<{}, {}>>

Observe(s) ==
    /\ observed' = s
    /\ UNCHANGED <<phase, host, predicted, sealed, authority, ended, reported>>

ChangeHost(s) ==
    /\ host' = s
    /\ UNCHANGED <<phase, observed, predicted, sealed, authority, ended, reported>>

Ask ==
    /\ phase = "idle" /\ phase' = "asking" /\ predicted' = observed
    /\ UNCHANGED <<observed, host, sealed, authority, ended, reported>>

\* A newly observed change needs another question. Bar proves input admission
\* before Submit. It does not assert that the whole fleet has the same view.
Submit ==
    /\ phase = "asking" /\ predicted = observed /\ phase' = "sent"
    /\ UNCHANGED <<observed, host, predicted, sealed, authority, ended, reported>>

Seal ==
    /\ phase = "sent" /\ phase' = "sealed" /\ authority' = host
    /\ sealed' = IF Weak = "trustPrediction" THEN predicted ELSE host
    /\ UNCHANGED <<observed, host, predicted, ended, reported>>

Exit(member) ==
    /\ phase = "sealed" /\ member \in sealed /\ ended' = ended \cup {member}
    /\ UNCHANGED <<phase, observed, host, predicted, sealed, authority, reported>>

Receipt ==
    /\ phase = "sealed" /\ ended = sealed /\ phase' = "reported"
    /\ reported' = IF Weak = "quietChange" THEN <<{}, {}>>
                   ELSE <<sealed \ predicted, predicted \ sealed>>
    /\ UNCHANGED <<observed, host, predicted, sealed, authority, ended>>

Next == (\E s \in Scopes: Observe(s) \/ ChangeHost(s)) \/ Ask \/ Submit \/ Seal
        \/ (\E member \in sealed: Exit(member)) \/ Receipt
Spec == Init /\ [][Next]_vars
SealOwnsMembership == sealed = authority
OnlySealedEnds == ended \subseteq sealed
DifferenceReported == phase = "reported" => reported = <<sealed \ predicted, predicted \ sealed>>
\* Expected to fail: after consent, a new participant can be sealed.
PredictionIsAContract == phase = "reported" => sealed = predicted
=============================================================================
