--------------------------- MODULE BrowserPrefix ----------------------------
CONSTANT Weak
VARIABLE s
vars == <<s>>
Keys == {"prefix", "cancel", "valid", "unknown"}
Init == s = [surface |-> "row", generation |-> FALSE, armed |-> "none",
             bound |-> FALSE, result |-> "none"]
Show(surface) ==
    s' = [s EXCEPT !.surface = surface, !.generation = ~@,
          !.armed = IF Weak = "retarget" THEN @ ELSE "none", !.result = "none"]
Press(k) ==
    /\ k \in Keys
    /\ s' = [s EXCEPT
         !.armed = IF s.armed = "none" /\ k = "prefix" THEN s.surface ELSE "none",
         !.bound = IF s.armed = "none" /\ k = "prefix" THEN s.generation ELSE @,
         !.result = CASE s.armed # "none" /\ k = "valid" -> "action"
                      [] s.armed = "native" /\ k = "prefix" -> "literal"
                      [] k = "unknown" /\ (s.armed = "none" \/ Weak = "replay") -> "ordinary"
                      [] s.armed = "none" /\ k = "valid" -> "ordinary"
                      [] OTHER -> "none"]
Next == (\E surface \in {"row", "native"}: Show(surface)) \/ (\E k \in Keys: Press(k))
Spec == Init /\ [][Next]_vars
NoPrefixRetarget == s.armed # "none" => s.armed = s.surface /\ s.bound = s.generation
NoUnknownReplay == [][s.armed # "none" => s'.result # "ordinary"]_vars
NeverLiteral == s.result # "literal"
=============================================================================
