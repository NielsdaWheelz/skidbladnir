--------------------------- MODULE ComposerContract ---------------------------
(* What enter and tab do in the managed composer, what the composer has
   painted about it, and how an idle-compaction offer is answered. One
   projection, Contract, serves paint and dispatch. Typing during a delivery,
   the note and child scopes, attachments and typed commands are abstracted
   away. *)
EXTENDS FiniteSets

CONSTANTS Offers,    \* identities of idle-compaction offers
          Latch,     \* what an appearing offer does to the answer:
                     \*   "off"    nothing
                     \*   "appear" every appearance is answered by the draft's state
                     \*   "seen"   only the first sight of an identity is
                     \*   "answer" every appearance is, unless a key already answered it
          OneOwner,  \* tab dispatches the painted contract
          FreshUsesQueue  \* a fresh context needs verified queue admission, even at idle

VARIABLES turn,      \* "idle" | "running": the host's current root
          draft,     \* "empty" | "text"
          live,      \* the page is current and its writer accepts input
          modes,     \* delivery modes the host verified
          flight,    \* "none" | "sending": the one outstanding delivery
          offer,     \* None or the current compaction offer
          answer,    \* the last offer answered: its identity, whether the full
                     \* history is kept, and whether a key gave that answer
          chose,     \* history: the last answer given by key, until another offer
          begun,     \* history: the offer current when this draft began
          fresh,     \* fresh context armed
          shown,     \* the contract in the last painted frame
          clean,     \* nothing changed since that frame
          last       \* the last key dispatch

vars == <<turn, draft, live, modes, flight, offer, answer, chose, begun, fresh, shown, clean, last>>

None    == "none"
Modes   == {"direct", "queue"}
Effects == {"none", "send", "sendFresh", "steer", "queueFresh", "compactSend", "queue"}

Direct   == IF fresh /\ (FreshUsesQueue \/ turn = "running")
            THEN "queue" \in modes ELSE "direct" \in modes
Unanswered == [item |-> None, keep |-> FALSE, chosen |-> FALSE]
Unchosen   == [item |-> None, keep |-> FALSE]

Sendable == live /\ flight = "none" /\ draft = "text"
Kept     == answer.item = offer /\ answer.keep
Compacts == offer # None /\ ~Kept /\ ~fresh

Enter == IF ~Sendable \/ ~Direct THEN "none"
         ELSE IF Compacts THEN "compactSend"
         ELSE IF turn = "running" THEN (IF fresh THEN "queueFresh" ELSE "steer")
         ELSE IF fresh THEN "sendFresh" ELSE "send"

Tab       == IF Sendable /\ "queue" \in modes /\ (turn = "running" \/ ~Direct)
             THEN "queue" ELSE "none"
LegacyTab == IF Sendable /\ "queue" \in modes THEN "queue" ELSE "none"

Contract == [enter |-> Enter, tab |-> Tab]
Silent   == [enter |-> "none", tab |-> "none"]

Init == /\ turn = "idle" /\ draft = "empty" /\ live = TRUE
        /\ modes \in SUBSET Modes
        /\ flight = "none" /\ offer = None /\ fresh = FALSE
        /\ answer = Unanswered /\ chose = Unchosen /\ begun = None
        /\ shown = Silent /\ clean = TRUE
        /\ last = [key |-> "none", effect |-> "none", promised |-> "none", clean |-> TRUE]

Touch == clean' = FALSE

\* the host
TurnStart == /\ turn = "idle" /\ turn' = "running" /\ offer' = None /\ Touch
             /\ UNCHANGED <<draft, live, modes, flight, answer, chose, fresh, begun, shown, last>>
TurnEnd   == /\ turn = "running" /\ turn' = "idle" /\ Touch
             /\ UNCHANGED <<draft, live, modes, flight, offer, answer, chose, fresh, begun, shown, last>>
Link      == /\ live' = ~live /\ Touch
             /\ UNCHANGED <<turn, draft, modes, flight, offer, answer, chose, fresh, begun, shown, last>>
Verify    == /\ \E m \in SUBSET Modes : m # modes /\ modes' = m
             /\ Touch
             /\ UNCHANGED <<turn, draft, live, flight, offer, answer, chose, fresh, begun, shown, last>>
ByDraft(o) == [item |-> o, keep |-> draft = "text", chosen |-> FALSE]
Arrive(o) == /\ turn = "idle" /\ offer # o /\ offer' = o
             /\ answer' = CASE Latch = "off"    -> answer
                             [] Latch = "appear" -> ByDraft(o)
                             [] Latch = "seen"   -> IF answer.item = o THEN answer ELSE ByDraft(o)
                             [] Latch = "answer" -> IF answer.item = o /\ answer.chosen
                                                    THEN answer ELSE ByDraft(o)
             /\ chose' = IF chose.item = o THEN chose ELSE Unchosen
             /\ Touch
             /\ UNCHANGED <<turn, draft, live, modes, flight, fresh, begun, shown, last>>
Withdraw  == /\ offer # None /\ offer' = None /\ Touch
             /\ UNCHANGED <<turn, draft, live, modes, flight, answer, chose, fresh, begun, shown, last>>
Accept    == /\ flight = "sending" /\ flight' = "none" /\ draft' = "empty"
             /\ fresh' = FALSE /\ offer' = None /\ begun' = None
             /\ turn' = IF last.effect \in {"queue", "queueFresh"} THEN turn ELSE "running"
             /\ Touch
             /\ UNCHANGED <<live, modes, answer, chose, shown, last>>
Refuse    == /\ flight = "sending" /\ flight' = "none" /\ Touch
             /\ UNCHANGED <<turn, draft, live, modes, offer, answer, chose, fresh, begun, shown, last>>

\* the person
Type        == /\ draft = "empty" /\ flight = "none" /\ draft' = "text"
               /\ begun' = offer
               /\ Touch
               /\ UNCHANGED <<turn, live, modes, flight, offer, answer, chose, fresh, shown, last>>
Erase       == /\ draft = "text" /\ flight = "none" /\ draft' = "empty"
               /\ begun' = None /\ Touch
               /\ UNCHANGED <<turn, live, modes, flight, offer, answer, chose, fresh, shown, last>>
ToggleFresh == /\ flight = "none" /\ fresh' = ~fresh /\ Touch
               /\ UNCHANGED <<turn, draft, live, modes, flight, offer, answer, chose, begun, shown, last>>
ToggleKeep  == /\ offer # None /\ ~fresh /\ flight = "none"
               /\ answer' = [item |-> offer, keep |-> ~Kept, chosen |-> TRUE]
               /\ chose' = [item |-> offer, keep |-> ~Kept]
               /\ Touch
               /\ UNCHANGED <<turn, draft, live, modes, flight, offer, fresh, begun, shown, last>>

Press(key, effect, promised) ==
    /\ last' = [key |-> key, effect |-> effect, promised |-> promised, clean |-> clean]
    /\ flight' = IF effect = "none" THEN flight ELSE "sending"
    /\ clean' = (clean /\ effect = "none")
    /\ UNCHANGED <<turn, draft, live, modes, offer, answer, chose, fresh, begun, shown>>
PressEnter == Press("enter", Enter, shown.enter)
PressTab   == Press("tab", IF OneOwner THEN Tab ELSE LegacyTab, shown.tab)

\* the frame
Paint == /\ ~clean /\ shown' = Contract /\ clean' = TRUE
         /\ UNCHANGED <<turn, draft, live, modes, flight, offer, answer, chose, fresh, begun, last>>

Next == \/ TurnStart \/ TurnEnd \/ Link \/ Verify \/ Withdraw \/ Accept \/ Refuse
        \/ \E o \in Offers : Arrive(o)
        \/ Type \/ Erase \/ ToggleFresh \/ ToggleKeep \/ PressEnter \/ PressTab
        \/ Paint

Spec == Init /\ [][Next]_vars

TypeOK == /\ turn \in {"idle", "running"} /\ draft \in {"empty", "text"}
          /\ live \in BOOLEAN /\ modes \subseteq Modes
          /\ flight \in {"none", "sending"}
          /\ offer \in Offers \cup {None} /\ begun \in Offers \cup {None}
          /\ answer \in [item : Offers \cup {None}, keep : BOOLEAN, chosen : BOOLEAN]
          /\ chose \in [item : Offers \cup {None}, keep : BOOLEAN]
          /\ fresh \in BOOLEAN /\ clean \in BOOLEAN
          /\ shown \in [enter : Effects, tab : Effects]
          /\ last \in [key : {"none", "enter", "tab"}, effect : Effects,
                       promised : Effects, clean : BOOLEAN]

\* an unchanged frame states the contract
Painted == clean => shown = Contract

\* each verb names one effect and each effect has one precondition
Shape == /\ Enter \in Effects \ {"queue"} /\ Tab \in {"none", "queue"}
         /\ (Enter = "steer" => turn = "running" /\ ~fresh)
         /\ (Enter = "queueFresh" => turn = "running" /\ fresh /\ "queue" \in modes)
         /\ (Enter = "sendFresh" => fresh /\ "queue" \in modes)
         /\ (Enter \in {"send", "sendFresh", "compactSend"} => turn = "idle")
         /\ (Enter = "compactSend" => ~fresh /\ offer # None /\ ~Kept)
         /\ (Tab = "queue" => "queue" \in modes)

\* one delivery at a time
OneFlight == flight = "sending" => Enter = "none" /\ Tab = "none"

\* a key pressed on an unchanged frame does what that frame said
Honest == last.clean => last.effect = last.promised

\* enter compacts only under an offer that was current when this draft began,
\* or that a key chose
Consent == Enter = "compactSend" => \/ begun = offer
                                    \/ answer.item = offer /\ answer.chosen

\* an answer given by key holds for that offer until another offer appears
Choice == chose.item # None /\ chose.item = offer => Kept = chose.keep
=============================================================================
