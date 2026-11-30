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

the signed linux v0.34.0 release (`94d1b9b`) passed startup and restore in
an unprivileged disposable qemu guest with its own systemd and tmux. fresh
state produced an empty format-2 store. with no store, a live child kept its
parent, and a child recovered solely from a saved recipe kept its parent
and previous identity. a seeded interrupted conversion kept the cleared
parent revision after the old promotion bit was gone. both prepared and
dispatching pre-cut fences refused two close requests with their original id.
all three pane processes survived those requests.

retirement still needs the remaining installation accounted for and replacement
startup to distinguish new state from interrupted conversion. preserve original
state for the signed v0.34.0 conversion path and keep pre-cut close fences
effective. the guest used synthetic state throughout.
