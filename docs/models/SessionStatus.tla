---------------------------- MODULE SessionStatus ----------------------------
EXTENDS Naturals, FiniteSets

CONSTANT Weak
VARIABLES owner, next, pending, reading, revision, wake, phase, ready, evidence, waited

vars == <<owner, next, pending, reading, revision, wake, phase, ready, evidence, waited>>
Samples == {
    [activity |-> "unknown", interaction |-> "unknown", notice |-> FALSE],
    [activity |-> "idle",    interaction |-> "none",    notice |-> FALSE],
    [activity |-> "idle",    interaction |-> "unknown", notice |-> FALSE],
    [activity |-> "idle",    interaction |-> "none",    notice |-> TRUE],
    [activity |-> "working", interaction |-> "none",    notice |-> FALSE],
    [activity |-> "unknown", interaction |-> "request", notice |-> FALSE],
    [activity |-> "unknown", interaction |-> "menu",    notice |-> FALSE]
}
Missing == [owner |-> 0, id |-> 0, fact |-> [activity |-> "unknown", interaction |-> "unknown", notice |-> FALSE]]
Request(f) == f.interaction = "request"
Work(f) == f.activity = "working" \/ Request(f)
Clean(f) == f.activity = "idle" /\ f.interaction = "none" /\ ~f.notice

Init ==
    /\ owner = 1 /\ next = 1 /\ pending = {}
    /\ reading = Missing /\ revision = 0 /\ wake = 0
    /\ phase = "quiet" /\ ready = 0 /\ evidence = FALSE /\ waited = Missing

Begin ==
    /\ next <= 3
    /\ \E f \in Samples:
          /\ pending' = pending \cup {[owner |-> owner, id |-> next, fact |-> f]}
          /\ next' = next + 1
    /\ UNCHANGED <<owner, reading, revision, wake, phase, ready, evidence, waited>>

Replace ==
    /\ owner < 2
    /\ owner' = owner + 1
    /\ reading' = Missing /\ phase' = "quiet" /\ ready' = 0 /\ evidence' = FALSE
    /\ revision' = revision + 1 /\ wake' = revision'
    /\ UNCHANGED <<pending, next, waited>>

Reply ==
    \E r \in pending:
      /\ pending' = pending \ {r}
      /\ IF (Weak = "owner" \/ r.owner = owner) /\ (Weak = "order" \/ r.id > reading.id)
            THEN /\ revision' = revision + 1
                 /\ reading' = IF Weak = "wake" THEN reading ELSE r
                 /\ wake' = revision'
                 /\ evidence' = (evidence \/ Work(r.fact))
                 /\ IF Work(r.fact)
                       THEN /\ phase' = "armed" /\ ready' = 0
                       ELSE IF (Clean(r.fact) \/ (Weak = "idle" /\ r.fact.activity = "idle"))
                               /\ (phase = "armed" \/ (Weak = "initial" /\ phase = "quiet"))
                               THEN /\ phase' = "ready" /\ ready' = revision'
                               ELSE UNCHANGED <<phase, ready>>
            ELSE UNCHANGED <<reading, revision, wake, phase, ready, evidence>>
      /\ UNCHANGED <<owner, next, waited>>

Wait ==
    /\ reading # Missing
    /\ LET matches == IF Weak = "menu" THEN reading.fact.interaction # "none" ELSE Request(reading.fact)
       IN waited' = IF matches THEN reading ELSE Missing
    /\ UNCHANGED <<owner, next, pending, reading, revision, wake, phase, ready, evidence>>

Next == Begin \/ Replace \/ Reply \/ Wait
Spec == Init /\ [][Next]_vars

ExactOwner == reading = Missing \/ reading.owner = owner
ReadyAfterWork == (ready # 0) => evidence
OnlyRequestMatches == (waited # Missing) => Request(waited.fact)
Ordered == [][(reading' # Missing /\ reading # Missing) => reading'.id >= reading.id]_vars
WakeAfterPublication == [][(wake' # wake) => (reading' # reading \/ owner' # owner)]_vars
CleanReady == [][(ready' > ready) => Clean(reading'.fact)]_vars
StableEpisode == [][(ready # 0 /\ owner' = owner /\ ~Work(reading'.fact)) => ready' = ready]_vars
==============================================================================
