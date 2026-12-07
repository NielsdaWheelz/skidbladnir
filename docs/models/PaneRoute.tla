------------------------------- MODULE PaneRoute -------------------------------
EXTENDS Naturals, Sequences
CONSTANTS None, RequireRetirement

\* Decoder/UI boundary, independently scheduled. Each burst is one physical
\* read. Visit 1 exercises prefix, traversal, same-binding Enter and cold
\* Enter. An explicitly opened replacement gets its own separately read burst.
Burst(v) == IF v = 1 THEN <<"a","prefix","tab","backtab","enter-work","b","prefix","tab","enter-cold","c">>
                      ELSE <<"x","prefix","escape","y">>
VARIABLES visit, pos, gate, ui, req, reply, retired, byte, accepted, wire, ignored, held, releases, settled
vars == <<visit, pos, gate, ui, req, reply, retired, byte, accepted, wire, ignored, held, releases, settled>>
Data == <<visit,pos,Burst(visit)[pos]>>
Gesture(k, n) == [id |-> <<visit,n>>, key |-> k]
GateFor(k) == CASE k \in {"escape","enter-work"} -> "guest" [] k = "enter-cold" -> "cold" [] OTHER -> "nav"
UIFor(k) == CASE k \in {"escape","enter-work"} -> "work" [] k = "enter-cold" -> "opening" [] OTHER -> "nav"

Init ==
    /\ visit = 1 /\ pos = 1 /\ gate = "guest" /\ ui = "work"
    /\ req = None /\ reply = None /\ retired = None /\ byte = None
    /\ accepted = <<>> /\ wire = <<>> /\ ignored = {}
    /\ held = FALSE /\ releases = 0 /\ settled = FALSE

ReadByte ==
    /\ gate = "guest" /\ pos <= Len(Burst(visit))
    /\ Burst(visit)[pos] # "prefix" /\ byte = None
    /\ byte' = Data /\ accepted' = Append(accepted, Data) /\ pos' = pos+1
    /\ UNCHANGED <<visit,gate,ui,req,reply,retired,wire,ignored,held,releases,settled>>
Prefix ==
    /\ gate = "guest" /\ pos <= Len(Burst(visit)) /\ Burst(visit)[pos] = "prefix"
    /\ gate' = "drain" /\ pos' = pos+1
    /\ UNCHANGED <<visit,ui,req,reply,retired,byte,accepted,wire,ignored,held,releases,settled>>
Write ==
    /\ byte # None /\ gate \in {"guest","drain"}
    /\ wire' = Append(wire, <<visit,byte[2],byte[3]>>) /\ byte' = None
    /\ held' = (held \/ (visit = 1 /\ byte[3] = "a"))
    /\ UNCHANGED <<visit,pos,gate,ui,req,reply,retired,accepted,ignored,releases,settled>>

\* Only after the already accepted byte is written can Begin yield the route.
SendBegin ==
    /\ gate = "drain" /\ byte = None /\ req = None
    /\ req' = Gesture("prefix",pos-1) /\ gate' = "wait"
    /\ UNCHANGED <<visit,pos,ui,reply,retired,byte,accepted,wire,ignored,held,releases,settled>>
SendKey ==
    /\ gate = "nav" /\ pos <= Len(Burst(visit)) /\ req = None
    /\ req' = Gesture(Burst(visit)[pos],pos) /\ pos' = pos+1 /\ gate' = "wait"
    /\ UNCHANGED <<visit,ui,reply,retired,byte,accepted,wire,ignored,held,releases,settled>>
Decide ==
    /\ gate = "wait" /\ req # None /\ reply = None
    /\ ui' = UIFor(req.key) /\ reply' = [id |-> req.id, grant |-> GateFor(req.key)]
    /\ UNCHANGED <<visit,pos,gate,req,retired,byte,accepted,wire,ignored,held,releases,settled>>

\* The same receiver processes current and late replies; test the entire
\* (visit, gesture) id immediately before admitting the suffix of the burst.
Receive(r, old) ==
    /\ r # None
    /\ LET current == req # None /\ gate = "wait" /\ req.id = r.id
       IN /\ gate' = IF current THEN r.grant ELSE gate
          /\ req' = IF current THEN None ELSE req
    /\ reply' = IF old THEN reply ELSE None
    /\ retired' = IF old THEN None ELSE retired
    /\ UNCHANGED <<visit,pos,ui,byte,accepted,wire,ignored,held,releases,settled>>
ReceiveCurrent == Receive(reply, FALSE)
ReceiveRetired == Receive(retired, TRUE)

\* A canceled gesture may leave a late reply from this very same visit.
Cancel ==
    /\ gate = "wait" /\ reply # None /\ retired = None
    /\ gate' = "nav" /\ ui' = "nav" /\ retired' = reply
    /\ req' = None /\ reply' = None
    /\ UNCHANGED <<visit,pos,byte,accepted,wire,ignored,held,releases,settled>>

\* A canceled visit may have issued an acknowledgement which has not reached
\* its decoder. The old route's unread tail cannot become fresh guest input.
Revoke ==
    /\ visit = 1 /\ gate = "wait" /\ reply # None /\ retired = None
    /\ gate' = "closed" /\ ui' = "closed" /\ retired' = reply
    /\ reply' = None /\ req' = None /\ pos' = Len(Burst(visit))+1
    /\ held' = FALSE
    /\ UNCHANGED <<visit,byte,accepted,wire,ignored,releases,settled>>
DiscardColdKey ==
    /\ gate = "cold" /\ pos <= Len(Burst(visit))
    /\ ignored' = ignored \cup {Data} /\ pos' = pos+1
    /\ UNCHANGED <<visit,gate,ui,req,reply,retired,byte,accepted,wire,held,releases,settled>>

\* A reported release keeps the original binding. Retirement can synthesize
\* the same release while it remains held. A later physical release is inert.
Release ==
    /\ visit = 1 /\ held /\ gate \in {"guest","drain","wait","nav","cold"}
    /\ held' = FALSE /\ releases' = releases + 1
    /\ UNCHANGED <<visit,pos,gate,ui,req,reply,retired,byte,accepted,wire,ignored,settled>>
SettleOld ==
    /\ gate = "cold" /\ pos > Len(Burst(visit)) /\ ~held /\ ~settled
    /\ settled' = TRUE
    /\ UNCHANGED <<visit,pos,gate,ui,req,reply,retired,byte,accepted,wire,ignored,held,releases>>

Ready ==
    /\ gate = "cold" /\ (settled \/ ~RequireRetirement) /\ ui = "opening" /\ ui' = "ready"
    /\ UNCHANGED <<visit,pos,gate,req,reply,retired,byte,accepted,wire,ignored,held,releases,settled>>
NewVisit ==
    /\ visit = 1 /\ pos > Len(Burst(visit))
    /\ (gate = "closed" \/ (gate = "cold" /\ ui = "ready"))
    /\ visit' = 2 /\ pos' = 1 /\ gate' = "guest" /\ ui' = "work"
    /\ UNCHANGED <<req,reply,retired,byte,accepted,wire,ignored,held,releases,settled>>

Next ==
    ReadByte \/ Prefix \/ Write \/ SendBegin \/ SendKey \/ Decide
    \/ ReceiveCurrent \/ ReceiveRetired \/ Cancel \/ Revoke \/ DiscardColdKey
    \/ Release \/ SettleOld \/ Ready \/ NewVisit
\* A delivered request's decision and its reply eventually get a turn.
\* Readiness of a remote target and scheduling of further input are optional.
Spec == Init /\ [][Next]_vars /\ WF_vars(Decide) /\ WF_vars(ReceiveCurrent)

Conservation == accepted = (IF byte = None THEN wire ELSE Append(wire,byte))
WireOwners == \A i \in 1..Len(wire) :
    wire[i][3] \in (IF wire[i][1] = 1 THEN {"a","b"} ELSE {"x","y"})
Boundary ==
    /\ (gate = "wait") = (req # None)
    /\ reply # None => req # None /\ reply.id = req.id
    /\ byte # None => gate \in {"guest","drain"} /\ ui = "work" /\ byte[1] = visit
    /\ gate = "guest" => ui = "work"
    /\ gate = "nav" => ui = "nav"
    /\ gate = "cold" => ui \in {"opening","ready"}
RangeOfWire == {wire[i] : i \in 1..Len(wire)}
OrderedTail ==
    /\ \A i,j \in 1..Len(wire) : i < j =>
            wire[i][1] < wire[j][1] \/ (wire[i][1] = wire[j][1] /\ wire[i][2] < wire[j][2])
    /\ (<<1,6,"b">> \in RangeOfWire => <<1,1,"a">> \in RangeOfWire)
    /\ (<<2,4,"y">> \in RangeOfWire => <<2,1,"x">> \in RangeOfWire)
OnlyCurrentReply == [][(gate = "wait" /\ gate' \in {"guest","nav","cold"} =>
                         \/ (reply # None /\ reply.id = req.id /\ gate' = reply.grant)
                         \/ (retired = None /\ retired' = reply /\ reply # None /\
                               gate' = "nav" /\ ui' = "nav"))]_vars
LateInert == [][(retired # None /\ retired' = None =>
                 UNCHANGED <<visit,pos,gate,ui,req,reply,byte,accepted,wire,ignored,held,releases,settled>>)]_vars
ColdFence == [][(gate = "cold" /\ visit # visit' =>
                  ui = "ready" /\ settled /\ <<1,10,"c">> \in ignored)]_vars
ReleaseBeforeRetire ==
    /\ releases \in 0..1
    /\ held => releases = 0 /\ visit = 1
    /\ settled => ~held /\ releases = 1
Settles == (req # None) ~> (req = None)
=============================================================================
