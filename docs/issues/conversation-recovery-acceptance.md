# conversation recovery acceptance

## december 8 macbook reboot

[implementation plan and approved recovery contract](../session-conversation-recovery.md)

**open on installed v0.40.2 (`75380f80`).** the macbook booted at 09:37:22 pst. tmux started at 09:39:20. the gateway recorded `recovered` at 09:39:22 and `tracking` at 09:39:52. its durable restore map accounts for four sessions. matching each complete old identity token to its original launch receipt identifies four native codex sessions, all profile `work2`, all in `station-enclosure`. the old-to-new tmux ids were `$9 → $0`, `$7 → $1`, `$1 → $2`, and `$10 → $3`. shell history records four subsequent `codex-work2` commands in that directory between 09:43:29 and 09:43:54. the receipts identify the workspace and pane. their contents cannot establish which thread each pane had selected at reboot.

the v0.38 cutover removed native conversation discovery from checkpointing. the installed naming code reads the inner application's title. checkpoint capture keeps an owned native pane's directory and accepts conversation ids only from pane-hosted managed workers. on restore, an owned pane without a recorded startup gets a new shell. the planner counts only recorded agents, so a missing entry cannot increment its skipped count. ordinary managed workers now run outside tmux and need their own boot recovery. the four macbook receipts establish the native case. on desktop, six native codex panes had identifiable titles and six shell entries with zero agents in the current checkpoint. [release checkpoint](https://github.com/NielsdaWheelz/skidbladnir/blob/v0.40.2/internal/sessions/recovery.go#L775-L797) · [shell reconstruction](https://github.com/NielsdaWheelz/skidbladnir/blob/v0.40.2/internal/tmux/recovery.go#L441-L446)

the macbook's december 7 predecessor checkpoint contains 33 agent entries and 31 resume targets. the installer archived that file before clearing its agent entries. it predates the reboot by more than a day. the pre-reboot working checkpoint was replaced by the successful topology restore. the retained incident extract on desktop is `~/.local/state/dev-server/evidence/skid-macbook-reboot-20261208/restore-observations.json`, sha256 `40e8de24d82013075e9fe5baa44d34482179a04ad92299372b8a4a8e661c0afd`.

resolve when cold boot reopens each previously open, identified native or detached managed conversation once in its original account, verifies the selected thread after launch, and leaves explicitly closed sessions closed. exercise a rename, an in-pane thread switch and two same-title chats in one directory. an ambiguous identity must produce a visible unresolved session. a gateway-only restart must reuse surviving writers.

## december 10 installed fleet

at 12:13 pst the installed gateways reported recovery blocked for all 17 live native sessions across three hosts. the five managed chats and one shell were ready. each of the 12 codex inner titles matched a saved name in its account. each of the five claude foreground pids had a registry entry and a unique journal. the ordinary wrappers predated launch metadata, and all 17 foreground argument lists showed an explicit bypass. skid discarded the identity when it could not verify the settings. the old row format also forbade retaining an id alongside an unresolved reason.

six lost macbook slots had a replacement pane and a session name but lacked the original pane title, settings and thread id. each name suggested one saved chat. two of those chats were already open. these names can seed the scoped picker. the owner confirms a saved id or visits the existing terminal.

on macbook a read-only probe recovered settings for ten running codex processes. eight supplied a thread title and matched their account catalog. the other two supplied only the project name. a separate copy of the installed store passed format-5 migration and integrity checks. all nine native slots then present with a lost pane offered the owner a profile choice. the aggregate result is in `skid-native-session-recovery-20261210-mac-readonly/result.json` under local dev-server evidence, sha256 `ed18e39cec86d26203865ba8fa6a0b2c5248875b4036d4b7e35fc8f58245c7ee`.

a private stock claude session exercised that choice from the public cli. after terminal loss, choosing the current profile reopened the original thread on the same slot under a new pid. observing the original operation returned its opened receipt. the recovered terminal displayed the original transcript and sent zero model requests. the fixture and checkout were removed. macbook evidence `skid-native-session-recovery-20261210-owner-r2/native-recovery.json` has sha256 `7727492c1d2402d090f7e16961997a2085a21cd3667d585f9c793905cd003f95`.

a private format-4 gateway upgraded with the installed wrappers and retained all three foreground processes. after loss of both private tmux servers, codex and claude reopened their original conversations with fresh pids in the same slots. the duplicate title stayed in the picker. selecting an occupied conversation refused a second writer. quitting claude returned its slot to a ready shell and released the writer. the rehearsal sent zero model requests and removed its private resources. macbook evidence `skid-native-session-recovery-20261210-green-r16/native-recovery.json` has sha256 `20760c308439041274f1d923daee3d9c64d8e4ec9e9bf7985721b1f4b9ba2fe7`.

under heavy macbook load, the private gateway took nearly three minutes to adopt the two codex panes. direct lookups during the same run took about two seconds. a timed gateway trace on the integrated change showed the pane scan and profile lookup succeeding, then a catalog worker hitting its 12-second deadline. the gateway retries this read. the private launchd jobs used the default daemon process type. the installed jobs use interactive priority. elapsed time on the installed service remains unmeasured. at fleet adoption, record the time from a stable title to its durable id and whether a catalog read timed out.

fleet acceptance remains open until an installed gateway adopts the existing live sessions, ordinary launches on the enrolled hosts supply reproducible settings, and the owner can resolve the old slots without duplicating a writer. the december 10 work authorized a merge only.

## earlier qualification

problem: conversation recovery ships in v0.22.0 and its schema-2 cutover ran on
every host, but deployed acceptance is partial. the
contract remains unfulfilled
at the boundaries below. isolated evidence is not fleet acceptance.

impact: exact native conversation reopening, startup/profile behavior, fresh
client notices and actual reboot recovery remain unverified on the installed
fleet. schema 1 is deliberately rejected; upgrading without retaining its recipe
and arming a fresh baseline disables recovery.

evidence, 2026-10-23:

- isolated macos: original target journey failed; changed public gateway, private
  tmux and real codex 0.163.0 / claude 2.1.310 against local model mocks passed.
  checked same-process native selection changes, inactive panes, daemon restart,
  exact-id history reopening and continuation in the same native transcript.
- isolated macos graph/policy: linked windows, native groups, absent/empty target,
  cwd rules, duplicate selection, profile changes, bash/zsh startup, strict schema,
  overlapping saves, partial construction and final-save failure passed. failed
  reconstruction retained its claim and never replayed. synthetic metadata cases
  are separate from native-provider evidence.
- isolated native linux-amd64 on arch: codex and claude selection changes,
  exact-id history/continuation, actual codex daemon restart, graph/policy,
  overlapping saves and failed reconstruction/publication passed. the final
  native daemon journey used the final unicode-corrected binary. arm64 docker
  evidence is supplemental; amd64 emulation did not qualify native recognition.
- actual claim-write fault: scratch syscall injection failed the parent-directory
  sync after rename. the claim was visible, not confirmed durable; recovery
  reported broken with zero launches, and restart refused the visible claim.
  a populated replacement was preserved and rejected without changing the recipe.
- unicode regression: native codex `/rename` reproduced a unicode-15 shortening
  mismatch. the pinned unicode-16 reader restored and continued that conversation
  and preserved a second case that unicode 17 would render differently.
- host build/static checks and module consistency passed. temporary tests are
  removed before committing; no permanent harness or new gate is introduced.
- read-only preparation found installed v0.20.0 gateways on macbook, devbox and
  arch; local checkpoint schema 1, unclaimed. configured profiles have no resume
  command.
- 2026-10-24, v0.22.0: on devbox, macbook and arch the gateway was stopped with
  tmux live, the schema-1 `workspace.json` moved to the state directory's
  `cutover-20261024/`, and the new release saved a schema-2 baseline (devbox 4
  sessions, macbook 11, arch none). dev-server #202 added the four proposed
  `resume_command` entries to the hub's yaml. the phone joined the same day.
- 2026-10-24 13:04 local, macbook same-boot loss with real conversations: serve
  stopped, `tmux kill-server`, serve started. recovery reported `recovered` and
  rebuilt all 11 saved sessions; the 10 recognized agents were requested through
  their profiles' `resume_command` and came back (owner confirmed). two codex
  `personal` sessions then showed `needs setup`. the one claude pane skid had not
  recognized came back as a shell. two codex agents were mid-turn at the loss.
  the owner judged the recovery complete and chose to leave the unrecognized
  claude pane unless it recurs.
- 2026-12-03, isolated stock linux-amd64. two saved claude 2.1.334 sessions on
  one account reopened on cold boot with their original writer generations.
  an early public reopen reattached after startup. cancellation and a positive
  native writer check both stopped a competing resume before opening claude.
  under concurrent emulated host load, tmux itself timed out during
  reconstruction. the durable restore claim prevented a second dispatch.
- real provider accounts, phone/desktop notice acceptance, actual macos/linux
  reboot and mid-turn loss are `NOT_RUN`.
