-------------------------- MODULE SessionRestorePeer --------------------------
EXTENDS Naturals, FiniteSets
CONSTANT GuardEpoch
VARIABLES epoch, phase, holds, releases, fenced, staleEffect
vars == <<epoch,phase,holds,releases,fenced,staleEffect>>
Init == /\ epoch=0 /\ phase="released" /\ holds={} /\ releases={}
        /\ fenced=FALSE /\ staleEffect=FALSE
\* The offline owner may lose any reply. An attempt always selects exactly one
\* ordinal. A release can reach the participant before its hold.
Issue(n) == /\ n\in 1..2 /\ n\notin holds
            /\ holds'=holds\cup{n} /\ UNCHANGED <<epoch,phase,releases,fenced,staleEffect>>
Abort(n) == /\ n\in holds /\ releases'=releases\cup{n}
            /\ UNCHANGED <<epoch,phase,holds,fenced,staleEffect>>
Hold(n) == /\ n\in holds /\ n<=epoch+1
           /\ (~GuardEpoch \/ n>epoch \/ (n=epoch /\ phase="held"))
           /\ epoch'=n /\ phase'="held" /\ fenced'=TRUE
           /\ UNCHANGED <<holds,releases,staleEffect>>
Release(n) == /\ n\in releases /\ n<=epoch+1 /\ (~GuardEpoch \/ n>=epoch)
              /\ epoch'=n /\ phase'="released" /\ fenced'=TRUE
              /\ UNCHANGED <<holds,releases,staleEffect>>
OldSender == /\ phase="released" /\ (~GuardEpoch \/ ~fenced)
             /\ staleEffect'=staleEffect \/ fenced
             /\ UNCHANGED <<epoch,phase,holds,releases,fenced>>
Next == (\E n\in 1..2: Issue(n) \/ Abort(n) \/ Hold(n) \/ Release(n)) \/ OldSender
Spec == Init /\ [][Next]_vars
NoStaleEffect == ~staleEffect
NoReactivatedTombstone == [][(epoch>0 /\ phase="released" /\ epoch'=epoch) => phase'="released"]_vars
=============================================================================
