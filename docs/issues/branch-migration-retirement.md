# retiring the branch store converter

the v0.34.0 converter can still be needed on an enrolled computer. earlier
releases created branch stores lazily. a missing store and marker can therefore
belong to an installation with a live parent relationship or a saved recovery
recipe. treating that state as a fresh installation could discard the relationship.

on 2026-11-30 utc, macbook, desktop and the hub had both format-2 markers,
readable branch stores, no staged conversion, and current checkpoints saved
after gateway startup. the hub's notification store was independently at format 2.
huawei remained on the hub roster. ssh timed out before its state could be read.
a binary advertising branch protocol 2 can still have failed startup recovery.

retire the converter once the remaining installation is accounted for and a
fresh install can be distinguished from an interrupted conversion. exercise
both cases through startup. an older installation must retain a path through
the signed v0.34.0 converter with its original state intact. any persisted
pre-cut close fence must continue to block a repeated effect.
