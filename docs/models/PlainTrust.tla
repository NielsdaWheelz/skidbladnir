----------------------- MODULE PlainTrust -----------------------
EXTENDS Naturals, FiniteSets

CONSTANT Weak
VARIABLES shown, shape, enrollment, approval, decision, placeholder, trust, writes, bound, reserved, hooks, opened
vars == <<shown, shape, enrollment, approval, decision, placeholder, trust, writes, bound, reserved, hooks, opened>>
Exact == shape * 10 + enrollment

Init ==
  /\ shown = 0 /\ shape = 1 /\ enrollment = 1 /\ approval = 0
  /\ decision = "absent" /\ placeholder = FALSE /\ trust = {} /\ writes = 0
  /\ bound = 0 /\ reserved = {} /\ hooks = {} /\ opened = {}

Paint ==
  /\ shown' = Exact
  /\ UNCHANGED <<shape, enrollment, approval, decision, placeholder, trust, writes, bound, reserved, hooks, opened>>

Drift ==
  /\ \/ /\ shape = 1 /\ shape' = 2 /\ UNCHANGED enrollment
     \/ /\ enrollment = 1 /\ enrollment' = 2 /\ UNCHANGED shape
  /\ UNCHANGED <<shown, approval, decision, placeholder, trust, writes, bound, reserved, hooks, opened>>

Approve ==
  /\ approval = 0 /\ shown = Exact
  /\ approval' = shown
  /\ UNCHANGED <<shown, shape, enrollment, decision, placeholder, trust, writes, bound, reserved, hooks, opened>>

Claim ==
  /\ decision = "absent"
  /\ approval = Exact \/ Weak = "preapproval"
  /\ decision' = "unknown" /\ placeholder' = TRUE
  /\ UNCHANGED <<shown, shape, enrollment, approval, trust, writes, bound, reserved, hooks, opened>>

Native ==
  /\ decision = "unknown" /\ placeholder /\ writes < 2
  /\ \/ /\ writes = 0 /\ approval = Exact
     \/ /\ writes = 0 /\ Weak = "preapproval"
     \/ /\ writes = 1 /\ Weak = "write-replay"
  /\ trust' = trust \cup {IF Weak = "ancestor" THEN 99 ELSE Exact}
  /\ writes' = writes + 1
  /\ UNCHANGED <<shown, shape, enrollment, approval, decision, placeholder, bound, reserved, hooks, opened>>

Clear ==
  /\ decision = "unknown" /\ placeholder
  /\ placeholder' = FALSE
  /\ UNCHANGED <<shown, shape, enrollment, approval, decision, trust, writes, bound, reserved, hooks, opened>>

Observe ==
  /\ decision = "unknown" /\ ~placeholder
  /\ approval \in trust \/ (Weak = "ancestor" /\ 99 \in trust)
  /\ decision' = "observed"
  /\ UNCHANGED <<shown, shape, enrollment, approval, placeholder, trust, writes, bound, reserved, hooks, opened>>

Refuse ==
  /\ decision = "unknown" /\ writes = 0
  /\ decision' = "refused" /\ placeholder' = FALSE
  /\ UNCHANGED <<shown, shape, enrollment, approval, trust, writes, bound, reserved, hooks, opened>>

Reserve(g) ==
  /\ decision = "observed"
  /\ bound \in {0, g} \/ Weak = "new-executor"
  /\ bound' = g /\ reserved' = reserved \cup {g}
  /\ UNCHANGED <<shown, shape, enrollment, approval, decision, placeholder, trust, writes, hooks, opened>>

Layout(g) ==
  /\ g = bound /\ g \notin {h[1] : h \in hooks} /\ ~placeholder
  /\ approval = Exact \/ (Weak = "stale-shape" /\ approval # 0)
  /\ Exact \in trust \/ (Weak = "stale-shape" /\ approval \in trust)
                      \/ (Weak = "ancestor" /\ 99 \in trust)
  /\ hooks' = hooks \cup {<<g, Exact, approval, trust>>}
  /\ UNCHANGED <<shown, shape, enrollment, approval, decision, placeholder, trust, writes, bound, reserved, opened>>

Open ==
  /\ \E h \in hooks : /\ h[1] = bound /\ h[2] = Exact /\ Exact \in trust
                      /\ opened' = opened \cup {h}
  /\ UNCHANGED <<shown, shape, enrollment, approval, decision, placeholder, trust, writes, bound, reserved, hooks>>

Next == Paint \/ Drift \/ Approve \/ Claim \/ Native \/ Clear \/ Observe \/ Refuse
     \/ (\E g \in {1, 2} : Reserve(g) \/ Layout(g)) \/ Open
Spec == Init /\ [][Next]_vars
BeforeWrite == placeholder \/ writes = 0 \/ decision = "unknown" \/ decision = "observed"
NativeConsent == writes = 0 \/ (approval # 0 /\ trust = {approval})
Once == writes <= 1 /\ Cardinality(reserved) <= 1
HookScope == \A h \in hooks : h[2] = h[3] /\ h[2] \in h[4]
OpenScope == opened \subseteq hooks
NoOpen == opened = {}
=================================================================
