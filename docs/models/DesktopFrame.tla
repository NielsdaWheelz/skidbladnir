----------------------------- MODULE DesktopFrame -----------------------------
EXTENDS Naturals
CONSTANTS None, ReserveFocus

\* The two "a" keys name one retained reader across a live target change.
\* Replacing the reader itself discards its local state, not modeled here.
Keys == {<<"chat", "a", 1>>, <<"chat", "a", 2>>, <<"chat", "b", 1>>,
         <<"terminal", "t", 1>>}
Chats == {"a", "b"}
Sizes == {"small", "narrow", "middle", "wide small", "wide floor", "wide room"}
Regions == {"frame", "stage", "sidebar"}
Coverings == {"none", "drawer", "modal"}
Selections == [held : 0..2, row : 0..2]
NoCapture == [region |-> None, key |-> None]
NoReply == [key |-> None, fenced |-> FALSE]

VARIABLES shown, opening, owner, picks, size, cover, pointer, checkout
vars == <<shown, opening, owner, picks, size, cover, pointer, checkout>>
IsChat == IF shown = None THEN FALSE ELSE shown[1] = "chat"
Chat == IF IsChat THEN shown[2] ELSE None
Picked == IF IsChat THEN picks[Chat] ELSE [held |-> 0, row |-> 0]
Wide == size \in {"wide small", "wide floor", "wide room"}
Fits == size \notin {"small", "wide small"}
CanPick == IsChat /\ owner = "tenant" /\ opening = None /\ Fits /\ cover = "none"
SelectionKeys == CanPick /\ Picked.row # 0
Section ==
    CASE Picked.held = 0 \/ ~Fits -> None
      [] Wide -> "sidebar"
      [] SelectionKeys -> "stage"
      [] OTHER -> None
VisibleRow ==
    IF SelectionKeys /\ Section # None /\ (size # "wide floor" \/ ReserveFocus)
    THEN Picked.row ELSE 0

Init ==
    /\ shown = None /\ opening = None /\ owner = "list"
    /\ picks = [c \in Chats |-> [held |-> 0, row |-> 0]]
    /\ size = "middle" /\ cover = "none"
    /\ pointer = [capture |-> NoCapture, release |-> NoCapture]
    /\ checkout = [reply |-> NoReply, report |-> None]

Open(k) ==
    /\ opening = None /\ k # shown
    /\ opening' = k
    /\ UNCHANGED <<shown, owner, picks, size, cover, pointer, checkout>>

Show(k, keys) ==
    /\ shown' = k /\ opening' = None /\ owner' = keys /\ cover' = "none"
    /\ checkout' = [reply |-> IF checkout.reply = NoReply THEN NoReply
                               ELSE [checkout.reply EXCEPT !.fenced = TRUE],
                    report |-> None]
    /\ UNCHANGED <<picks, size, pointer>>

Ready == /\ opening # None /\ Show(opening, "tenant")
Refuse ==
    /\ opening # None /\ opening' = None /\ UNCHANGED <<shown, owner, picks, size, cover, pointer, checkout>>
LostVisit == /\ shown # None /\ ~IsChat /\ opening # None /\ Show(None, "list")
\* A confirmed all-sessions close can also leave the shown chat.
Leave == /\ opening = None /\ shown # None /\ Show(None, "list")

Resize(s) ==
    /\ size' = s
    /\ UNCHANGED <<shown, opening, owner, picks, cover, pointer, checkout>>
Cover(c) ==
    /\ opening = None /\ IsChat /\ cover' = c
    /\ UNCHANGED <<shown, opening, owner, picks, size, pointer, checkout>>
AskClose ==
    /\ opening = None /\ Fits /\ cover \in {"none", "drawer"}
    /\ owner' = "list"
    /\ UNCHANGED <<shown, opening, picks, size, cover, pointer, checkout>>
Focus(k) ==
    /\ shown # None /\ opening = None /\ cover \in {"none", "drawer"} /\ k # owner
    /\ owner' = k
    /\ UNCHANGED <<shown, opening, picks, size, cover, pointer, checkout>>

\* The same chat may retain a row while list, navigation, or an overlay
\* has the keys. A positive row is a remembered selection focus, not a grant.
Pick(n, r) ==
    /\ picks' = [picks EXCEPT ![Chat] = [held |-> n, row |-> r]]
    /\ UNCHANGED <<shown, opening, owner, size, cover, pointer, checkout>>
Collect ==
    /\ CanPick /\ Picked.held < 2
    /\ Pick(Picked.held + 1, Picked.held + 1)
SelectionEnter ==
    /\ CanPick /\ Picked.held > 0 /\ Picked.row = 0
    /\ Pick(Picked.held, 1)
SelectionStep ==
    /\ SelectionKeys /\ Picked.held = 2
    /\ Pick(2, 3 - Picked.row)
SelectionRemove ==
    /\ SelectionKeys
    /\ Pick(Picked.held - 1, Picked.held - 1)
SelectionExit == /\ SelectionKeys /\ Pick(Picked.held, 0)

Press(r) ==
    /\ pointer.capture = NoCapture
    /\ IF r = "stage" THEN IsChat /\ Fits
       ELSE IF r = "sidebar" THEN shown # None /\ Wide ELSE TRUE
    /\ pointer' = [capture |-> [region |-> r, key |-> shown], release |-> NoCapture]
    /\ owner' = IF r = "stage" /\ opening = None /\ cover \in {"none", "drawer"}
                THEN "tenant" ELSE owner
    /\ UNCHANGED <<shown, opening, picks, size, cover, checkout>>
\* Release location can differ from the original hit, even after a resize or
\* a new tenant. Routing to the old region does not authorize a new effect.
Release(over) ==
    /\ over \in Regions /\ pointer.capture # NoCapture
    /\ pointer' = [capture |-> NoCapture, release |-> pointer.capture]
    /\ UNCHANGED <<shown, opening, owner, picks, size, cover, checkout>>
SettleRelease ==
    /\ pointer.release # NoCapture
    /\ pointer' = [pointer EXCEPT !.release = NoCapture]
    /\ UNCHANGED <<shown, opening, owner, picks, size, cover, checkout>>

CheckoutRead ==
    /\ shown # None /\ Wide /\ checkout.reply = NoReply
    /\ checkout' = [checkout EXCEPT !.reply = [key |-> shown, fenced |-> FALSE]]
    /\ UNCHANGED <<shown, opening, owner, picks, size, cover, pointer>>
AdmitReply ==
    checkout.reply # NoReply /\ checkout.reply.key = shown /\ ~checkout.reply.fenced
CheckoutReply ==
    /\ checkout.reply # NoReply
    /\ checkout' = [reply |-> NoReply,
                    report |-> IF AdmitReply THEN checkout.reply.key ELSE checkout.report]
    /\ UNCHANGED <<shown, opening, owner, picks, size, cover, pointer>>

InputAndReplies ==
    \/ \E k \in Keys: Open(k)
    \/ Ready \/ Refuse \/ LostVisit \/ Leave
    \/ \E s \in Sizes: Resize(s)
    \/ \E c \in Coverings: Cover(c)
    \/ AskClose
    \/ \E k \in {"list", "tenant", "navigation"}: Focus(k)
    \/ Collect \/ SelectionEnter \/ SelectionStep \/ SelectionRemove \/ SelectionExit
    \/ \E r \in Regions: Press(r) \/ Release(r)
    \/ CheckoutRead \/ CheckoutReply

Next == IF pointer.release # NoCapture THEN SettleRelease ELSE InputAndReplies

Spec == Init /\ [][Next]_vars

TypeOK ==
    /\ shown \in Keys \cup {None} /\ opening \in Keys \cup {None}
    /\ owner \in {"list", "tenant", "navigation"}
    /\ picks \in [Chats -> Selections] /\ size \in Sizes
    /\ cover \in Coverings
    /\ pointer \in [capture : [region : Regions \cup {None}, key : Keys \cup {None}],
                     release : [region : Regions \cup {None}, key : Keys \cup {None}]]
    /\ checkout \in [reply : [key : Keys \cup {None}, fenced : BOOLEAN],
                      report : Keys \cup {None}]
KeysHaveTenant ==
    /\ owner # "list" => shown \in Keys
    /\ \A c \in Chats: picks[c].row <= picks[c].held
FocusVisible ==
    SelectionKeys => VisibleRow = Picked.row /\ Section \in {"stage", "sidebar"}
HeldVisible ==
    IsChat /\ Fits /\ Wide /\ Picked.held > 0 => Section = "sidebar"
PanelYields == cover # "none" \/ ~Fits => Section # "stage"
SidebarFollows ==
    /\ checkout.report # None => checkout.report = shown
    /\ checkout.reply # NoReply /\ ~checkout.reply.fenced => checkout.reply.key = shown

AskKeepsStage == [][AskClose => UNCHANGED <<shown, size, cover>>]_vars
ResizeKeepsFocus == [][size' # size => UNCHANGED <<shown, owner, picks>>]_vars
\* This constrains frame actions, not settlement of earlier tenant work.
HiddenKeepsFocus == [][\A c \in Chats: c # Chat => picks'[c] = picks[c]]_vars
CaptureCloses ==
    [][pointer.capture # NoCapture =>
          pointer'.capture = pointer.capture \/
          (pointer'.capture = NoCapture /\ pointer'.release = pointer.capture)]_vars
LateCheckoutInert ==
    [][checkout.reply # NoReply /\ checkout'.reply = NoReply /\ ~AdmitReply =>
          checkout'.report = checkout.report]_vars
=============================================================================
