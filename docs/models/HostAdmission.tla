------------------------------ MODULE HostAdmission ------------------------------
CONSTANT Weak
VARIABLES host, known, row, stale, pending, applied
vars == <<host, known, row, stale, pending, applied>>
Empty == <<0, 0>>
NoEffect == <<Empty, Empty>>

\* Each pair is a store authority and an exact target binding. A list error
\* leaves both unchanged. A host can replace the target before its next list.
Init == /\ host = <<1, 1>> /\ known = host[1] /\ row = host /\ stale = FALSE
        /\ pending = Empty /\ applied = NoEffect
ListFailure == /\ row # Empty /\ stale' = TRUE
               /\ UNCHANGED <<host, known, row, pending, applied>>
Rebind == /\ host[2] = 1 /\ host' = <<host[1], 2>>
          /\ UNCHANGED <<known, row, stale, pending, applied>>
Replace == /\ host[1] = 1 /\ host' = <<2, 1>>
           /\ UNCHANGED <<known, row, stale, pending, applied>>
Retire == /\ known # host[1] /\ known' = host[1] /\ row' = Empty /\ stale' = FALSE
          /\ UNCHANGED <<host, pending, applied>>
Refresh == /\ known = host[1] /\ row' = host /\ stale' = FALSE
           /\ UNCHANGED <<host, known, pending, applied>>

\* Only retained-row visits are modeled. Those visits always carry both pins.
Ask == /\ pending = Empty /\ row # Empty /\ stale /\ Weak # "requireFreshList"
       /\ pending' = row /\ applied' = NoEffect /\ UNCHANGED <<host, known, row, stale>>
Bound == /\ (pending[1] = host[1] \/ Weak = "checkBindingOnly")
         /\ (pending[2] = host[2] \/ Weak = "checkAuthorityOnly")
Admit == /\ pending # Empty /\ Bound
         /\ applied' = <<pending, host>> /\ pending' = Empty /\ UNCHANGED <<host, known, row, stale>>
Refuse == /\ pending # Empty /\ ~Bound
          /\ pending' = Empty /\ UNCHANGED <<host, known, row, stale, applied>>

Next == ListFailure \/ Rebind \/ Replace \/ Retire \/ Refresh \/ Ask \/ Admit \/ Refuse
Spec == Init /\ [][Next]_vars
LocalOffer == (stale /\ row # Empty /\ pending = Empty) => ENABLED Ask
EffectMatches == applied[1] = applied[2]
Scoped == row = Empty \/ row[1] = known
==================================================================================
