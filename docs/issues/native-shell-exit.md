# native provider returning to the shell

the installed shell integration can witness a successful foreground wait for a
bounded set of manual profile launches. skid needs this distinction when deciding
whether a former conversation slot should reopen as a shell after host loss.

the dev-server zsh hook arms only a single foreground command with its installed
alias and the profile's usual grant. the final profile launcher binds a nonce to
its own pid before exec. on return, the original shell records its wait status.
skid matches the successful wait to an earlier observation of that exact direct
child, pane generation and shell birth, and verifies the child has exited. status
zero establishes a normal return. the provider can choose to return zero for
more than one reason.

on december 8 the isolated macbook rehearsal ran real interactive zsh and the
candidate forwarder in a private tmux server. disposable executables returned
zero and seven or died from ctrl-c (130). an earlier prompt hook returned 31.
the recorded statuses matched the foreground command. a subshell, pipeline,
compound command and explicit command bypass produced no new receipt. an
unrelated successful command preserved the previous receipt. the temporary home,
fixture jobs, server and detached worktree were removed.

the probe used a stand-in for the provider and enrollment lookup. a second
macbook rehearsal used real claude 2.1.340 and the candidate profile in a private
home. a manual work-profile launch switched exact ids between two same-title
chats in one pid. `/exit` returned to the original shell and persisted shell
intent. the reopened `skid-conversation-recovery-native-claude-r3-20261208/claude-selection.json`
has sha256 `594420e75b0b22bf5d1231cbcba57227295fe1f50714e86041e0784c41a1b21e`.
fixture teardown passed and the detached checkout was removed separately.

an isolated cold successor first returned to the original zsh without a wait
record (`b96949fdb89dfed96e108b3f5a37d03313fead868e3d0dc24ada02ebfc875b93`).
adding the wait record alone still left its original writer claim held
(`084f71b883ea8f81e6aa19dff78fa4ea012158f7e00acad0291d3f8a6e0488e2`).
the final `skid-conversation-recovery-native-claude-switched-quit-20261208/claude-selection.json`
reopened with sha256 `eef172a468b1adfbb8946501a5568bf0d53e0c7eb62c36eb06e7628ddfd41b6e`.
it reopened the exact chat after private tmux loss, switched chats in the same
claude process, then kept the same slot and root shell, changing its intent to
shell and its original claim count from one to zero. fixture teardown passed
and the detached checkout was removed separately. this proof requires the new
dev-server zsh hook and the matching skid build.

the [normal return model](../models/RecoveryNormalReturn.tla) exhausted 30
states. removing the birth match lets an unrelated child release the original
writer four states into the trace. retaining only the latest wait blocks an
otherwise safe release in three states. the model abstracts process and receipt
reads, which the macbook journey and focused store cases exercise.

the separate real interruption rehearsal killed only the verified replacement
claude process in a private tmux server. the same zsh reported 137. skid kept the
slot attachable as a terminal with a recovery choice and retained the writer
claim. no model request ran. the reopened result
`skid-conversation-recovery-native-claude-interrupted-20261208/claude-selection.json`
has sha256 `77dbdd5409a1ff5115f0ec1701e1b9669b8e70b00de4f3df70c58b103d42d16d`.
fixture teardown passed and the detached checkout was removed separately.

the plain claude alias bypasses the profile forwarder. bash, other shells and
unsupported command shapes have no wait proof here.

adversarial review found a back-to-back case. a generated claude exited normally
and a new manual claude took the same shell before census. the old claim stayed
held even after the new chat was identified. the reopened macbook red result
`skid-conversation-recovery-native-claude-fast-next-20261208/claude-selection.json`
has sha256 `85920cc3f4fe2d428f9db1a0e5278cb1d8d046bb385a1abebc7f66c18132270b`.
the generated launch now retains its own return receipt, matched against the
running wait pinned to that specific claim. the macbook rerun kept the new chat
and released the old claim. its reopened result
`skid-conversation-recovery-native-claude-independent-fast-next-child-20261208/claude-selection.json`
has sha256 `97d7077c082403400b9dc0e69021776e6fde22a60b93763dd20320a1b23f0979`.
both fixtures and detached checkouts cleaned up. focused store cases also proved
a prepared reparent delays only the claim release, never the new selection.
the complete trio at the same source reran successful quit and interruption.
their reopened selection hashes are
`1ddd7b5ea48fe9c9eafc715ca33fa6b6580763c06d7be1fd509fee60afdf5882` and
`5fd7bba8b84c440eea990a5c0457af9efe419a859b26445c587fda0d714bb826`.
an older, unreleased format-4 database without the claim field now fails at open
instead of rolling back routine observation. the authorized offline format-3
conversion creates the current schema. without an observed running wait there
is no exact pin, and a later return cannot release that claim.

the final hard-cut schema check and independent running-wait read were also
rehearsed on macbook at tree `a96f473d568838c7c01a20cd252a26736e3ac382`.
`skid-conversation-recovery-native-claude-independent-final-20261208/claude-selection.json`
reopened with sha256 `056e6a5d7815c56e143bee90a5d6563ab2fb4b9bbe1e88711678cfe01238d80a`.
the old claim count stayed zero and no model request ran. fixture teardown
passed and the detached checkout was removed separately.

macbook evidence: `~/.local/state/dev-server/evidence/skid-shell-wait-zsh-r3-20261208`.
