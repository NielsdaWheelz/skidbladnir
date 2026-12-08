---------------------------- MODULE NewSessionForm ----------------------------
EXTENDS Naturals, Sequences

Fields == <<"machine", "profile", "interface", "directory", "group", "parent", "name", "paths">>
Chosen == {"machine", "profile", "interface", "directory", "group", "parent"}
Machines == {"mac", "remote"}
Profiles == {"codex", "agy", "terminal"}
Modes == {"managed", "native"}
Directories == {"~", "/mac", "/remote"}
Groups == {"none", "project"}
Parents == {"none", "session"}
Empty == ""
Known(m) == IF m = "mac" THEN "/mac" ELSE "/remote"
Supported(m, p) ==
    CASE p = "codex" -> Modes
      [] p = "agy" /\ m = "mac" -> {"managed"}
      [] p = "agy" -> {"native"}
      [] OTHER -> {}
Agent(f) == f.profile # "terminal"
Visible(f) == {Fields[i] : i \in 1..Len(Fields)} \ (IF Agent(f) THEN
               (IF f.profile = "codex" /\ f.interface = "managed" THEN {} ELSE {"paths"})
               ELSE {"interface", "paths"})
Fallback(m, p, mode) ==
    IF p = "terminal" THEN Empty
    ELSE IF mode \in Supported(m,p) THEN mode
    ELSE IF "managed" \in Supported(m,p) THEN "managed" ELSE "native"

VARIABLES values, focus, edit, accepted, inventory, revision, retained
vars == <<values, focus, edit, accepted, inventory, revision, retained>>
Idle == [text |-> Empty, pick |-> Empty, found |-> FALSE]
Init == /\ values = [machine |-> "mac", profile |-> "codex", interface |-> "managed",
                      directory |-> "/mac", group |-> "project", parent |-> "none",
                      name |-> Empty, paths |-> Empty]
        /\ focus \in {"directory", "interface", "profile"}
        /\ edit = Idle /\ accepted = FALSE
        /\ inventory \in {Profiles, Profiles \ {"codex"}}
        /\ revision = 0 /\ retained \in BOOLEAN

Offered == CASE focus = "machine" -> Machines
             [] focus = "profile" -> inventory
             [] focus = "interface" -> Supported(values.machine, values.profile)
             [] focus = "directory" -> {Known(values.machine), "~"}
             [] focus = "group" -> Groups
             [] focus = "parent" -> Parents
             [] OTHER -> {}
Matches(text, found) ==
    CASE text = Empty -> Offered \cup {values[focus]}
      [] text = "missing" -> IF focus = "directory" /\ found THEN {"/remote"} ELSE {}
      [] text = "known" /\ focus = "directory" ->
          {Known(values.machine)} \cup (IF found THEN {"/remote", "~"} ELSE {})
      [] OTHER -> Offered
Pick(text, found, prior) ==
    LET choices == Matches(text, found)
    IN IF prior \in choices THEN prior ELSE IF choices = {} THEN Empty ELSE
          CHOOSE value \in choices : TRUE

Type(text) == /\ focus \in Chosen /\ revision < 2
              /\ edit' = [text |-> text, pick |-> Pick(text, FALSE, Empty), found |-> FALSE]
              /\ revision' = revision + 1
              /\ UNCHANGED <<values, focus, accepted, inventory, retained>>
Move(choice) == /\ focus \in Chosen /\ choice \in Matches(edit.text, edit.found)
                /\ edit' = [edit EXCEPT !.pick = choice]
                /\ UNCHANGED <<values, focus, accepted, inventory, revision, retained>>
Write == /\ focus \in {"name", "paths"}
         /\ values' = [values EXCEPT ![focus] = IF @ = Empty THEN "written" ELSE Empty]
         /\ UNCHANGED <<focus, edit, accepted, inventory, revision, retained>>
Refresh(catalog) ==
    /\ inventory' = catalog
    /\ edit' = IF focus = "profile" /\ edit.pick # Empty /\ edit.pick \notin catalog
                    /\ (edit.text # Empty \/ edit.pick # values.profile)
                 THEN [edit EXCEPT !.pick = IF edit.text = Empty THEN values.profile
                        ELSE IF edit.text = "missing" THEN Empty ELSE
                             CHOOSE p \in catalog : TRUE]
                 ELSE edit
    /\ UNCHANGED <<values, focus, accepted, revision, retained>>

Reply(host, text, rev) ==
    /\ IF focus = "directory" /\ edit.text \in {"known", "missing"}
          /\ host = values.machine /\ text = edit.text /\ rev = revision
       THEN edit' = [edit EXCEPT !.found = TRUE, !.pick = Pick(text, TRUE, edit.pick)]
       ELSE UNCHANGED edit
    /\ UNCHANGED <<values, focus, accepted, inventory, revision, retained>>

Direct == IF edit.pick = Empty THEN values ELSE [values EXCEPT ![focus] = edit.pick]
Follow(f) == IF ~accepted /\ f.directory # values.directory
             THEN [f EXCEPT !.group = IF f.directory = Known(f.machine) THEN "project" ELSE "none"]
             ELSE f
Settled ==
    CASE focus = "machine" /\ Direct.machine # values.machine ->
            Follow([Direct EXCEPT !.directory = Known(Direct.machine)])
      [] focus = "directory" -> Follow(Direct)
      [] focus = "profile" /\ Direct.profile # values.profile ->
            [Direct EXCEPT !.interface = Fallback(Direct.machine, Direct.profile, values.interface)]
      [] OTHER -> Direct
Leave(to) ==
    /\ to \in Visible(Settled)
    /\ values' = Settled /\ focus' = to /\ edit' = Idle
    /\ accepted' = (accepted \/ focus = "group")
    /\ retained' = (retained /\ <<values.machine, values.profile, values.directory>> =
                                <<Settled.machine, Settled.profile, Settled.directory>>)
    /\ UNCHANGED <<inventory, revision>>
Next == Write \/ (\E t \in {"known", "missing", "all"} : Type(t))
     \/ (\E p \in Matches(edit.text, edit.found) : Move(p))
     \/ (\E c \in {Profiles, Profiles \ {"codex"}, Profiles \ {"agy"}} : Refresh(c))
     \/ (\E m \in Machines, t \in {"known", "missing"}, r \in 0..2 : Reply(m,t,r))
     \/ (\E f \in Visible(Settled) : Leave(f))
Spec == Init /\ [][Next]_vars

FormShape == /\ focus \in Visible(values)
             /\ values.machine \in Machines /\ values.profile \in Profiles
             /\ (Agent(values) => values.interface \in Modes)
             /\ (~Agent(values) => values.interface = Empty)
             /\ values.directory \in Directories /\ values.group \in Groups
             /\ values.parent \in Parents
             /\ values.name \in {Empty, "written"} /\ values.paths \in {Empty, "written"}
             /\ accepted \in BOOLEAN /\ retained \in BOOLEAN
NoOrphanText == (edit.text # Empty \/ edit.pick # Empty) => focus \in Chosen
Present == /\ (focus \in Chosen /\ edit.text = Empty) => values[focus] \in Matches(Empty, FALSE)
           /\ (edit.pick # Empty) => edit.pick \in Matches(edit.text, edit.found)
           /\ (focus \in Chosen /\ edit.text # Empty /\ edit.pick = Empty)
                => Matches(edit.text, edit.found) = {}
Inert == Direct = values => Settled = values
Dependents == CASE focus = "machine" -> {"directory", "group"}
                [] focus = "directory" -> {"group"}
                [] focus = "profile" -> {"interface"}
                [] OTHER -> {}
Downward == \A i \in 1..Len(Fields) :
                Fields[i] \notin ({focus} \cup Dependents)
                => Settled[Fields[i]] = values[Fields[i]]
GroupSticky == accepted /\ focus # "group" => Settled.group = values.group
RetainedExact == [][(retained /\ retained' =>
                   <<values.machine, values.profile, values.directory>> =
                   <<values'.machine, values'.profile, values'.directory>>)]_vars
Stale == [][(\A m \in Machines, t \in {"known", "missing"}, r \in 0..2 :
          (m # values.machine \/ t # edit.text \/ r # revision) /\ Reply(m,t,r)
          => UNCHANGED vars)]_vars
KnownPick == [][(edit' # edit /\ edit'.found /\ ~edit.found /\ edit.pick # Empty
                => edit'.pick = edit.pick)]_vars
=============================================================================
