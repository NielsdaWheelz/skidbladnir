------------------------- MODULE BrowserSelection -------------------------
EXTENDS Naturals
CONSTANT CheckBinding, CheckRound
VARIABLES holder, round, phase, request, packet, cache, accepted, fresh, wide
vars == <<holder, round, phase, request, packet, cache, accepted, fresh, wide>>

Parts == {"model","effort"}
\* Packet carries lane generation, listed row owner, actual source of sample, and field mask.
\* actual source is a proof witness. It need not be serialized on the public wire.
Empty == <<0,0,0,{}>>
Init == /\ holder = 1 /\ round = 0 /\ phase = "idle" /\ request = <<0,0>>
        /\ packet = Empty /\ cache = Empty /\ accepted = Empty
        /\ fresh = FALSE /\ wide = TRUE

\* An ordinary refresh keeps the previous accepted row while a single read is outstanding.
List == /\ phase = "idle" /\ round < 4 /\ round' = round+1
        /\ request' = <<round', holder>> /\ phase' = "host"
        /\ UNCHANGED <<holder,packet,cache,accepted,fresh,wide>>
Rebind == /\ holder = 1 /\ holder' = 2
          /\ UNCHANGED <<round,phase,request,packet,cache,accepted,fresh,wide>>
\* The host only certifies parts from a reader for the holder in its roster.
Observe == /\ phase = "host" /\ phase' = "wire"
           /\ \E p \in SUBSET Parts :
                packet' = <<request[1],request[2],holder,
                            IF CheckBinding /\ request[2] # holder THEN {} ELSE p>>
           /\ UNCHANGED <<holder,round,request,cache,accepted,fresh,wide>>
\* The desktop knows the packet and its own lane. It cannot consult the real holder.
Land == /\ phase = "wire" /\ phase' = "idle"
        /\ LET valid == packet[1] = round
               oracle == IF packet[2] = packet[3] THEN packet ELSE
                            <<packet[1],packet[2],packet[3],{}>>
           IN /\ cache' = IF valid \/ ~CheckRound THEN packet ELSE cache
              /\ fresh' = IF valid \/ ~CheckRound THEN TRUE ELSE fresh
              /\ accepted' = IF valid THEN oracle ELSE accepted
        /\ UNCHANGED <<holder,round,request,packet,wide>>
\* checkInventory withdraws visible facts. The old flight can still return.
Fence == /\ round < 4 /\ round' = round+1 /\ fresh' = FALSE
         /\ accepted' = Empty
         /\ UNCHANGED <<holder,phase,request,packet,cache,wide>>
Resize == /\ wide' = ~wide /\ UNCHANGED <<holder,round,phase,request,packet,cache,accepted,fresh>>
Next == List \/ Rebind \/ Observe \/ Land \/ Fence \/ Resize
Spec == Init /\ [][Next]_vars
Paint == IF fresh /\ wide THEN cache[4] ELSE {}
Owner == Paint = {} \/ cache[2] = cache[3]
Newest == ~fresh \/ cache[1] = accepted[1]
HonestParts == Paint = IF wide THEN accepted[4] ELSE {}
=============================================================================
