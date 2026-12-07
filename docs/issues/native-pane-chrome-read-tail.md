# native resume after a chrome read needs exact tail ownership

native pane navigation keeps the stage reader and its unread bytes mounted. a
sidebar form or browser mouse press can temporarily give the rail physical
input. the model restores the stage after the form or paired gesture finishes.

if the rail decoder has already acquired the next native resume gesture and its
text in one batch, restoring stage focus cannot move those buffered bytes. the
text can disappear even though returning to the same ready pane should type
immediately. the managed cold-entry issue shares the library boundary that
hides tty read ownership. [managed ingress](managed-pane-ingress-fence.md)

reproduce at 162 columns or wider. yield a native shell, open a local sidebar
form, and deliver its cancellation, a return to work and a text marker in one
seat write. record the actual rail and stage recipients, then repeat after a
chrome click. the stage must receive the marker exactly once with no modal or
navigation key reaching it. retain the ordinary held-mouse and modal behavior.
