---- MODULE VisitLaunch ----
EXTENDS Naturals, Sequences
CONSTANT Weak
VARIABLES seat, ui, ticket, guest, lease, serial, painted, focus, attach,
          key, directory, sampled, seed, confirmed, dispatched
vars == <<seat, ui, ticket, guest, lease, serial, painted, focus, attach,
          key, directory, sampled, seed, confirmed, dispatched>>

Root == <<1,1>>
Reuse == <<1,2>>
Other == <<2,1>>
Seats == {Root, Reuse, Other}
Empty == <<0,0>>
Kinds == {"press", "paste", "repeat"}
View(tag, origin, chosen, intent) ==
    [tag |-> tag, origin |-> origin, chosen |-> chosen, intent |-> intent]
Work == View("work", Empty, Empty, "none")
NextVisit == <<3, Len(confirmed)>>
Same(a, b) == a = b \/ (Weak = "origin" /\ a[1] = b[1])

Init ==
    /\ seat = Root /\ ui = Work /\ ticket = 0 /\ guest = seat
    /\ lease = 0 /\ serial = 0 /\ painted = 0 /\ focus = TRUE /\ attach = FALSE
    /\ key = <<>> /\ directory = "old" /\ sampled = <<>> /\ seed = <<>>
    /\ confirmed = <<>> /\ dispatched = <<>>

Prefix ==
    /\ ui = Work /\ guest = seat /\ ticket < 2
    /\ ui' = View("prefix", seat, Empty, "none")
    /\ UNCHANGED <<seat, ticket, guest, lease, serial, painted, focus, attach,
                   key, directory, sampled, seed, confirmed, dispatched>>
Replace ==
    /\ seat = Root /\ ui.tag \in {"prefix", "handoff", "checking", "ready"}
    /\ seat' = Reuse
    /\ UNCHANGED <<ui, ticket, guest, lease, serial, painted, focus, attach,
                   key, directory, sampled, seed, confirmed, dispatched>>
Choose(intent) ==
    /\ ui.tag = "prefix" /\ Same(ui.origin, seat)
    /\ ticket' = ticket + 1
    /\ ui' = View("handoff", ui.origin, seat, intent)
    /\ seed' = IF intent = "like" THEN <<IF Weak = "row" THEN Other ELSE ui.origin>> ELSE <<>>
    /\ sampled' = <<>>
    /\ UNCHANGED <<seat, guest, lease, serial, painted, focus, attach,
                   key, directory, confirmed, dispatched>>
Yield ==
    /\ ui.tag = "handoff" /\ ui.origin = seat
    /\ guest' = Empty
    /\ ui' = [ui EXCEPT !.tag = IF ui.intent = "like" /\ Weak # "skip" THEN "checking" ELSE "ready"]
    /\ UNCHANGED <<seat, ticket, lease, serial, painted, focus, attach,
                   key, directory, sampled, seed, confirmed, dispatched>>

Cd ==
    /\ directory = "old" /\ directory' = "new"
    /\ UNCHANGED <<seat, ui, ticket, guest, lease, serial, painted, focus, attach,
                   key, sampled, seed, confirmed, dispatched>>
Sample(id, source) ==
    /\ ui.tag = "checking" /\ ui.origin = seat
    /\ ((id = ticket /\ source = seat) \/ Weak = "sample")
    /\ sampled' = <<id, source, directory>>
    /\ seed' = Append(seed, IF Weak = "cached" THEN "old" ELSE directory)
    /\ ui' = [ui EXCEPT !.tag = "ready"]
    /\ UNCHANGED <<seat, ticket, guest, lease, serial, painted, focus, attach,
                   key, directory, confirmed, dispatched>>

Paint(id) ==
    /\ focus /\ serial < 4 /\ (ui.origin = seat \/ Weak = "repaint")
    /\ (ui.tag = "ready" \/ (Weak = "yield" /\ ui.tag = "handoff"))
    /\ (id = ticket \/ Weak = "paint")
    /\ ui' = [ui EXCEPT !.tag = "edit"]
    /\ serial' = serial + 1 /\ lease' = serial' /\ painted' = id
    /\ UNCHANGED <<seat, ticket, guest, focus, attach, key, directory,
                   sampled, seed, confirmed, dispatched>>
Acquire(kind) ==
    /\ key = <<>>
    /\ key' = <<lease, kind>>
    /\ UNCHANGED <<seat, ui, ticket, guest, lease, serial, painted, focus, attach,
                   directory, sampled, seed, confirmed, dispatched>>
Drop ==
    /\ key # <<>> /\ key' = <<>>
    /\ UNCHANGED <<seat, ui, ticket, guest, lease, serial, painted, focus, attach,
                   directory, sampled, seed, confirmed, dispatched>>
Escape ==
    /\ ui.tag \in {"prefix", "handoff", "checking", "ready", "edit", "paused"}
    /\ ui' = Work /\ lease' = 0 /\ sampled' = <<>> /\ seed' = <<>>
    /\ guest' = IF ui.origin = seat \/ Weak = "return" THEN ui.origin ELSE Empty
    /\ UNCHANGED <<seat, ticket, serial, painted, focus, attach, key, directory,
                   confirmed, dispatched>>

Confirm ==
    /\ ui.tag = "edit" /\ Len(confirmed) < 2 /\ key # <<>>
    /\ (key[1] = lease \/ Weak = "input")
    /\ (key[2] = "press" \/ Weak = "gesture")
    /\ confirmed' = Append(confirmed, [read |-> key, grant |-> lease, seed |-> seed])
    /\ dispatched' = Append(dispatched, Len(confirmed'))
    /\ ui' = [ui EXCEPT !.tag = "submitted"] /\ lease' = 0 /\ attach' = focus
    /\ key' = <<>>
    /\ UNCHANGED <<seat, ticket, guest, serial, painted, focus, directory, sampled, seed>>
Outcome(tag) ==
    /\ ui.tag = "submitted" /\ ui' = [ui EXCEPT !.tag = tag]
    /\ UNCHANGED <<seat, ticket, guest, lease, serial, painted, focus, attach,
                   key, directory, sampled, seed, confirmed, dispatched>>
Observe ==
    /\ ui.tag = "unknown" /\ ui' = [ui EXCEPT !.tag = "opening"]
    /\ dispatched' = IF Weak = "retry" THEN Append(dispatched, Len(confirmed)) ELSE dispatched
    /\ UNCHANGED <<seat, ticket, guest, lease, serial, painted, focus, attach,
                   key, directory, sampled, seed, confirmed>>
Blur ==
    /\ focus /\ ui.tag \in {"edit", "submitted", "unknown", "opening"}
    /\ focus' = FALSE /\ attach' = FALSE /\ lease' = 0
    /\ ui' = IF ui.tag = "edit" THEN [ui EXCEPT !.tag = "paused"] ELSE ui
    /\ UNCHANGED <<seat, ticket, guest, serial, painted, key, directory,
                   sampled, seed, confirmed, dispatched>>
Refocus ==
    /\ ~focus /\ focus' = TRUE
    /\ ui' = IF ui.tag = "paused" THEN [ui EXCEPT !.tag = "ready"] ELSE ui
    /\ UNCHANGED <<seat, ticket, guest, lease, serial, painted, attach, key, directory,
                   sampled, seed, confirmed, dispatched>>
Ready(frame) ==
    /\ ui.tag = "opening" /\ (frame = NextVisit \/ Weak = "ready")
    /\ LET enter == IF Weak = "late" THEN focus ELSE attach
       IN /\ guest' = IF enter THEN frame ELSE Empty
          /\ seat' = IF enter THEN frame ELSE seat
          /\ ui' = [ui EXCEPT !.tag = IF enter THEN "attached" ELSE "parked"]
    /\ UNCHANGED <<ticket, lease, serial, painted, focus, attach, key, directory,
                   sampled, seed, confirmed, dispatched>>

Next ==
    \/ Prefix \/ Replace \/ Yield \/ Escape \/ Drop \/ Cd \/ Confirm \/ Observe \/ Blur \/ Refocus
    \/ \E i \in {"new", "like"} : Choose(i)
    \/ \E id \in 0..ticket : Paint(id) \/ \E src \in Seats : Sample(id, src)
    \/ \E k \in Kinds : Acquire(k)
    \/ \E tag \in {"unknown", "opening", "ready"} : Outcome(tag)
    \/ \E frame \in {NextVisit, Other} : Ready(frame)
Spec == Init /\ [][Next]_vars

ExactOrigin == ui.chosen = Empty \/ ui.chosen = ui.origin
ExactSeed ==
    /\ seed # <<>> /\ ui # Work => seed[1] = ui.origin
    /\ Len(seed) = 2 /\ ui # Work => sampled = <<ticket, ui.origin, seed[2]>>
    /\ ui.intent = "like" /\ ui.tag \notin {"prefix", "handoff", "checking"} => Len(seed) = 2
OneOwner ==
    /\ lease # 0 => ui.tag = "edit" /\ focus /\ guest = Empty /\ painted = ticket /\ ui.origin = seat
    /\ ui = Work /\ guest # Empty => guest = seat
Confirmation ==
    /\ \A i \in 1..Len(confirmed) : confirmed[i].read = <<confirmed[i].grant, "press">>
    /\ dispatched = [i \in 1..Len(confirmed) |-> i]
ExactReady == ui.tag = "attached" => attach /\ guest = NextVisit /\ seat = NextVisit
Safe == ExactOrigin /\ ExactSeed /\ OneOwner /\ Confirmation /\ ExactReady
CloneWitness == ~(ui.tag = "attached" /\ Len(confirmed[Len(confirmed)].seed) = 2 /\
                  confirmed[Len(confirmed)].seed[2] = "new")
====
