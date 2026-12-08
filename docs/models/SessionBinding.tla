--------------------------- MODULE SessionBinding ---------------------------
EXTENDS Naturals
CONSTANT Weak
VARIABLES caller, intent, review, prefs, ceiling, writer, seen, plan, receipt, sent
v == <<caller, intent, review, prefs, ceiling, writer, seen, plan, receipt, sent>>
none == <<>>
Login(w) == IF w = 1 THEN "a" ELSE "b"
Scope(i) == IF i = "active" THEN "home" ELSE "subscriber"
Init == /\ caller \in {"owner", "job"} /\ intent \in {"active", "exact"}
        /\ review \in {0,1} /\ prefs = 1 /\ ceiling = 2 /\ writer = 1 /\ seen = 0
        /\ plan = none /\ receipt = none /\ sent = none
Update == /\ prefs = 1 /\ prefs' = 2
          /\ UNCHANGED <<caller,intent,review,ceiling,writer,seen,plan,receipt,sent>>
Tighten == /\ ceiling = 2 /\ ceiling' = 1
           /\ UNCHANGED <<caller,intent,review,prefs,writer,seen,plan,receipt,sent>>
Replace == /\ writer = 1 /\ writer' = 2
           /\ UNCHANGED <<caller,intent,review,prefs,ceiling,seen,plan,receipt,sent>>
Witness == /\ seen' = writer
           /\ UNCHANGED <<caller,intent,review,prefs,ceiling,writer,plan,receipt,sent>>
Expire == /\ seen # 0 /\ seen' = 0
          /\ UNCHANGED <<caller,intent,review,prefs,ceiling,writer,plan,receipt,sent>>
Resolve == /\ plan = none /\ (caller = "owner" \/ intent = "exact")
           /\ (review = 0 \/ review = prefs)
           /\ plan' = <<IF Weak = "infer" THEN
                        (IF review = 0 THEN "exact" ELSE "active") ELSE intent,prefs,ceiling>>
           /\ UNCHANGED <<caller,intent,review,prefs,ceiling,writer,seen,receipt,sent>>
Open == /\ plan # none /\ receipt = none
        /\ (Weak = "staleCeiling" \/ plan[3] <= ceiling)
        /\ (plan[1] = "active" \/
             (seen # 0 /\ Login(seen) = "a" /\ (Weak = "oldProof" \/ seen = writer)))
        /\ receipt' = <<writer, IF Weak = "reresolve" THEN prefs ELSE plan[2],
                        IF Weak = "staleLabel" \/ seen = writer THEN seen ELSE 0, Scope(plan[1]), ceiling>>
        /\ UNCHANGED <<caller,intent,review,prefs,ceiling,writer,seen,plan,sent>>
EffectAuthorized == (caller = "owner" /\ intent = "active") \/ (seen = writer /\ Login(writer) = "a")
Deliver == /\ receipt # none /\ sent = none
         /\ (Weak = "successor" \/ writer = receipt[1])
         /\ (Weak # "mixScopes" \/ receipt[4] = "subscriber")
         /\ (EffectAuthorized \/ Weak = "noProof")
         /\ sent' = <<writer,EffectAuthorized>>
         /\ UNCHANGED <<caller,intent,review,prefs,ceiling,writer,seen,plan,receipt>>
Next == Tighten \/ Update \/ Replace \/ Witness \/ Expire \/ Resolve \/ Open \/ Deliver
Spec == Init /\ [][Next]_v
IntentPreserved == plan # none => plan[1] = intent
ReviewedDefaults == plan # none => review = 0 \/ review = plan[2]
ExactSubscriber == receipt # none /\ intent = "exact" =>
                       receipt[3] = receipt[1] /\ Login(receipt[1]) = "a"
OwnerOnly == receipt # none /\ intent = "active" => caller = "owner"
FrozenSettings == receipt # none => receipt[2] = plan[2]
ExactReceiver == sent # none => receipt # none /\ sent[1] = receipt[1]
AuthorizedEffect == sent # none => sent[2]
LabelCurrent == receipt # none /\ receipt[3] # 0 => receipt[3] = receipt[1]
LaunchCeiling == receipt # none => plan[3] <= receipt[5]
CanOpen == plan # none /\ receipt = none /\ plan[3] <= ceiling /\
           (intent = "active" \/ (seen = writer /\ Login(writer) = "a")) => ENABLED Open
CanDeliver == receipt # none /\ sent = none /\ writer = receipt[1] /\ EffectAuthorized => ENABLED Deliver
=============================================================================
