# Commit, push and pull-request buttons need their own spec

## Problem

The right sidebar reads git and makes no git write of its own. The owner asked for
more: "buttons to commit/pr/push would also be nice, so i don't have to ask the
agent or hop out of the session." They would be skid's first git effects, so they
were left out of the right sidebar and owe a spec of their own. The pull-request
line, which says whether a branch's pull request merged, waits with them.

## Impact

To commit, push or open a pull request the owner still asks the agent or leaves
the session. In a repository that squash-merges, a merged branch reads
`n not in main` until it is deleted: a squash merge puts new commits on the default
branch, so `rev-list --count origin/HEAD..HEAD` still counts the branch's own. The
pull-request line cures that error.

## Evidence

- The owner's rulings of 2026-11-27 asked for "one commit/push/pr button" beside
  the branch and the diff.
- Of eighteen repositories cloned on one of his computers, one squash-merges.
- In scratch, a plain `git status` beside a concurrent `git add` made 68 of 300 adds
  fail on `index.lock`. Inferred, not run: a commit from skid beside a working
  agent races the agent's git the same way.

## Open choices

- One button or three verbs. He asked for one button. One button hides which of
  commit, push and pull request ran when the second fails; three verbs each say
  what they do, and each can sit beside the count it empties.
- Who writes the commit message: the owner in a draft, or the agent in the session.
- Where the pull-request line comes from. Git does not know it; a forge's API or
  `gh` adds a network read and a credential skid does not hold today.
- What a lost write means. A push or pull request whose answer is lost may have
  happened, so it is `unknown` and never repeated, as every other skid write.

## Resolved when

The owner rules on the open choices in a spec, and the buttons and the pull-request
line ship with their acceptance; or he strikes them.
