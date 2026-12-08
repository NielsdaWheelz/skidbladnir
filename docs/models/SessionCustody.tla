--------------------------- MODULE SessionCustody ---------------------------
EXTENDS Naturals, FiniteSets
CONSTANT Weak
I == {1, 2}  \* two fresh operations alias one native thread; exact resume keeps its saved binding
VARIABLES phase, grant, dir, local, provider, busy, disposed, badGrant, pane, selected, queued, hit
all == <<phase,grant,dir,local,provider,busy,disposed,badGrant,pane,selected,queued,hit>>
life == <<phase,grant,dir,local,provider,busy,disposed,badGrant>>
terminal == <<pane,selected,queued,hit>>
Held == {i \in I : phase[i] \in {"claimed","armed","open","closing","ending"}}
Init == /\ phase = [i \in I |-> "new"] /\ grant = [i \in I |-> 0] /\ dir = 1
        /\ local = {} /\ provider = {} /\ busy = {} /\ badGrant = FALSE
        /\ disposed = [i \in I |-> "none"]
        /\ pane = 1 /\ selected = 0 /\ queued = FALSE /\ hit = 0
Claim(i) == /\ phase[i] = "new" /\ (Weak = "aliases" \/ Held = {})
            /\ phase' = [phase EXCEPT ![i] = "claimed"]
            /\ UNCHANGED <<grant,dir,local,provider,busy,disposed,badGrant,terminal>>
Approve(i) == /\ phase[i] = "claimed" /\ grant' = [grant EXCEPT ![i] = dir]
              /\ UNCHANGED <<phase,dir,local,provider,busy,disposed,badGrant,terminal>>
Expire(i) == /\ grant[i] # 0 /\ grant' = [grant EXCEPT ![i] = 0]
             /\ UNCHANGED <<phase,dir,local,provider,busy,disposed,badGrant,terminal>>
RebindDir == /\ dir = 1 /\ dir' = 2
             /\ UNCHANGED <<phase,grant,local,provider,busy,disposed,badGrant,terminal>>
Arm(i) == /\ phase[i] = "claimed" /\ grant[i] = dir
          /\ phase' = [phase EXCEPT ![i] = "armed"]
          /\ UNCHANGED <<grant,dir,local,provider,busy,disposed,badGrant,terminal>>
Start(i) == /\ phase[i] = "armed"
            /\ \E j \in I : grant[j] # 0 /\ (j = i \/ Weak = "borrow")
                 /\ (grant[j] = dir \/ Weak = "path")
            /\ phase' = [phase EXCEPT ![i] = "open"]
            /\ badGrant' = (badGrant \/ grant[i] # dir)
            /\ disposed' = [disposed EXCEPT ![i] = "none"]
            /\ local' = local \cup {i} /\ provider' = provider \cup {i}
            /\ UNCHANGED <<grant,dir,busy,terminal>>
Work(i) == /\ phase[i] = "open" /\ busy' = IF i \in busy THEN busy \ {i} ELSE busy \cup {i}
           /\ UNCHANGED <<phase,grant,dir,local,provider,disposed,badGrant,terminal>>
Drain(i) == /\ phase[i] = "open" /\ i \notin busy
            /\ phase' = [phase EXCEPT ![i] = "closing"]
            /\ UNCHANGED <<grant,dir,local,provider,busy,disposed,badGrant,terminal>>
(* Explicit close fences before loss. Pending work keeps its original
   identity. A definite refusal with no effect reopens the same writer. *)
End(i) == /\ phase[i] = "open"
          /\ phase' = [phase EXCEPT ![i] = "ending"]
          /\ UNCHANGED <<grant,dir,local,provider,busy,disposed,badGrant,terminal>>
Dispose(i) == /\ phase[i] = "ending" /\ i \in busy
              /\ busy' = busy \ {i}
              /\ \E outcome \in {"cancelled", "unknown"} : disposed' = [disposed EXCEPT ![i] = outcome]
              /\ UNCHANGED <<phase,grant,dir,local,provider,badGrant,terminal>>
RefuseEnd(i) == /\ phase[i] = "ending" /\ i \in local \cap provider
                /\ disposed[i] = "none"
                /\ phase' = [phase EXCEPT ![i] = "open"]
                /\ UNCHANGED <<grant,dir,local,provider,busy,disposed,badGrant,terminal>>
Witness(i) == /\ phase[i] \in {"closing", "ending"}
              /\ (i \notin busy \/ Weak = "forgetWork")
              /\ ((local' = local \ {i} /\ provider' = provider)
                  \/ (local' = local /\ provider' = provider \ {i}))
              /\ UNCHANGED <<phase,grant,dir,busy,disposed,badGrant,terminal>>
Close(i) == /\ phase[i] \in {"closing", "ending"}
            /\ (Weak = "idle" \/ i \notin (local \cup provider))
            /\ phase' = [phase EXCEPT ![i] = "closed"]
            /\ UNCHANGED <<grant,dir,local,provider,busy,disposed,badGrant,terminal>>
Resume(i) == /\ phase[i] = "closed" /\ Held = {} /\ grant[i] = dir
             /\ Weak # "reprompt"
             /\ phase' = [phase EXCEPT ![i] = "claimed"]
             /\ UNCHANGED <<grant,dir,local,provider,busy,disposed,badGrant,terminal>>
AskAgain(i) == /\ phase[i] = "closed" /\ Held = {} /\ grant[i] # dir
               /\ Weak # "denyRegrant"
               /\ phase' = [phase EXCEPT ![i] = "claimed"]
               /\ UNCHANGED <<grant,dir,local,provider,busy,disposed,badGrant,terminal>>
Choose == /\ selected = 0 /\ selected' = pane /\ UNCHANGED <<life,pane,queued,hit>>
Respawn == /\ pane = 1 /\ pane' = 2 /\ UNCHANGED <<life,selected,queued,hit>>
Enqueue == /\ selected = pane /\ queued' = TRUE /\ UNCHANGED <<life,pane,selected,hit>>
Input == /\ queued /\ hit = 0 /\ (Weak = "foreground" \/ pane = selected)
         /\ hit' = pane /\ UNCHANGED <<life,pane,selected,queued>>
Next == RebindDir \/ Choose \/ Enqueue \/ Respawn \/ Input \/
        (\E i \in I : Claim(i) \/ Approve(i) \/ Expire(i) \/ Arm(i) \/ Start(i) \/
                       Work(i) \/ Drain(i) \/ End(i) \/ Dispose(i) \/ RefuseEnd(i) \/ Witness(i) \/ Close(i) \/ Resume(i) \/ AskAgain(i))
Spec == Init /\ [][Next]_all
Exclusive == Cardinality(Held) <= 1
ScopedTrust == ~badGrant
Custody == (local \cup provider) \subseteq Held
PendingSurvives == \A i \in busy : phase[i] \in {"open", "ending"}
WorkBeforeEffect == \A i \in busy : i \in local \cap provider
ExactForeground == hit = 0 \/ hit = selected
CanClose == \A i \in I :
             phase[i] \in {"closing", "ending"} /\ i \notin (local \cup provider) => ENABLED Close(i)
CanEndExplicit == \A i \in I : phase[i] = "open" => ENABLED End(i)
CanResume == \A i \in I :
              phase[i] = "closed" /\ Held = {} /\ grant[i] = dir => ENABLED Resume(i)
CanAskAgain == \A i \in I :
                phase[i] = "closed" /\ Held = {} /\ grant[i] # dir => ENABLED AskAgain(i)
=============================================================================
