# the codex-writer probe starts codex's plugin sync

`checkCodexWriter` (`internal/sessions/codex_occupancy.go:246`) runs `skid-managed-worker --check-codex-writer` in a fresh temp dir, with only `HOME`, `CODEX_HOME` and `PATH`. `_codex_writer_check.py` refuses to run unless that home is empty. it starts codex 0.174.0 there as `codex app-server --listen stdio://` (`codex_app_server.py:478-481`). with no config, codex runs its default features, and `plugins` is on. codex then runs `git -c safe.bareRepository=explicit ls-remote https://github.com/openai/plugins.git HEAD`.

impact: every probe reaches github. git reads the system gitconfig whatever `HOME` says, and homebrew's names `credential.helper=osxkeychain`, so the probe can consult the owner's keychain. when the probe's codex exits first, the git is reparented to launchd and runs on without the probe's knowledge.

evidence, on the mac at 02:05 pst on december 10, 2026, from an unpatched rig build of `11c80b13`: pid 47475/50277, ppid 1, `/opt/homebrew/Cellar/git/2.56.1/bin/git … ls-remote https://github.com/openai/plugins.git HEAD`. its `HOME` and `CODEX_HOME` were the probe's `skid-codex-writer-*` dir. `git-remote-https` held a connection to 20.169.109.160:443.

the fix cannot touch the home. an earlier rig patch wrote a `config.toml` into it, and the probe then refused the non-empty home every time. so codex never started, and the "no git" seen then proved nothing. the remedy is codex's own `-c` flags on the app-server argv: `-c features.plugins=false -c features.apps=false -c features.remote_plugin=false`. the rig now patches that argv (`CodexStdioEndpoint` in `codex_app_server.py`). the same endpoint also launches retained-conversation reads and the worker's codex, whose homes already disable these features.

with the flags, at 03:39 pst on december 10, 2026, rig build `dev` of `11c80b13`: the probe, run exactly as the gateway runs it, printed `codex-writer-locks/1` in 0.5 s. codex had written its state into the probe home. lsof and ps sampled the mac for 45 s across `up` and the probe. the run had no off-loopback socket and no git, and the gateway's own probes ran at +3.6 s. `skid saved-conversations` returned no `writer_state_unknown`, so the gateway's probe passed too.

resolved when the product's probe makes no network connection and starts no git, still prints `codex-writer-locks/1`, and the home stays empty until codex starts. passing the `-c` flags from `checkCodexWriter`'s path is one way. check with the rig's `egress` while `skid serve` probes.
