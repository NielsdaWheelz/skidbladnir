----------------------- MODULE StoppedManagedCutover -----------------------
CONSTANT RequireFences

VARIABLES intake, writer, archive, oldFence, inputFence, writerFence, published, active
vars == <<intake, writer, archive, oldFence, inputFence, writerFence, published, active>>

Init == /\ intake = TRUE /\ writer = TRUE
        /\ archive = FALSE /\ oldFence = FALSE /\ inputFence = FALSE /\ writerFence = FALSE
        /\ published = FALSE /\ active = FALSE

StopWriter == /\ writer /\ writer' = FALSE
              /\ UNCHANGED <<intake, archive, oldFence, inputFence, writerFence, published, active>>
StopIntake == /\ intake /\ intake' = FALSE
              /\ UNCHANGED <<writer, archive, oldFence, inputFence, writerFence, published, active>>
Archive == /\ ~intake /\ ~writer /\ ~archive /\ archive' = TRUE
           /\ UNCHANGED <<intake, writer, oldFence, inputFence, writerFence, published, active>>
FenceOld == /\ archive /\ ~oldFence /\ oldFence' = TRUE
            /\ UNCHANGED <<intake, writer, archive, inputFence, writerFence, published, active>>
FreezeInputs == /\ oldFence /\ ~inputFence /\ inputFence' = TRUE
                /\ UNCHANGED <<intake, writer, archive, oldFence, writerFence, published, active>>
FreezeWriter == /\ oldFence /\ ~writerFence /\ writerFence' = TRUE
                /\ UNCHANGED <<intake, writer, archive, oldFence, inputFence, published, active>>
Publish == /\ oldFence /\ ~published /\ (~RequireFences \/ (inputFence /\ writerFence))
           /\ published' = TRUE
           /\ UNCHANGED <<intake, writer, archive, oldFence, inputFence, writerFence, active>>
Activate == /\ published /\ ~active /\ active' = TRUE
            /\ UNCHANGED <<intake, writer, archive, oldFence, inputFence, writerFence, published>>

(* Any failure can retry from the current durable state. Only the operator can
   reopen old intake before the handle fence, invalidating the frozen sample. *)
RetryOld == /\ ~intake /\ ~oldFence /\ intake' = TRUE /\ archive' = FALSE
            /\ UNCHANGED <<writer, oldFence, inputFence, writerFence, published, active>>

Next == StopWriter \/ StopIntake \/ Archive \/ FenceOld \/ FreezeInputs \/ FreezeWriter \/ Publish \/ Activate \/ RetryOld
Spec == Init /\ [][Next]_vars

NoLivePredecessorAtPublication == published => ~intake /\ ~writer /\ oldFence
PreservedBeforePublication == published => archive
NoReplaySource == published => inputFence /\ writerFence
NoUnpublishedIntake == active => published
=============================================================================
