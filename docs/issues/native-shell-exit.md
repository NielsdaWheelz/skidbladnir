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

repeat with an interrupted real process and verify that no normal return is
recorded. the plain claude alias bypasses the profile forwarder. bash, other
shells and unsupported command shapes have no wait proof here.

macbook evidence: `~/.local/state/dev-server/evidence/skid-shell-wait-zsh-r3-20261208`.
