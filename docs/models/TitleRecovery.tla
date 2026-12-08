---------------------------- MODULE TitleRecovery ----------------------------
EXTENDS Integers, FiniteSets

CONSTANT Fault
Restorers == {"one","two"}
Threads == {1,2}             \* Same provider/account/worktree and rendered title.
NoTarget == 0
Shell == 3
VARIABLES kind, phase, focus, last, saved, revision, delayed,
          desired, plan, actors, oldExited, badClose, badExit
vars == <<kind,phase,focus,last,saved,revision,delayed,desired,plan,actors,
          oldExited,badClose,badExit>>

StartTarget == IF kind = "shell" THEN Shell ELSE 1
Init ==
  /\ kind \in {"native", "managed", "shell"}
  /\ phase = "live" /\ focus = StartTarget /\ last = StartTarget /\ saved = StartTarget
  /\ revision = 0 /\ delayed = FALSE /\ desired = TRUE
  /\ plan = [a \in Restorers |-> NoTarget] /\ actors = {"old"}
  /\ oldExited = FALSE /\ badClose = FALSE /\ badExit = FALSE

\* A native switch can be entirely invisible before loss. "last" is the
\* reference observation, never the provider's new unobserved focus.
Switch ==
  /\ phase = "live" /\ kind = "native" /\ focus = 1
  /\ focus' = 2 /\ UNCHANGED <<kind,phase,last,saved,revision,delayed,desired,plan,actors,oldExited,badClose,badExit>>

\* Bounded overlap: capture one old exact read (for thread 1) at revision 0.
BeginDelayedRead ==
  /\ phase = "live" /\ kind = "native" /\ focus = 1 /\ revision = 0 /\ ~delayed
  /\ delayed' = TRUE /\ UNCHANGED <<kind,phase,focus,last,saved,revision,desired,plan,actors,oldExited,badClose,badExit>>
FinishDelayedRead ==
  /\ phase = "live" /\ delayed
  /\ saved' = IF revision = 0 \/ Fault = "overwrite" THEN 1 ELSE saved
  /\ delayed' = FALSE /\ UNCHANGED <<kind,phase,focus,last,revision,desired,plan,actors,oldExited,badClose,badExit>>

\* Only authoritative results reach this transition. A transient failed read
\* with no positive contradictory evidence is a stuttering action.
Observe(t) ==
  /\ phase = "live" /\ kind = "native" /\ revision < 2
  /\ t \in {NoTarget,focus}
  /\ last' = t
  /\ saved' = IF t = NoTarget /\ Fault = "keep" THEN saved ELSE t
  /\ revision' = revision + 1
  /\ UNCHANGED <<kind,phase,focus,delayed,desired,plan,actors,oldExited,badClose,badExit>>

Lose ==
  /\ phase = "live" /\ phase' = "lost" /\ actors' \in {actors,{}}
  /\ UNCHANGED <<kind,focus,last,saved,revision,delayed,desired,plan,oldExited,badClose,badExit>>
Exit ==
  /\ phase = "lost" /\ "old" \in actors /\ actors' = actors \ {"old"}
  /\ UNCHANGED <<kind,phase,focus,last,saved,revision,delayed,desired,plan,oldExited,badClose,badExit>>
ProveExit ==
  /\ phase = "lost" /\ "old" \notin actors /\ ~oldExited /\ oldExited' = TRUE
  /\ UNCHANGED <<kind,phase,focus,last,saved,revision,delayed,desired,plan,actors,badClose,badExit>>
Close ==
  /\ desired /\ desired' = FALSE
  /\ UNCHANGED <<kind,phase,focus,last,saved,revision,delayed,plan,actors,oldExited,badClose,badExit>>

Plan(a,t) ==
  /\ phase = "lost" /\ desired /\ plan[a] = NoTarget
  /\ (saved = t \/ (saved = NoTarget /\ Fault = "guess" /\ t \in Threads))
  /\ plan' = [plan EXCEPT ![a] = t]
  /\ UNCHANGED <<kind,phase,focus,last,saved,revision,delayed,desired,actors,oldExited,badClose,badExit>>
Dispatch(a) ==
  /\ phase = "lost" /\ plan[a] # NoTarget /\ a \notin actors
  /\ (desired \/ Fault = "close")
  /\ (oldExited \/ Fault = "absence")
  /\ (actors = {} \/ Fault = "duplicate")
  /\ actors' = actors \cup {a}
  /\ badClose' = (badClose \/ ~desired) /\ badExit' = (badExit \/ ~oldExited)
  /\ UNCHANGED <<kind,phase,focus,last,saved,revision,delayed,desired,plan,oldExited>>

Choose == \E a \in Restorers, t \in Threads \cup {Shell} : Plan(a,t)
Act == \E a \in Restorers : Dispatch(a)
Next == Switch \/ BeginDelayedRead \/ FinishDelayedRead \/ (\E t \in Threads \cup {NoTarget}: Observe(t))
        \/ Lose \/ Exit \/ ProveExit \/ Close \/ Choose \/ Act
Spec == Init /\ [][Next]_vars /\ WF_vars(Choose) /\ WF_vars(Act)

Restored == actors \cap Restorers
LastIdentified == \A a \in Restored : last # NoTarget /\ plan[a] = last
OneWriter == Cardinality(actors) <= 1
CloseHonored == ~badClose
ExitProven == ~badExit
Ready == phase = "lost" /\ desired /\ last # NoTarget /\ oldExited /\ actors = {}
EventuallyRestored == Ready ~> (~desired \/ Restored # {})
ActualFocus == \A a \in Restored : plan[a] = focus  \* Rejected stronger contract.
=============================================================================
