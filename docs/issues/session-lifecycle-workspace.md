# recover a checkpoint that owns provider or family custody

the recovery transaction maps each physical pane in a checkpoint to its registered session and immutable instance. multiple session links can name the same window. a detached managed session has separate writer custody and keeps its own incarnation. the native workspace reconstruction leaves that worker alone.

a window with both ended and surviving panes cannot use its original layout verbatim. a pane-backed provider recipe requires positive local and provider writer succession. a current family edge still refers to the predecessor instance. those cases hold before creating a new workspace. the isolated two-session, two-pane journey preserves the shared window exactly once and rejects reconstruction after one pane ends. see `~/.local/state/dev-server/evidence/skid-lifecycle-authority-v2/workspace-green`.

close after observing one real linked restore beside a surviving managed worker, with exact registered successor panes and intact worker epoch. a pane-backed provider may restart only after its old writer custody is affirmatively settled. demonstrate a mixed ended/live window without resurrecting the ended pane and preserve any affected family on both owners.
