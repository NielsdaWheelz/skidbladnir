---- MODULE NewSessionForm ----
EXTENDS Naturals, FiniteSets
CONSTANT Weak
VARIABLES form, parked, rev, read, seen, consent, sent
vars == <<form, parked, rev, read, seen, consent, sent>>
Roots == {"source", "extra"}
InitForm == [host |-> "near", profile |-> "claude", mode |-> "managed",
             place |-> "path", group |-> "default", sticky |-> FALSE, extra |-> FALSE]
NoRead == [rev |-> 0, roots |-> {}]
Required(f) == IF f.profile # "claude" \/ f.mode # "managed" THEN {}
               ELSE IF f.extra THEN Roots ELSE {"source"}
Init == /\ form = InitForm /\ parked = FALSE /\ rev = 1
        /\ read = NoRead /\ seen = NoRead /\ consent = NoRead /\ sent = NoRead
Changes == {"remote", "terminal", "native", "scratch", "worktree", "typed", "extra", "group"}
WithPlace(f, p) == [f EXCEPT !.place = p,
    !.group = IF f.sticky /\ Weak # "overwrite" THEN @ ELSE "derived"]
Edited(f, edit) == CASE edit = "remote" -> [WithPlace(f, "path") EXCEPT !.host = "remote"]
                     [] edit = "terminal" -> [f EXCEPT !.profile = "terminal", !.mode = "none",
                         !.place = "path", !.extra = IF Weak = "hidden" THEN @ ELSE FALSE]
                     [] edit = "native" -> [f EXCEPT !.mode = "native",
                         !.extra = IF Weak = "hidden" THEN @ ELSE FALSE]
                     [] edit = "group" -> [f EXCEPT !.group = "explicit", !.sticky = TRUE]
                     [] edit = "extra" -> [f EXCEPT !.extra = TRUE]
                     [] OTHER -> WithPlace(f, edit)
Allowed(edit) == /\ (edit \in {"native", "scratch", "worktree"} => form.profile # "terminal")
                 /\ (edit = "extra" => Required(form) # {})
Bind(f) == <<f.host, f.profile, f.mode, f.place, f.extra>>
Set(f) == /\ form' = f
          /\ IF Bind(f) # Bind(form)
             THEN /\ rev < 3 /\ rev' = rev + 1
                  /\ seen' = IF Weak = "trust-sticky" THEN seen ELSE NoRead
                  /\ consent' = IF Weak = "trust-sticky" THEN consent ELSE NoRead
             ELSE UNCHANGED <<rev, seen, consent>>
Edit(e) == /\ ~parked /\ sent = NoRead /\ Allowed(e) /\ Set(Edited(form, e))
           /\ UNCHANGED <<parked, read, sent>>
Park == /\ ~parked /\ sent = NoRead /\ parked' = TRUE
        /\ UNCHANGED <<form, rev, read, seen, consent, sent>>
Leave(select) == /\ parked /\ parked' = FALSE
                 /\ Set(IF select THEN Edited(form, "typed") ELSE form)
                 /\ UNCHANGED <<read, sent>>
Inspect == /\ ~parked /\ Required(form) # {} /\ sent = NoRead
           /\ read' = [rev |-> rev, roots |-> Required(form)]
           /\ UNCHANGED <<form, parked, rev, seen, consent, sent>>
Reply == /\ ~parked /\ read # NoRead /\ (read.rev = rev \/ Weak = "stale")
         /\ seen' = read
         /\ UNCHANGED <<form, parked, rev, read, consent, sent>>
Approve(root) == /\ ~parked /\ sent = NoRead /\ root \in seen.roots
                 /\ seen.rev = rev
                 /\ consent' = [rev |-> rev, roots |-> consent.roots \cup {root}]
                 /\ UNCHANGED <<form, parked, rev, read, seen, sent>>
Submit == /\ ~parked /\ sent = NoRead
          /\ (Required(form) = {} \/ Weak = "early" \/
              (Weak = "stale" /\ seen # NoRead /\ seen.rev # rev) \/
              (seen.rev = rev /\ consent.rev = rev /\ Required(form) \subseteq consent.roots))
          /\ sent' = IF Weak = "stale" /\ seen # NoRead /\ seen.rev # rev
                     THEN seen ELSE [rev |-> rev, roots |-> consent.roots]
          /\ UNCHANGED <<form, parked, rev, read, seen, consent>>
Next == (\E e \in Changes : Edit(e)) \/ Park \/ (\E s \in BOOLEAN : Leave(s))
        \/ Inspect \/ Reply \/ (\E r \in Roots : Approve(r)) \/ Submit
Spec == Init /\ [][Next]_vars
Sticky == form.sticky => form.group = "explicit"
HiddenInert == Required(form) = {} => ~form.extra
TrustCurrent == (seen = NoRead \/ seen.rev = rev) /\ (consent = NoRead \/ consent.rev = rev)
TrustBeforeLaunch == [][(Submit => Required(form) = {} \/
                     (sent'.rev = rev /\ Required(form) \subseteq sent'.roots))]_vars
Parking == [][(~parked /\ parked' => UNCHANGED form) /\
              (parked /\ parked' => UNCHANGED form) /\
              (parked /\ ~parked' => form' \in {form, Edited(form, "typed")})]_vars
NeverApproved == consent.roots # Roots
====
