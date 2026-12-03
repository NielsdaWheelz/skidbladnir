# interrupted prompt restore may leave two copies

if a terminal reader exits after the host applies a restore but before the reader removes its private stash entry, the restored draft and the entry can both remain. reopening another reader can recover the entry. check the original draft before restoring again. sending still requires a separate user action.

the joined terminal rehearsal covered two active readers, conflict before application, and a lost clear receipt followed by a newer edit. the process-exit window between local acknowledgement and stash removal was identified in review. closing that window requires reconciling the original edit receipt and stash ownership across reader restart. a regression proof would kill the reader at that boundary and verify that a second restore can neither duplicate nor lose the prompt or its files.
