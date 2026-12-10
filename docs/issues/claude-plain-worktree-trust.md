# claude trust for a new plain worktree layout

a non-git project can collect several git worktrees under a generated plain
working directory. claude requires native trust for that actual directory as
well as the main checkout of every member. the bar can verify an existing
grant inherited by the generated directory, but cannot offer a new grant for
it. it must not ask to trust the broader skid worktree directory.

the final directory contains the host's executor generation, which launch
admission creates after approval would have to finish. the draft id is
already known, but is not the executor generation. an otherwise approved
plain project therefore refuses before its create command or submodule work
when the output directory lacks existing native trust.

to reproduce, use a private claude account and a non-git project folder with
one committed git repository. approve the source and repository, but not
the generated output ancestor. choose new worktree. the host must refuse
without running an approved project create command. a separate control with
existing native trust inherited by the output must reach that command.

resolve by exposing an exact output directory the host can bind to the draft
before approval without weakening executor ownership. verify that a fresh
plain layout launches only after approval of that exact directory and every
member, stale or different destinations refuse, and no approval widens to a
parent or runs hooks early.
