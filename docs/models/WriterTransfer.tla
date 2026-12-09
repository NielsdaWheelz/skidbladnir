-------------------------- MODULE WriterTransfer --------------------------
EXTENDS Naturals
CONSTANT Fault

(* One logical slot, one old admitted writer, one successor operation, and one
   sibling public alias for the same provider/account/native thread. The old
   operation's receipt remains available after the instance ends. *)
VARIABLES row, observation, closed, processAlive, oldLock, proof, owner,
          sibling, external, phase, sends, history, retiredWrong, admittedWrong
v == <<row,observation,closed,processAlive,oldLock,proof,owner,sibling,
       external,phase,sends,history,retiredWrong,admittedWrong>>
Old == "original"
New == "successor"
NoProof == [row |-> 0, obs |-> 0, owner |-> "none", exact |-> FALSE]

Init == /\ row=1 /\ observation=1 /\ closed=FALSE /\ processAlive=TRUE /\ oldLock=TRUE
        /\ proof=NoProof /\ owner=Old /\ sibling=FALSE /\ external=FALSE /\ phase="idle"
        /\ sends=0 /\ history="opened-original" /\ retiredWrong=FALSE /\ admittedWrong=FALSE

Exit == /\ processAlive /\ processAlive'=FALSE
        /\ UNCHANGED <<row,observation,closed,oldLock,proof,owner,sibling,external,phase,sends,history,retiredWrong,admittedWrong>>
Unlock == /\ oldLock /\ oldLock'=FALSE
          /\ UNCHANGED <<row,observation,closed,processAlive,proof,owner,sibling,external,phase,sends,history,retiredWrong,admittedWrong>>

Sample == /\ phase="idle" /\ owner=Old /\ ~closed
          /\ ((~processAlive /\ ~oldLock) \/ Fault="absence")
          /\ proof'=[row |-> row, obs |-> observation, owner |-> owner, exact |-> ~processAlive /\ ~oldLock]
          /\ UNCHANGED <<row,observation,closed,processAlive,oldLock,owner,sibling,external,phase,sends,history,retiredWrong,admittedWrong>>

(* Both revisions advance on a newly observed focus/epoch; placement or a
   close can change the stable slot revision without changing the observation. *)
Edit(obs) == /\ ~closed /\ phase="idle" /\ row<3
             /\ row'=row+1 /\ observation'=IF obs THEN observation+1 ELSE observation
             /\ UNCHANGED <<closed,processAlive,oldLock,proof,owner,sibling,external,phase,sends,history,retiredWrong,admittedWrong>>

(* A different admitted instance takes the same canonical thread in an
   independent transaction. Its own writer birth is distinct from Old. *)
Replace == /\ ~processAlive /\ ~oldLock /\ owner=Old /\ phase="idle"
           /\ owner'="replacement"
           /\ UNCHANGED <<row,observation,closed,processAlive,oldLock,proof,sibling,external,phase,sends,history,retiredWrong,admittedWrong>>

Close == /\ ~closed /\ closed'=TRUE /\ row'=row+1
         /\ UNCHANGED <<observation,processAlive,oldLock,proof,owner,sibling,external,phase,sends,history,retiredWrong,admittedWrong>>

(* A provider outside this registry may acquire its lock after the old process
   exits. The old process exit proof remains true. *)
AcquireExternal == /\ ~external /\ ~processAlive /\ ~oldLock /\ sends=0 /\ external'=TRUE
                   /\ UNCHANGED <<row,observation,closed,processAlive,oldLock,proof,owner,sibling,phase,sends,history,retiredWrong,admittedWrong>>

MayTransfer == /\ proof#NoProof /\ ~closed /\ phase="idle"
               /\ (proof.row=row \/ Fault \in {"ignoreRow","rebase"})
               /\ (proof.obs=observation \/ Fault \in {"ignoreObs","rebase"})
               /\ (Fault#"rebase" \/ proof.row=row \/ proof.obs#observation)
               /\ (proof.owner=owner \/ (Fault="scopeOnly" /\ owner="replacement"))
ValidTransfer == proof.exact /\ proof.row=row /\ proof.obs=observation /\ owner=Old

Transfer == /\ MayTransfer
            /\ phase'="reserved" /\ owner'=New /\ row'=row+1 /\ observation'=observation+1
            /\ retiredWrong' = (retiredWrong \/ ~ValidTransfer)
            /\ history'=IF Fault="rewrite" THEN "ended-original" ELSE history
            /\ UNCHANGED <<closed,processAlive,oldLock,proof,sibling,external,sends,admittedWrong>>

ReleaseAlone == /\ Fault="split" /\ MayTransfer /\ owner'="none"
                /\ UNCHANGED <<row,observation,closed,processAlive,oldLock,proof,sibling,external,phase,sends,history,retiredWrong,admittedWrong>>
SiblingClaim == /\ ~sibling /\ (owner="none" \/ Fault="publicOnly")
                /\ sibling'=TRUE
                /\ UNCHANGED <<row,observation,closed,processAlive,oldLock,proof,owner,external,phase,sends,history,retiredWrong,admittedWrong>>

(* Final effect admission precedes the OS/provider effect. A close already
   committed at admission fences it. A later close must account for in-flight work. *)
Probe == /\ Fault="probeOnly" /\ phase="reserved" /\ ~external
         /\ phase'="checked"
         /\ UNCHANGED <<row,observation,closed,processAlive,oldLock,proof,owner,sibling,external,sends,history,retiredWrong,admittedWrong>>
Admit == /\ ((phase="reserved" /\ Fault#"probeOnly") \/ (phase="checked" /\ Fault="probeOnly"))
         /\ owner=New
         /\ (~closed \/ Fault="skipClose") /\ (~external \/ Fault \in {"trustLoss","probeOnly"})
         /\ phase'="sent" /\ sends'=1 /\ admittedWrong'=(closed \/ external)
         /\ UNCHANGED <<row,observation,closed,processAlive,oldLock,proof,owner,sibling,external,history,retiredWrong>>
LoseReply == /\ phase="sent" /\ phase'="unknown"
             /\ UNCHANGED <<row,observation,closed,processAlive,oldLock,proof,owner,sibling,external,sends,history,retiredWrong,admittedWrong>>
RetryUnknown == /\ Fault="retry" /\ phase="unknown" /\ sends=1 /\ sends'=2
                /\ UNCHANGED <<row,observation,closed,processAlive,oldLock,proof,owner,sibling,external,phase,history,retiredWrong,admittedWrong>>

Next == Exit \/ Unlock \/ Sample \/ Edit(TRUE) \/ Edit(FALSE) \/ Replace \/ Close \/ AcquireExternal \/ Transfer \/ ReleaseAlone \/ SiblingClaim \/ Probe \/ Admit \/ LoseReply \/ RetryUnknown
Spec == Init /\ [][Next]_v
ExactRetirement == ~retiredWrong
ContinuousClaim == owner#"none"
SiblingCannotSteal == ~sibling
ExclusiveClaim == ~sibling \/ owner="none"
ExactAdmission == ~admittedWrong
UnknownHasCustody == phase#"unknown" \/ (owner=New /\ sends=1)
ReceiptImmutable == history="opened-original"
=============================================================================
