--------------------------- MODULE SettledShelf ---------------------------
EXTENDS Integers, Sequences
CONSTANTS Preview, More, Mode

\* Browser is the quotient of all/group/search: only their catalog changes.
\* Live rows take one line here. Section decoration, actual fold contents,
\* terminal paint and catalog I/O belong to the implementation journeys.
Bodies == {0, 3, 4, 6, 10, 12}
LiveCounts == {0, 1, 3, 6, 9}
Totals == {0, 1, 2, 4, 7}
Scopes == {"browser", "needs", "history"}
Folds == {"none", "inline", "keys", "draft", "preview", "usage", "lost"}
Heading == -1
MoreKey == -2
NoKey == 0
Chat(i) == 10 + i
IsChat(key) == key > 10
Min(a,b) == IF a < b THEN a ELSE b
Max(a,b) == IF a > b THEN a ELSE b
Has(xs,key) == \E i \in 1..Len(xs): xs[i] = key
First(xs) == IF Len(xs) = 0 THEN NoKey ELSE xs[1]
Index(xs,key) == IF Has(xs,key) THEN CHOOSE i \in 1..Len(xs): xs[i] = key ELSE 0

VARIABLES world, cursor, origin, disarmed, back
vars == <<world, cursor, origin, disarmed, back>>
NoBack == [scope |-> "browser", key |-> NoKey]
Room(s) == IF s.body < 4 THEN 0 ELSE s.body \div 2
HasShelf(s) == s.scope = "browser" /\ Room(s) > 0
Chats(s,n) == [i \in 1..Min(s.total,n) |-> Chat(i)]
Live(s) == IF s.scope = "history" THEN Chats(s,Preview+More)
           ELSE [i \in 1..s.live |-> i]
Count(s) == IF ~HasShelf(s) \/ ~s.open THEN 0
            ELSE LET cap == IF Mode = "noCap" THEN Room(s) ELSE Preview
                 IN IF s.total <= Min(cap,Room(s)-1) THEN s.total
                    ELSE Min(cap,Room(s)-2)
Shelf(s) == IF ~HasShelf(s) THEN <<>>
            ELSE <<Heading>> \o Chats(s,Count(s)) \o
                 (IF s.open /\ s.total > Count(s) THEN <<MoreKey>> ELSE <<>>)
Rows(s) == Live(s) \o Shelf(s)

\* Fit-only puts an overflowing shelf back in the ordinary scroll flow.
Dock(s) == Mode # "fitOnly" \/ Len(Rows(s)) <= s.body
Pinned(s) == IF ~Dock(s) THEN <<>>
             ELSE IF HasShelf(s) /\ s.fold # "none" /\ Mode # "foldKeepsRows"
                  THEN <<Heading>> ELSE Shelf(s)
Flow(s) == IF Dock(s) THEN Live(s) ELSE Rows(s)
LostLines(s) == IF s.fold = "lost" THEN Min(2,Max(0,s.body-Len(Pinned(s)))) ELSE 0
Band(s) == IF s.fold \in {"preview", "usage"} THEN 0
           ELSE Min(s.usage,(s.body-Len(Pinned(s))-LostLines(s)) \div 2)
Body(s) == s.body - Band(s) - Len(Pinned(s))
LiveRoom(s) == Body(s) - LostLines(s)

Top(s,key,old) ==
    LET count == Len(Flow(s))
        room == LiveRoom(s)
        i == Index(Flow(s),key)
        clamped == Min(old,Max(1,count))
        follow == IF i = 0 \/ room = 0 THEN clamped
                  ELSE Min(i,Max(clamped,i-room+1))
    IN IF Mode = "followShelf" /\ Has(Shelf(s),key) /\ room > 0
       THEN Max(clamped,Index(Rows(s),key)-room+1)
       ELSE IF room > 0 /\ follow+room-1 > count THEN Max(1,count-room+1) ELSE follow

\* Row/line pairs. Only the fold's footprint, not its text, is modeled.
FoldLines(s) ==
    CASE s.fold = "usage" -> Body(s)
      [] s.fold \in {"keys", "draft", "preview"} -> (Body(s)*11) \div 20
      [] s.fold = "inline" /\ Body(s) >= 2 -> Max(1,(Body(s)-1) \div 2)
      [] OTHER -> 0
Paint(s,key,top) ==
    LET room == LiveRoom(s)
        visible == SubSeq(Flow(s),top,Min(Len(Flow(s)),top+room-1))
        fold == FoldLines(s)
        want == Index(visible,key)
        above == want+fold > room
        y(i) == IF s.fold # "inline" \/ want = 0 THEN i
                ELSE IF above /\ i < want THEN i-fold
                ELSE IF ~above /\ i > want THEN i+fold ELSE i
        prefix == [i \in 1..Len(visible) |-> <<visible[i],y(i)>>]
        limit == IF s.fold = "inline" THEN room ELSE room-fold
        shelf == [i \in 1..Len(Pinned(s)) |-> <<Pinned(s)[i],Body(s)+i>>]
    IN SelectSeq(prefix,LAMBDA p: p[2] \in 1..limit) \o shelf

Reconcile(old,new,key) ==
    IF Has(new,key) THEN key
    ELSE LET at == Index(old,key)
             next == SelectSeq(SubSeq(old,at+1,Len(old)), LAMBDA k: Has(new,k))
             prev == SelectSeq(SubSeq(old,1,at-1), LAMBDA k: Has(new,k))
         IN IF Len(next) > 0 THEN First(next)
            ELSE IF Len(prev) > 0 THEN prev[Len(prev)] ELSE First(new)

Assign(s,key,guard) ==
    /\ world' = s /\ cursor' = key /\ disarmed' = guard
    /\ origin' = Top(s,key,origin)
Rebuild(s) ==
    LET key == Reconcile(Rows(world),Rows(s),cursor)
    IN Assign(s,key,disarmed \/ (cursor # NoKey /\ cursor # key))

Init ==
    /\ world \in [body : Bodies, live : LiveCounts, total : Totals,
                  usage : {0,2}, scope : {"browser"}, open : {FALSE}, fold : {"none"}]
    /\ cursor = First(Rows(world)) /\ origin = 1 /\ disarmed = FALSE /\ back = NoBack
Step(d) ==
    /\ world.fold = "none"
    /\ LET at == Index(Rows(world),cursor)+d
           key == IF at \in 1..Len(Rows(world)) THEN Rows(world)[at] ELSE cursor
       IN Assign(world,key,FALSE)
    /\ UNCHANGED back
Toggle ==
    /\ world.fold = "none" /\ cursor = Heading
    /\ Rebuild([world EXCEPT !.open = ~@]) /\ UNCHANGED back
Resize(b) == Rebuild([world EXCEPT !.body = b]) /\ UNCHANGED back
Refresh(l,t) ==
    LET loss == world.fold = "inline" /\ cursor > l
        f == IF loss THEN "lost" ELSE world.fold
    IN Rebuild([world EXCEPT !.live = l, !.total = t, !.fold = f]) /\ UNCHANGED back
Usage == Rebuild([world EXCEPT !.usage = 2-@]) /\ UNCHANGED back
ChangeScope ==
    /\ world.scope # "history" /\ world.fold = "none"
    /\ Rebuild([world EXCEPT !.scope = IF @ = "browser" THEN "needs" ELSE "browser"])
    /\ UNCHANGED back
OpenFold(f) ==
    /\ world.fold = "none"
    /\ CASE f = "inline" -> Has(Live(world),cursor) /\ world.scope # "history" /\ LiveRoom(world) > 0
         [] f = "preview" -> IsChat(cursor)
         [] OTHER -> TRUE \* Keys, draft and global usage controls.
    /\ Rebuild([world EXCEPT !.fold = f]) /\ UNCHANGED back
CloseFold ==
    /\ world.fold # "none"
    /\ Rebuild([world EXCEPT !.fold = "none"]) /\ UNCHANGED back
EnterHistory ==
    /\ world.scope # "history" /\ world.fold = "none"
    /\ LET target == [world EXCEPT !.scope = "history"]
           next == Count(world)+1
           key == IF next <= Len(Live(target)) THEN Chat(next) ELSE First(Live(target))
       IN Assign(target,key,FALSE)
    /\ back' = [scope |-> world.scope, key |-> cursor]
LeaveHistory ==
    /\ world.scope = "history" /\ world.fold = "none"
    /\ LET target == [world EXCEPT !.scope = back.scope]
           found == Has(Rows(target),back.key)
       IN Assign(target,IF found THEN back.key ELSE First(Rows(target)),~found)
    /\ back' = NoBack

Next ==
    \/ \E d \in {-1,1}: Step(d)
    \/ Toggle \/ (\E b \in Bodies: Resize(b))
    \/ \E l \in LiveCounts, t \in Totals: Refresh(l,t)
    \/ Usage \/ ChangeScope \/ EnterHistory \/ LeaveHistory \/ CloseFold
    \/ \E f \in Folds \ {"none", "lost"}: OpenFold(f)
Spec == Init /\ [][Next]_vars

Placed == Paint(world,cursor,origin)
At(key) == IF \E i \in 1..Len(Placed): Placed[i][1] = key
           THEN CHOOSE y \in 1..world.body: \E i \in 1..Len(Placed): Placed[i] = <<key,y>>
           ELSE 0
TypeOK ==
    /\ world \in [body : Bodies, live : LiveCounts, total : Totals, usage : {0,2},
                  scope : Scopes, open : BOOLEAN, fold : Folds]
    /\ cursor = NoKey \/ Has(Rows(world),cursor)
    /\ (cursor = NoKey) = (Len(Rows(world)) = 0)
    /\ origin \in Nat \ {0} /\ disarmed \in BOOLEAN
    /\ back.scope \in Scopes \ {"history"}
    /\ world.scope # "history" => back = NoBack
Bottom == HasShelf(world) => At(Shelf(world)[IF world.fold = "none" THEN Len(Shelf(world)) ELSE 1])
                              = world.body-Band(world)
HeadingFirst == HasShelf(world) => At(Heading) = Body(world)+1
Budget ==
    /\ Len(Shelf(world)) <= Room(world)
    /\ Count(world) <= Preview
    /\ world.fold # "none" => Len(Pinned(world)) <= 1
    /\ HasShelf(world) /\ world.fold = "none" => LiveRoom(world) >= 1
    /\ Has(Shelf(world),MoreKey) => Count(world) < Min(world.total,Preview+More)
Ordered == \A i,j \in 1..Len(Placed): i<j =>
              /\ Index(Rows(world),Placed[i][1]) < Index(Rows(world),Placed[j][1])
              /\ Placed[i][2] < Placed[j][2]
CursorVisible == world.fold = "none" /\ cursor # NoKey /\
                   (LiveRoom(world) > 0 \/ Has(Shelf(world),cursor)) => At(cursor) > 0
Scroll ==
    /\ origin <= Max(1,Len(Live(world)))
    /\ world.fold = "none" /\ origin > 1 /\ LiveRoom(world) > 0 =>
         \A y \in 1..LiveRoom(world): \E i \in 1..Len(Live(world)): At(Live(world)[i]) = y
InertGap ==
    LET prefix == SelectSeq(Placed,LAMBDA p: Has(Live(world),p[1]))
        end == IF Len(prefix) = 0 THEN 0 ELSE prefix[Len(prefix)][2]
    IN \A y \in (end+1)..(At(Heading)-1):
           ~ (\E i \in 1..Len(Placed): Placed[i][2] = y)
Anchor == world.fold = "inline" /\ FoldLines(world) > 0 =>
              Has(Live(world),cursor) /\ At(cursor) \in 1..Body(world)

NeverFollowsShelf == [][UNCHANGED world /\ Has(Shelf(world),cursor') => origin' = origin]_vars
OneOrder == [][UNCHANGED world /\ cursor' # cursor =>
                 Index(Rows(world),cursor') - Index(Rows(world),cursor) \in {-1,1}]_vars
ReplacementDisarmed == [][world.scope = world'.scope /\ cursor # NoKey /\
                           ~Has(Rows(world'),cursor) => disarmed']_vars
HistoryBoundary == [][world.scope # "history" /\ world'.scope = "history" /\
                       cursor = MoreKey => cursor' = Chat(Count(world)+1) /\ back'.key = MoreKey]_vars
HistoryReturn == [][world.scope = "history" /\ world'.scope # "history" /\
                     Has(Rows(world'),back.key) => cursor' = back.key]_vars
=============================================================================
