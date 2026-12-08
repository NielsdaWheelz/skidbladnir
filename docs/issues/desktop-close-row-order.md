# keep a closed lifetime out of late desktop inventory

at `8af510ab`, a confirmed lifecycle close removes the selected target locally and returns before fencing outstanding inventory and context reads. a pre-close page at the last seen revision can still pass the revision check before the watch advances. a pending context enrichment can also replace the entire row set it captured. either can briefly restore the removed row. [receipt projection](../../internal/sessionui/branch.go) · [inventory and context admission](../../internal/sessionui/inventory.go)

the december 8 macbook model `CloseDisplay` reproduces the old-page race and a separate failure when a late receipt removes a successor by display slot. it checks one host epoch, two lifetimes and one delayed page. the rendered desktop interleaving remains unverified.

resolve by holding a page and a context response from before close. deliver the successful receipt, then each old response before the watch advances. verify that the closed lifetime stays absent in every frame. then publish its successor before redelivering the original receipt and verify that the successor remains visible. an observation proving only that the lifetime ended must keep the command outcome uncertain. macbook evidence is under `~/.local/state/dev-server/evidence/skid-close-design-qDFTzvN8/verified`.
