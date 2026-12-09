# recovered family edges still address runtime instances

`internal/lifecycle/family.go` reads edges by the currently requested instance. the recovery slot changes instances at cold restore, while existing family edges still name the old instances and bindings. a valid new handle must not be treated as a new family root with no children. historical launch, reparent and close receipts must keep their exact original instance.

the [close fence model](../models/RecoveryFamilyFence.tla) checked 16 states. the weakened variant closes a successor as a leaf in three steps after the predecessor prepared a move, before the edge even exists. that fence prevents an unsafe close. it does not retarget the link.

resolve when both local and remote edges store stable session addresses, while the current binding is resolved only for an operation. a pending endpoint remains in the family and fences dependent destructive operations. qualify a mixed recovered subtree, a pending child, repeated recovery, and delayed receipts for the old incarnation.
