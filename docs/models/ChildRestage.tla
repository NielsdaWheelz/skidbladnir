----------------------------- MODULE ChildRestage ------------------------------
CONSTANT Weak
VARIABLES phase, changes, keyed, checked, fenced, joined
vars == <<phase, changes, keyed, checked, fenced, joined>>

\* This begins with the original durable home turn and a missing spool.
\* A change can arrive between any two reads, including across a paint.
HostChanges == {"rotate", "birth", "input"}
Changes == HostChanges \cup {"home", "cache"}

Init == /\ phase = "inspect" /\ changes = {}
        /\ keyed = FALSE /\ checked = FALSE /\ fenced = FALSE /\ joined = FALSE

Change(c) == /\ c \in Changes \ changes
             /\ changes' = changes \cup {c}
             /\ UNCHANGED <<phase, keyed, checked, fenced, joined>>

Offer == /\ phase = "inspect"
         /\ changes \cap {"home", "rotate", "birth"} = {}
         /\ phase' = "offered" /\ keyed' = TRUE
         /\ UNCHANGED <<changes, checked, fenced, joined>>

Observe == /\ phase = "inspect" /\ Weak = "observe"
           /\ phase' = "offered"
           /\ UNCHANGED <<changes, keyed, checked, fenced, joined>>

Paint == /\ phase = "offered" /\ phase' = "shown"
         /\ UNCHANGED <<changes, keyed, checked, fenced, joined>>

Confirm == /\ (phase = "shown" \/ (phase = "offered" /\ Weak = "paint"))
           /\ (changes = {} \/ Weak = "snapshot")
           /\ phase' = "verified" /\ checked' = (phase = "shown" /\ changes = {})
           /\ UNCHANGED <<changes, keyed, fenced, joined>>

Stage == /\ phase = "verified"
         /\ (changes \cap HostChanges = {} \/ Weak = "host")
         /\ phase' = "staged" /\ fenced' = (changes \cap HostChanges = {})
         /\ UNCHANGED <<changes, keyed, checked, joined>>

Continue == /\ phase = "staged"
            /\ (changes \cap (HostChanges \cup {"home"}) = {} \/ Weak = "home")
            /\ phase' = "continued"
            /\ joined' = (changes \cap (HostChanges \cup {"home"}) = {})
            /\ UNCHANGED <<changes, keyed, checked, fenced>>

Next == Offer \/ Observe \/ Paint \/ Confirm \/ Stage \/ Continue \/ (\E c \in Changes : Change(c))
Spec == Init /\ [][Next]_vars

Types == /\ phase \in {"inspect", "offered", "shown", "verified", "staged", "continued"}
         /\ changes \in SUBSET Changes
         /\ \A fact \in {keyed, checked, fenced, joined} : fact \in BOOLEAN
ExactOffer == phase # "inspect" => keyed
FreshConsent == phase \in {"verified", "staged", "continued"} => checked
BeforeClaim == phase \in {"staged", "continued"} => fenced
OriginalTurn == phase = "continued" => joined
CanNeverContinue == phase # "continued"
=============================================================================
