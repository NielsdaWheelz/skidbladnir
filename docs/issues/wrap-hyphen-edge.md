# A hyphen at a line's edge wraps badly

Problem: `ansi.Wrap` (x/ansi v0.11.8) keeps a hyphen with a word that already
fills the line. `wrapped` (`internal/sessionui/view.go`) hard-wraps the
overflow, so the width holds and every character is drawn, but the result
reads oddly: a word ending in a hyphen at the exact edge leaves `-` alone on
the next line, and after such a break the following line keeps its leading
space.

Impact: cosmetic, in questions, close dialogs and notices that name a session
whose name puts a hyphen at the line's edge. Nothing is cut and nothing is
refused.

Evidence: in the 28-column rail, `x` on a session named `dmv-` draws
`interrupt and close dmv` / `-` / `on studio?`. `s` on
`rehearsal_reconciliation-reconciliation_memory-x` ends with ` on studio?`,
one cell in.

Resolved when: such a word moves whole to the next line, or breaks before its
hyphen, and no wrapped line starts with a space the text did not have. Fix it
in the library or its call; do not write a second wrapper.
