# recovered family edges still address runtime instances

`internal/lifecycle/family.go` reads edges by the currently requested instance. the recovery slot changes instances at cold restore, while existing family edges still name the old instances and bindings. a valid new handle must not be treated as a new family root with no children. historical launch, reparent and close receipts must keep their exact original instance.

the [close fence model](../models/RecoveryFamilyFence.tla) checked 16 states. the weakened variant closes a successor as a leaf in three steps after the predecessor prepared a move, before the edge even exists. that fence prevents an unsafe close. it does not retarget the link.

move current membership, not operation receipts. store the child’s parent slot address and edge revision on the child slot. keep the existing parent-side edge index and key it by the parent slot and the child’s host, enrollment and slot id. during the offline conversion, admit an old edge only when both enrolled owners confirm the same frozen edge and endpoints. unresolved reciprocal evidence holds that component only. resolve each stable endpoint at its owner before close or reparent, freeze the exact current targets in the operation, and recheck their slot and edge revisions at prepare. a boot only replaces the current-instance pointer.

resolve when both local and remote edges store stable session addresses, while the current binding is resolved only for an operation. a pending endpoint remains in the family and fences dependent destructive operations. qualify a mixed recovered subtree, a pending child, repeated recovery, and delayed receipts for the old incarnation.

the current view can now follow settled same-host birth membership through two runtime replacements, using only the two endpoints proved open in the same read. a missing, disputed, moved or fenced endpoint leaves navigation unresolved. the original birth receipts stay instance-bound. a delayed subtree prepare and its abort now publish the view changes they cause. this read does not retarget close, reparent or cross-host family operations.
