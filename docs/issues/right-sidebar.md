# right sidebar

status: implemented in `feat/right-sidebar`. release and the owner's terminal
review are open.

the mockup and rollout below record the original one-button design. the
checkout footer now offers `commit` on the left and `push` on the right.
push publishes existing commits while the worktree has edits. the current
checkout contract and sidebar layout live in [architecture](../architecture.md#checkouts).
The [session family plan](session-family-sidebar.md) records direct navigation
from the shown session.

## problem

the owner, 2026-11-29, of the [right sidebar](../architecture.md#browser) shipped
in v0.33.0: "i like the general idea, the content -- aiming for t3 parity -- but
it's just hideous, overwhelming".

measured on real frames of that release:

- about 30 rows of text at one indent and one weight. nothing leads.
- six kinds of line say nothing: `nothing uncommitted`, `nothing to push`,
  `not shared`, `all in main`, `no fetch recorded`, `editor not set`.
- it repeats the rail: the name and machine, and parent and children.
- its four counts are four points on one road, printed as four unrelated
  sentences. `5 not in main` counts the `3 to push` a second time.
- the files stand seven rows below the count they explain, with no sizes.
- while the session has the keys every ink turns quiet, so the pane is one grey
  exactly when it is looked at. a merge conflict is one grey `U`.
- it makes no git write. to commit, push or pull he asks the agent or leaves.

t3 code, the stated target, replaced its git panel in october 2026 with a small
card: the branch, one line for the size of the change, one button whose label
is the next step, one pull-request line.

## the pane

the pane shows the work this session has made that is not yet in the default
branch, standing on a line that names that branch. a normal day, 32 by 44:

```
 feat/quota-refresh                 the branch, bold

   ~/code/skiff-quota               the folder; underlined when a click opens the editor
   worktree of skiff                only when true
   shared with                      only when true; each sharer with its
 ▸ hover-review                     status sign, drawn as the rail draws it
 · docs-sweep

             (empty)

 uncommitted 12      +432  −197     files not committed; lines added and removed
 M go.sum              +3   −14
 M side.go            +88    −9
 A window.go         +112
 D quota_legacy.go         −140     a deleted file's name is struck through
 N usage/
   … 7 more

 committed 3                        commits only on this computer
   refresh the quota band when…
   read the claude usage window
   test the window reader

 pushed 2                           commits on the remote branch, not in main
   move the quota rule to docs
   sketch the quota refresh
 ─ main ───────────────────────     the main line
 → commit, push                     the one button
```

a clean checkout is the branch, the folder and the main line.

rules:

1. a section with nothing in it is absent. no line says "nothing".
2. the sections are `uncommitted`, `committed`, `pushed`, in that order, then the
   main line. they do not overlap, so their counts add up. each heading stands
   directly over what it counts.
3. the work rests on the bottom. the main line is on the last row but one, the
   row of the rail's own foot rule. the button is on the last row. the empty
   space is between the folder block and the sections.
4. ink means "only on this computer": file names and `committed` subjects.
   `pushed` subjects are quiet. bold is the branch and the three headings. the
   heading's totals are ink; codes and each file's sizes are quiet.
5. colour is rationed. ember, bold, on `U` and on a count of conflicts. a
   sharer's sign keeps its own colour. no green or red on `+` and `−`.
6. the pane never dims. it never has the keys, so who has them says nothing
   about it.
7. width stays 32: a blank, the sign cell, a blank, 28 cells of text, a blank.

details:

- **title.** the branch. detached: the seven hex digits, bold, then `no branch`
  quiet. during a rebase, merge, cherry-pick or revert the quiet word is
  `rebasing`, `merging`, `cherry-picking` or `reverting`. outside git the title
  is the folder and there is no folder row. not read: `—`, quiet.
- **folder.** `~` for the host's home, cut from the left as today. ink and
  underlined when the session is on this computer and `editor` is set; a click
  on it runs the editor as today. otherwise quiet with no underline; on another
  machine it reads `machine:~/folder`.
- **sharers.** one quiet row `shared with`, then one row per sharer: its status
  sign in the sign cell, its name in ink. a click goes to that session, as
  today. more than three sharers, or a short pane: one row,
  `shared with 5 sessions`.
- **files.** the code in the sign cell, then the file's own name, then the
  sizes right-aligned in two columns. the directory is shown only when two
  listed names are the same. at most 12 rows, then `… n more`.
- **subjects.** at most 5 per section, then `… n more`. cut with `…`.
- **a fact about the remote** stands on its own row under the last `committed`
  row, quiet, right-aligned: `2 to pull`, `no remote branch`,
  `remote branch gone`, `3 old copies on origin`.
- **the main line** shows the default branch's name in ink. when the default is
  unknown it reads `default branch unknown`. outside git: `not in git`. not read: `—`.
  a failed read: the host's sentence. a row the browser does not ask:
  `ssh or mosh connection`, `machine unavailable`.
- **a short pane** gives up, in order: the empty space; sharers' names; the
  worktree row; file rows beyond 5 and subjects beyond 3; the remaining file
  rows and subjects; the blank rows between sections; the folder. the title,
  the headings, the main line and the button go last.
- **no colour.** styles are stripped as today. position still orders the pane.

what leaves the pane, ruled 2026-11-30: the session's name and machine; parent
and children; the `open in editor` row; every "nothing" line; `n not in main`,
now the sum of two sections. the cost: a picture of the pane alone no longer
says whose it is, and a child session is found in the rail.

## what the host reads

the [checkout](../architecture.md#checkouts) document gains members. all are
optional and additive, so no install order is needed.

| member of `repository` | meaning |
| --- | --- |
| `upstream.name` | the remote branch, as `status` prints it |
| `remoteGone` | a remote branch is configured and its ref is absent |
| `conflicts` | unmerged records, counted over the whole status stream |
| `operation` | `rebase`, `merge`, `cherry-pick` or `revert`, in progress |
| `shallow` | the clone is shallow; `pushed` is not asked |
| `committed{count, subjects}` | commits on `HEAD`, on neither the remote branch nor the default branch |
| `pushed{count, subjects}` | commits on the remote branch, not on the default branch |
| `oldCopies` | every commit to pull is a copy of one to push, as after a rebase |
| `files[].added`, `files[].removed` | lines, beside `code`, `path`, `from` |
| `added`, `removed` | the totals over every changed record |

how:

- `committed` is `git log HEAD --not <remote branch> <origin/HEAD>`. `pushed`
  is `git log <merge-base --all HEAD @{u}> --not <origin/HEAD>`. each is read as
  a stream that counts every commit and keeps the first 20 subjects, so a count
  and its subjects come from one walk. a ref that does not exist is left out;
  with neither, `committed` is absent.
- the counts are never subtracted from each other. `not in main − to push` is
  wrong after the default branch is merged into a pushed branch: in a scratch
  repository it read `to push 11, pushed 0` where the truth was 1 and 3.
- `upstream.name` and `remoteGone` come from the `# branch.upstream` header,
  which `status` already prints. `conflicts` counts `u` records as they pass,
  because git lists them after the ordinary records and the list stops at 32.
- `operation` is a `stat` of `rebase-merge`, `rebase-apply`, `MERGE_HEAD`,
  `CHERRY_PICK_HEAD` and `REVERT_HEAD` in the git folder. `shallow` is one more
  line from the first `rev-parse`.
- `oldCopies` is `git rev-list --count --left-right --cherry-mark HEAD...@{u}`,
  run only when there are commits both to push and to pull. it prints three
  numbers. when the second is 0, every commit to pull is a copy, and
  `oldCopies` is `upstream.behind`. on a rebased scratch branch it printed
  `1 0 6` beside `+4 -3`. the old copies are not in `pushed`: that section
  holds only remote commits this branch still contains.
- sizes are `git diff --numstat -z HEAD`, read as a stream. an untracked file is
  counted by reading it, only when it is a regular file of at most 1 MiB. a
  binary file, a file in conflict, a submodule and a repository with no commit
  have no sizes. the totals are absent when a changed record beyond the list
  could not be counted.
- sizes run last, on what is left of the 3 s. when they run out of time the
  read still answers, without sizes.
- a read grows from at most twelve git processes to at most seventeen.
- the row a diff is opened for is still `{code, path, from}`. sizes are not
  part of it.

`default.ahead` stays on the wire and is no longer drawn.

## clicks and keys

| where | what happens | when |
| --- | --- | --- |
| the folder | opens it in the editor; `e` from the rail does the same | step 1 |
| a sharer | goes to that session | step 1 |
| a file row | that file's diff in the passage reader, as today | step 1 |
| the branch | copies its name | step 3 |
| the button | the host runs the step its label names | steps 4 to 6 |
| a heading, a subject, `n to pull` | opens that section, commit or range | step 7 |

- the whole row is the target, from the sign cell to the last text cell.
- `e` is refused with the old rows' words: `editor not set`,
  `no editor for other machines`.
- from step 3 a press fills the row, the release acts, and dragging away
  cancels. the answer to a click is written on the pane's last row, not in the
  rail's caption.
- a press must not eat its own click. today a frame sent between press and
  release refuses the click, and the fill is such a frame. so a frame's number
  counts its controls, not its bytes: a repaint that moves no control keeps the
  number. the compositor wakes the rail on a press and publishes the pressed
  cell.

## the original button

ruled 2026-11-30: skid runs git itself, and the commit message comes from a
model call, as t3 does. only `resolve` goes to the agent.

the host decides the next step and says it in the report as `next`, a list of
words. the client draws it as the label and sends it back. first match:

| state | `next` | label |
| --- | --- | --- |
| a file is in conflict | `resolve` | `resolve 1 conflict` |
| commits to push and commits to pull | none | |
| commits to pull, nothing else | `pull` | `pull` |
| uncommitted files and commits to pull | `commit` | `commit` |
| uncommitted files | `commit`, `push` | `commit, push` |
| commits to push | `push` | `push` |
| nothing left, or old copies on the remote | none | |

a session with no agent profile never gets `commit` or `resolve`. a client that
meets a word it does not know draws no button, so `pr` can be added later.

**starting.** `POST /v1/sessions/{tmuxId}/checkout/steps {identityToken, paneId,
worktree, branch, steps}`, admitted as the checkout read is. the host reads
the checkout again. a changed worktree, branch or `next` answers
`CheckoutChanged` without starting git. if
a run is in flight in that checkout it answers `CheckoutBusy`. otherwise it
starts the run and answers at once.

**following.** the checkout report carries `running{step, since}` while a run
is in flight and `last{at, steps, failed?{step, line}}` after it. the client
reads once a second while `running` is present and draws the last row from the
report: `writing the message…`, `committing…`, `pushing…`, `pulling…`, then
`committed, pushed 14:02`, or the failed step and git's own last line. the
proof is the pane itself: the files leave `uncommitted` and the new subject
stands under `pushed`.

**a lost answer.** if the start's answer is lost, the next read says whether a
run is in flight. a host that restarts mid-run forgets it; the row then reads
`unknown`, and the client never sends the step again by itself.

**commit**, t3's recipe (read in its source at `9534251`):

1. copy the index to a throwaway file and run `git add -A` there, so the real
   index is untouched while the message is written.
2. from that copy read `git diff --cached --name-status` and
   `--patch --minimal`, cut to 6,000 and 40,000 characters. read the branch's
   last ten commit messages whole.
3. run the session's own tool, with its own account, small model, no tools, a
   json schema for `{subject, body}`, the prompt on stdin, in the checkout's
   folder. claude: `claude -p --output-format json --json-schema … --model
   claude-haiku-5-5 --tools "" --no-session-persistence --strict-mcp-config
   --disable-slash-commands --permission-mode dontAsk`, hooks off, under the
   profile's `CLAUDE_CONFIG_DIR`. codex: `codex exec --ephemeral -s read-only
   -c model_reasoning_effort="low" --output-schema … --output-last-message …`
   under its `CODEX_HOME`.
4. run `git add -A` on the real index and `git commit -m <subject>`, with
   `-m <body>` when the body is not empty. hooks run.

the prompt, the owner's wording, not to be embellished:

```
You write the commit message for the staged change below.
Say what was changed and why.
Follow the pattern of this repository's previous commit messages, shown
below.
Write slowly and briefly, in simple language, not jargon.
Return a JSON object with keys: subject, body.
```

then the previous messages, the branch, the file list and the patch. skid sets
no format of its own: no length cut, no "imperative", no ban on a body. his
words: "we're not trying to define what a user's commit messages look like".
the model gets the change alone, not the session's screen.

**push** is `git push`, or `git push -u origin <branch>` when the branch has no
remote branch. **pull** is `git pull --ff-only`. both run with the checkout
read's environment plus `ssh -o BatchMode=yes`, so a missing key fails instead
of waiting for a terminal that is not there.

**resolve** is the client's: it sends `resolve the merge conflicts in this
checkout.` through the terminal `send` operation, which already refuses a
dialog, a draft or an unread screen. the row reads `asked claude 14:02` until
that session's next turn ends.

**limits.** the message 180 s and the commit 10 minutes, as t3; push and pull
60 s each. a step that passes its limit is killed with its process group and
reported as failed.

what this gives up against asking the agent, accepted by the owner:

- the message can say why only as far as the change shows it.
- nobody judges which files belong. what `git add -A` takes goes in.
- skid commits what is on disk at that second, half an edit included.
- work written while the model writes goes into the commit undescribed.
- in a shared checkout the commit takes every sharer's edits.
- skid's `add` and `commit` hold the index lock for a moment. if the agent's
  own git lands on that moment, one of the two fails once with git's line.

## evidence

- dry-run push, 2026-11-30, from each gateway's own environment
  (`git push --dry-run` to a branch that does not exist, `gh auth status`;
  nothing changed). macbook and dev-server pass and `gh` is logged in; their
  keys have no passphrase, so `HOME` is enough. desktop fails: it has no key for
  github and no `gh` login. huawei was offline. `git`, `gh`, `claude` and `codex`
  are on the gateway's `PATH` on all three reachable hosts.
- one model call, 2026-11-30, macbook, from the gateway's environment, t3's
  flags and an earlier prompt, on a made-up change of three files: 4.8 s, about
  9,900 tokens in and 562 out. the subject:
  `treat an expired quota window as fully available`.
- on tmux 3.8: a popup takes every click outside it; a pane with no process
  cannot see the pointer move, so there is no hover; mosh drops faint,
  strikethrough and underline colour.
- in scratch, a plain `git status` beside a running `git add` made 68 of 300
  adds fail on `index.lock`. a commit beside a working agent was never run.
- pictures of every state: `./run.sh tour` in
  `~/Documents/code/right-sidebar-scratch` on macbook, with `design.md` and the
  study behind it. that folder is not in this repository.

## plan

each step is one pull request and ships alone. steps 1 to 3 are the "step 1"
the owner approved.

1. **the pane.** the host's new members except sizes. the new frame, bottom
   first. the pane never dims. whole-row targets. `e`. the folder as the
   editor's control. this rewrites the right sidebar's paragraphs in
   [architecture](../architecture.md#browser) and the
   [design language](../design-language.md), the checkout contract, and the key
   list in `skid --help`.
2. **sizes.** `--numstat`, untracked files, the totals, the two columns.
3. **press and answer.** the fill on press, the answer row, frames numbered by
   their controls, the branch's name copied on a click.
4. **push and pull.** the route, `next`, `running` and `last`, the label, the
   two steps that need no model.
5. **commit.** the throwaway index, the model call, the real commit.
6. **resolve.** the sentence through `send`, and `asked`.
7. **more to read.** open a section, a commit or the commits to pull. `d`
   opens the first available section. the existing passage popup preserves
   notes, citations and the stage's dimensions. it covers the sidebar while
   open.
8. **pull requests.** `pushed 5   #412 · checks pass` on the heading's row, and
   `pr` in `next`: `gh pr create`, title and body from a second model call. the
   host needs `gh` logged in. this also cures the squash-merge error in
   the old git-button issue.

proof for each step:

- `scripts/check verify host`.
- a worktree build with a scratch home on `127.0.0.1`, never port 7341, in a
  private tmux server. one scratch repository per state: clean, a normal day,
  conflict, no remote branch, to pull, both to push and to pull, a rebased
  branch, 40 changed files, detached, a rebase in progress, shallow, not in git,
  a failed read, panes of 12 and 6 rows, no colour. each frame is compared with
  its picture.
- steps 4 and 5: a scratch repository with a bare repository beside it as its
  remote, so nothing leaves the machine. one real model call for claude and one
  for codex, which spend the owner's accounts and need his word. a commit while
  a loop runs `git add` in the same checkout.
- the owner's look in ghostty, over mosh and in apple terminal.

## verification still open

- the owner's visual review in ghostty, over mosh and in apple terminal. the
  rendering and mouse probes ran in private tmux. pass means the owner checks
  the live sidebar's hierarchy, click feedback and short layouts in all three.
- the release. the write journey used local bare git repositories and a fixture
  forge, including pr creation and squash-merge attribution. the real claude
  and codex calls each wrote a scratch commit. pass means the release contains
  the checked commit and the host can read and create a pr in a real github
  repository authorized for that check.
- provider activity is sampled. a resolve turn shorter than the sampling
  interval can leave `asked` visible until the next observed turn ends or
  the conflicts clear. the record proves the send, and does not claim the
  provider completed a turn.

## left out

marks for files not yet read; colour on files the agent is writing now; keys
for the button; a typed commit message and a checkbox per file, which t3 has; a
one-row strip under the session for windows under 162 columns.

## resolved when

the eight steps ship with their proof, or the owner strikes the ones he does
not want.
