# Roadmap

What is next and what is deferred. The [architecture](architecture.md) is the
contract; each item's evidence and resolution criteria live in its
[issue](issues).

## Next

qualify [nested sessions](issues/nested-sessions.md) on the enrolled fleet and
native notification delivery paths.

Deploy [agent delegation](agent-delegation.md) on macbook and dev-server.
The [cutover issue](issues/managed-collaboration.md) tracks release proof and
deferred placements.

Qualify the independent [terminal service](issues/terminal-service-qualification.md)
through the remaining native smoke and Mac privacy checks. The approved macbook
and devbox cutovers and subsequent gateway updates preserved their reconstructed
workspaces.

1. Measure the macbook's tmux exec cost
   ([exec overhead](issues/tmux-exec-overhead.md)) and run the phone pass for
   stock xterm ([phone acceptance](issues/stock-xterm-phone-acceptance.md)).
2. Observe the shipped but unobserved journeys
   ([unrun acceptance](issues/unrun-acceptance.md)), including an actual reboot
   recovery, and explain Linux Claude's guarded start
   ([Linux Claude turn](issues/terminal-only-live-qualification.md)).
3. Finish qualifying conversation recovery on deployed hosts and clients:
   Linux loss, notices and actual reboots
   ([conversation recovery acceptance](issues/conversation-recovery-acceptance.md)).

## Open defects

- Phone terminal: [keyboard resize churn](issues/terminal-resize-churn.md),
  [landscape with the keyboard](issues/terminal-landscape-keyboard.md),
  [IME reshow clears the selection](issues/terminal-ime-reshow-selection.md).
- Phone: [sheet uniformity](issues/sheet-uniformity.md),
  [Tailscale DNS outage](issues/phone-tailscale-dns.md).
- Fleet and install: [status sign cutover](issues/status-sign-cutover.md),
  [hub self-report after an update](issues/hub-self-report-after-update.md),
  [claude quota cutover](issues/claude-quota-cutover.md),
  [member status placeholder](issues/member-status-placeholder.md),
  [connect operator check](issues/connect-operator-uid-match.md),
  [systemd unit warning](issues/systemd-unit-changed-warning.md),
  [join skips the serve route](issues/join-skips-serve-route.md),
  [unwalked install](issues/fresh-install-walk.md).
- Hub: [recurring disk exhaustion](issues/hub-disk-exhaustion.md),
  [notification recovery](issues/notification-readiness-loss.md).
- Site: [stale demo media](issues/stale-demo-media.md),
  [Vercel previews blocked](issues/vercel-account-blocked.md).
- Design language: [fret angle](issues/fret-angle-spec.md),
  [wordmark tracking](issues/wordmark-tracking.md).
- Desktop: [SIGTERM hang](issues/tui-sigterm-hang.md),
  [canceled input race](issues/bubbletea-canceled-input-race.md),
  [list JSON output limit](issues/list-json-output-limit.md),
  [default machine case](issues/default-machine-case.md).
- Host: [directory listing FIFO hang](issues/directory-listing-fifo-hang.md),
  [NFC validation](issues/xtext-nfc-validation.md),
  [invisible label characters](issues/group-label-invisible-characters.md),
  [pane retarget](issues/terminal-pane-retarget.md),
  [agent creation 500](issues/agent-creation-internal-error.md),
  [member settings validation](issues/member-settings-validation.md),
  [macOS process attribution](issues/macos-process-attribution.md),
  [repeated file-access prompts](issues/macos-permission-prompts.md).
- Observation: [Claude panel rows](issues/claude-panel-status-unknown.md),
  [unruled Claude dialogs](issues/claude-unruled-request-dialogs.md).

## Queued simplifications

Each removes a second owner or a needless hop:
[phone ready eligibility](issues/phone-ready-eligibility.md),
[notification member auth](issues/notification-member-auth.md),
[hello identity](issues/terminal-hello-identity.md),
[terminal error copy](issues/terminal-error-copy.md),
[attention helpers](issues/attention-shared-helpers.md),
[inventory snapshot](issues/inventory-snapshot-wrapper.md),
[picker nullables](issues/picker-model-nullables.md),
[CLI input bounds](issues/cli-terminal-input-bounds.md).

## Deferred by the owner

- [Phone notification entry](issues/phone-entry-metadata-latency.md): splitting
  the transport lifetime from the display model.
- [Phone interaction redesign](issues/phone-interaction-redesign.md) and
  [visual redesign](issues/visual-redesign.md): unscoped.
- [Launcher recognition](issues/provider-wrapper-recognition.md) and
  [agent exit attention](issues/agent-exit-attention.md): need scope first.
- [Pairing without Play services](issues/pairing-without-play-services.md): a
  paste or link fallback is a new capability; scope first.
- [Mac serve stderr](issues/macos-serve-stderr-discarded.md) and
  [behavioral suite](issues/test-system-reset.md): owner decisions.
- [Phone release cadence](issues/phone-release-cadence.md): say which releases
  the phone needs, or accept the cost.
- [Cloud resources](issues/cloud-resource-cleanup.md): cleanup needs explicit
  authorization.
- [Android developer verification](issues/android-developer-verification.md):
  register the signing key, or say what not registering means.
- [Terminal transport](issues/terminal-runtime-decision.md): control mode or an owned
  pty; replacement deferred. The ownership cutover retains tmux.
- [Git buttons](issues/git-buttons.md): commit, push, pull request and the
  pull-request line in the right sidebar; they need their own spec.
- [Remote editor](issues/remote-editor.md): opening another machine's folder in
  this computer's editor, and reading a diff there.

## Proposals under review

The [workspace coherence review](issues/workspace-coherence.md) indexes the t3/bb
research, current-source findings, proposed sequence and candidate acceptance
journeys. Its proposals, each with trade-offs and rejected alternatives:
[setup and recovery](issues/fleet-setup-recovery.md),
[phone continuity](issues/phone-terminal-continuity.md),
[launch presets](issues/project-launch-presets.md),
[search](issues/fleet-search.md),
[profiles and accounts](issues/profile-setup-usage.md),
[attention](issues/attention-dispositions.md),
[handoff](issues/session-handoff.md),
[clients and customization](issues/client-extensibility.md),
[agent action discovery](issues/agent-action-discovery.md),
[interaction latency](issues/interaction-latency.md),
[work context notes](issues/work-context-notes.md).
Recording them is not implementation approval and does not reorder the approved
work above.
