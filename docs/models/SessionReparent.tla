--------------------------- MODULE SessionReparent ---------------------------
EXTENDS Naturals
CONSTANT EarlyRelease
VARIABLES edge, incoming, grant, decision, part, cut, epoch, serial, closed
vars == <<edge,incoming,grant,decision,part,cut,epoch,serial,closed>>
Nodes == 1..3
Owners(g) == {g.child,g.old,g.new} \ {0}
Locked == {i \in Nodes : part[i] \in {"prepared","applied"}}
Init == /\ edge={} /\ incoming=[i \in Nodes |-> 0]
        /\ grant=[child |-> 0,old |-> 0,new |-> 0,epoch |-> 0] /\ decision="idle"
        /\ part=[i \in Nodes |-> "idle"] /\ cut=FALSE /\ epoch=1 /\ serial=0 /\ closed={}
WouldCycle(c,p) == p=c \/ (p#0 /\ incoming[p]=c) \/
                        (p#0 /\ incoming[p]#0 /\ incoming[incoming[p]]=c)
Acquire(c,p) ==
  /\ decision="idle" /\ serial<2 /\ p#incoming[c] /\ ~WouldCycle(c,p) /\ ~cut
  /\ grant'=[child |-> c, old |-> incoming[c], new |-> p, epoch |-> epoch]
  /\ serial'=serial+1 /\ decision'="preparing" /\ part'=[i \in Nodes |-> "idle"]
  /\ UNCHANGED <<edge,incoming,cut,epoch,closed>>
Prepare(i) ==
  /\ decision="preparing" /\ i \in Owners(grant) /\ i \notin closed /\ part[i]="idle"
  /\ part'=[part EXCEPT ![i]="prepared"]
  /\ UNCHANGED <<edge,incoming,grant,decision,cut,epoch,serial,closed>>
Commit ==
  /\ decision="preparing" /\ \A i \in Owners(grant): part[i]="prepared"
  /\ decision'="committing" /\ UNCHANGED <<edge,incoming,grant,part,cut,epoch,serial,closed>>
Apply(i) ==
  /\ decision="committing" /\ part[i]="prepared"
  /\ incoming'=IF i=grant.child THEN [incoming EXCEPT ![i]=grant.new] ELSE incoming
  /\ edge'=IF i=grant.old THEN edge \ {<<i,grant.child>>}
           ELSE IF i=grant.new THEN edge \cup {<<i,grant.child>>} ELSE edge
  /\ part'=[part EXCEPT ![i]="applied"] /\ UNCHANGED <<grant,decision,cut,epoch,serial,closed>>
ReleaseDecision ==
  /\ decision="committing" /\ \A i \in Owners(grant): part[i]="applied"
  /\ decision'="releasing" /\ UNCHANGED <<edge,incoming,grant,part,cut,epoch,serial,closed>>
Release(i) ==
  /\ (decision="releasing" \/ (EarlyRelease /\ decision="committing")) /\ part[i]="applied"
  /\ part'=[part EXCEPT ![i]="released"] /\ UNCHANGED <<edge,incoming,grant,decision,cut,epoch,serial,closed>>
Abort == /\ decision="preparing" /\ decision'="aborting" /\ UNCHANGED <<edge,incoming,grant,part,cut,epoch,serial,closed>>
AbortMember(i) ==
  /\ decision="aborting" /\ i \in Owners(grant)
  /\ part'=[part EXCEPT ![i]="aborted"] /\ UNCHANGED <<edge,incoming,grant,decision,cut,epoch,serial,closed>>
Finish ==
  /\ decision \in {"aborting","releasing"} /\ \A i \in Owners(grant): part[i] \in {"released","aborted"}
  /\ decision'="idle" /\ UNCHANGED <<edge,incoming,grant,part,cut,epoch,serial,closed>>
CloseFence(i) == /\ i \notin Locked /\ closed'=IF i \in closed THEN closed \ {i} ELSE closed \cup {i}
                 /\ UNCHANGED <<edge,incoming,grant,decision,part,cut,epoch,serial>>
Partition == /\ cut'=~cut /\ UNCHANGED <<edge,incoming,grant,decision,part,epoch,serial,closed>>
Restore == /\ epoch=1 /\ epoch'=2 /\ UNCHANGED <<edge,incoming,grant,decision,part,cut,serial,closed>>
Delivery == /\ ~cut /\ epoch=grant.epoch
            /\ (Commit \/ ReleaseDecision \/ Abort \/ Finish \/
                  (\E i \in Nodes:Prepare(i) \/ Apply(i) \/ Release(i) \/ AbortMember(i)))
Next == (\E c \in Nodes,p \in Nodes \cup {0}:Acquire(c,p)) \/ Delivery \/
        (\E i \in Nodes:CloseFence(i)) \/ Partition \/ Restore
Spec == Init /\ [][Next]_vars
NoCloseOverlap == closed \cap Locked = {}
VisibleAgreement == \A c,p \in Nodes: (c \notin Locked \/ p \notin Locked) =>
                    (incoming[c]=p <=> <<p,c>> \in edge)
Acyclic == \A c \in Nodes: ~WouldCycle(c,incoming[c])
=============================================================================
