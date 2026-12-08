------------------------ MODULE SessionTerminalEpoch ------------------------
EXTENDS Naturals
CONSTANTS GuardEffects, CompareRotation

\* SQLite may have forgotten both predecessor operations. Their old tmux
\* commands can survive in either server. Each step is a separate delivery,
\* so restore can interrupt even an input command after paste, before Enter.
Owners == {"workspace", "raw"}
Jobs == {"close", "input"}
Steps == [j \in Jobs |-> IF j = "close" THEN <<"raw", "workspace">>
                            ELSE <<"raw", "raw", "raw">>]
VARIABLES epoch, acknowledged, stage, oldRotation, published, lateEffect
vars == <<epoch, acknowledged, stage, oldRotation, published, lateEffect>>

Init == /\ epoch = [o \in Owners |-> 1]
        /\ acknowledged = {} /\ stage = [j \in Jobs |-> 1]
        /\ oldRotation = Owners /\ published = FALSE /\ lateEffect = FALSE

\* A previous rotation read epoch 0 and requested 1. A delayed duplicate
\* can still arrive after epoch 2 has been acknowledged.
DeliverOldRotation(o) ==
    /\ o \in oldRotation /\ oldRotation' = oldRotation \ {o}
    /\ epoch' = IF CompareRotation /\ epoch[o] # 0 THEN epoch
                ELSE [epoch EXCEPT ![o] = 1]
    /\ UNCHANGED <<acknowledged, stage, published, lateEffect>>

Fence(o) ==
    /\ o \notin acknowledged /\ epoch[o] = 1
    /\ epoch' = [epoch EXCEPT ![o] = 2]
    /\ acknowledged' = acknowledged \cup {o}
    /\ UNCHANGED <<stage, oldRotation, published, lateEffect>>

Deliver(j) ==
    /\ stage[j] \in DOMAIN Steps[j]
    /\ LET o == Steps[j][stage[j]] IN
       IF GuardEffects /\ epoch[o] # 1
       THEN /\ stage' = [stage EXCEPT ![j] = 4] /\ UNCHANGED lateEffect
       ELSE /\ stage' = [stage EXCEPT ![j] = @ + 1]
            /\ lateEffect' = (lateEffect \/ (o \in acknowledged))
    /\ UNCHANGED <<epoch, acknowledged, oldRotation, published>>

Publish == /\ ~published /\ acknowledged = Owners /\ published' = TRUE
           /\ UNCHANGED <<epoch, acknowledged, stage, oldRotation, lateEffect>>

Next == Publish \/ (\E o \in Owners : Fence(o) \/ DeliverOldRotation(o))
                \/ (\E j \in Jobs : Deliver(j))
Spec == Init /\ [][Next]_vars
NoLateEffect == ~lateEffect
PublishedOwners == published => \A o \in Owners : epoch[o] = 2
=============================================================================
