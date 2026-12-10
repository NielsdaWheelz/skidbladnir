# Skíðblaðnir architecture

Skíðblaðnir (`skid`) lets one owner work in the tmux sessions of their computers
from any of those computers or from an Android phone. tmux owns sessions and pane
processes; providers (Codex, Claude) own execution, accounts and history. Each
computer's gateway controls only its own tmux, and clients call every gateway
directly. The hub, the computer that created the fleet or last ran `skid
recover`, owns membership, accepted configuration and attention; it never carries
terminal traffic.

Calibration: one owner, three computers and one phone; a single-user prototype
under live repair. The simplest complete design for that wins. Exact targets and
at-most-once effects are not negotiable; availability and polish are.

This document is the contract: concepts, invariants, interfaces, owners, error
semantics, topology and trust. Most mechanisms below follow from five constraints:

1. tmux owns panes, terminal bytes and process supervision. each host's
   lifecycle store owns instance identities, operation receipts, writer claims
   and family decisions. tmux and workers supply exact runtime evidence.
   the workspace recipe guides reconstruction. the lifecycle contract governs
   the successor paths and cutover. [session lifecycle](session-lifecycle.md)
2. tmux guards terminal effects on an exact lifetime. the gateway binds a
   banked reset to one native account and grant. each write is attempted once.
   lost completion is `unknown`, never replayed, rolled back or
   compensated, by the host or any client ([host](#host-invariants),
   [desktop](#desktop-invariants), [phone](#phone-invariants)).
3. Execution is host-local. No gateway acts for another, no computer relays
   terminal bytes, and one machine's failure fences only its own rows and
   actions; the hub is a dependency of edits, enrolment and attention only
   ([§3](#3-topology-and-trust)).
4. managed status comes from the worker. attention, account usage and remote
   context are observations. each effect rechecks its own admission
   ([§7](#7-observation-and-agent-control)).
5. One owner, one trust domain: the tailnet plus one bearer per device
   ([trust](#trust-invariants)).

This document covers [terminal observation](#terminal-observation) and
[workspace recovery](#8-workspace-recovery). The archived [Codex grammar](https://github.com/NielsdaWheelz/skidbladnir/blob/d1733a890a3783776568f3561d495ecdda05c6d6/docs/terminal-observation-codex.md),
[Claude grammar](https://github.com/NielsdaWheelz/skidbladnir/blob/d1733a890a3783776568f3561d495ecdda05c6d6/docs/terminal-observation-claude.md) and [tmux exec budget](https://github.com/NielsdaWheelz/skidbladnir/blob/d1733a890a3783776568f3561d495ecdda05c6d6/docs/tmux-exec-budget.md)
record the screen examples and measurements. [Agent delegation](agent-delegation.md)
and the [design language](design-language.md) have their own specs.
The [codebase map](codebase-map.md) locates code and [issues](issues) hold open problems, one per file.
The former [implementation rules](https://github.com/NielsdaWheelz/skidbladnir/blob/d1733a890a3783776568f3561d495ecdda05c6d6/docs/rules.md) and [roadmap](https://github.com/NielsdaWheelz/skidbladnir/blob/d1733a890a3783776568f3561d495ecdda05c6d6/docs/roadmap.md) are archived.

## 1. Scope

From a desktop browser, the CLI or the phone the owner can: see every tmux session
of every enrolled computer in one collection, with its machine, its foreground
provider and account when recognized, and the status its worker reports; create a terminal,
or a configured profile's agent, on an explicit machine and directory, or a
terminal beside an existing session; create quiet child sessions under an exact
parent on any enrolled machine, browse their tree, and transfer a running subtree or make it top-level; attach the same tmux client view the laptop
sees; type, paste and dictate through Gboard; freeze a reading page, keep and quote a passage, or ask a supervised agent about it; detach without stopping anything; keep the browser's list beside an
attached terminal and act on any session from it; find a session in the desktop
browser by typing; navigate the desktop browser with two-axis scrolling and
clicks on session names, disclosures and views, each underlined beneath the
pointer; see, beside an attached terminal in a window of 162 columns or more,
what git holds in the session's folder and which sessions share it; read a changed file’s diff on its checkout host and open a local folder in a configured editor; interrupt or close an exact,
confirmed session or a confirmed whole branch; read, write and wait on terminals
from the CLI; exchange addressed
peer messages; start or steer a turn, queue a separate turn and return the bound answer through the same gateway to any caller;
choose native model/effort options for a supported profile launch;
be notified when an agent needs input or is ready again; and rebuild a
lost tmux workspace with provider-confirmed managed conversation ids from its private checkpoint. a lost pre-cutover native pane ends as an ordinary shell.

skid remembers the most recent 5h, general 7d and Fable readings from the
enrolled machines for each Claude account. on client usage reads, a gateway
can request native account usage through claude's `get_usage` control under an
existing login. the desktop shows remaining percentages and refill countdowns offline.
the managed claude footer shows used percentages from the same saved readings.
desktop and android expose the chosen profile’s account details. an explicit
confirmation can redeem one banked codex grant. for claude the owner opens
the provider’s usage settings on the viewing device.
see [account quota](#account-quota-and-usage) and [desktop usage](#desktop-usage).

### Guarantees

- `skid close` exits 0 only when every requested effect completed. an
  incomplete receipt, including former-parent cleanup alone, exits 1. read the
  individual terminal, interrupt and cleanup outcomes before another action.
- skid closes only the exact confirmed session or branch. a parent closes after
  every enumerated descendant. unresolved membership or a changed branch
  prevents the first effect.
- Detach and close are visibly different actions; the browser and the phone
  confirm every close.
- Creation validates its directory and launches only the configured shell or a
  configured profile command, with explicitly requested native launch options.
- Provider credentials stay on their host. They never enter clients, push
  messages or skid state.
- A gateway or client restart re-lists surviving tmux; it never replays input.
- a peer reply names one live foreground lifetime. a requester can collect the answer from its bound provider turn. the execution host retains the result until that requester acknowledges its durable copy.
- the native user service manager supervises tmux independently of the gateway.
  gateway restart, crash and gateway-only updates preserve terminal processes;
  clients can reattach after their gateway connection closes.
- an explicitly requested runtime restart validates the selected server's checkpoint
  before shutdown and uses ordinary recovery to reconstruct its workspace. this
  restarts processes; it does not preserve in-flight commands or unsaved memory.
- after proven tmux loss, the host can reopen a conversation whose worker
  confirmed its id and whose writer claim it can acquire. a lost native pane
  becomes an ordinary shell. [workspace recovery](#8-workspace-recovery)

### Non-goals

the provider owns conversation history, tool execution, goals and scheduling.
skid presents qualified local controls, searches the provider's retained
history and keeps a bounded window of visible output for each living pane.
the provider determines what survives a full close. [managed session contract](managed-session-parity.md)

outside this scope lie a separate permanent transcript archive, an independent
agent scheduler or mailbox, inferred task success, delivery guarantees for
arbitrary terminal keystrokes, cross-machine execution failover, automatic hub
election, general account administration and multi-user
isolation. existing fleet limits also cover broadcast, wake, cross-machine
move, durable inventory, quota enforcement, reset purchases and automatic
redemption. checkout operations address the selected local repository.
general host setup, tailnet policy changes and terminal embedding in other
apps remain outside this scope. provider-hosted cloud controls stay with the provider.

A new capability needs an explicit scope and acceptance decision by the owner.
Removing code authorizes nothing.

### Product language

Skíðblaðnir is the app. A visible session persona is a **dwarf** in product and
navigation copy (`Dwarves`, `Create dwarf`, `New dwarf`, `Back to Dwarves`);
**agent** means the foreground provider program. Lifecycle, recovery, error and
destructive copy is literal and names the tmux session and machine. Hlíðskjálf is
the grid's motif, the forge the creation sheet, and the Dvergatal the append-only
catalogue of named dwarves (`internal/catalog/characters.csv`, at least 100
entries; [curation](design-language.md#18-dvergatal-curation)). Every session
carries one catalogue key; the key seeds its seal and never its tmux name.

## 2. Concepts

- **Machine**: one skid installation, named by its handle, `mh-` plus 32 lowercase
  hex, written once in `machine-handle`. Label, origin, bearer and platform are
  attributes, not identity.
- **Device**: one enrolment of a computer or a phone, `d-` plus 32 hex, with its
  own bearer. A computer is both a machine and a device.
- **Fleet** and **hub**: the enrolled devices and the one computer that holds
  their membership and accepted settings ([fleet](#4-fleet)).
- **Server lifetime**: `{epoch, pid, startTime}` of one tmux server. The epoch is
  `v1-` plus 32 lowercase hex in server option `@skid_server_epoch`, set only if
  absent; PID and start time are tmux builtins, so an old option restored into a
  new server never forges a lifetime.
- **Session lifetime**: a server lifetime plus a session ID `$N`, held by clients
  as the opaque `identityToken` `epoch.pid.start.N`. Names, panes and processes
  take no part.
- **Terminal target**: a session lifetime plus the active pane `%N` the caller
  saw; a different active pane is a different target. A **reference**
  `{machine, tmuxId, identityToken, paneId}` carries one across clients; a
  **handle** `t-…` names a session lifetime for humans
  ([CLI](#cli)).
- **Parent**: an optional reference to a session lifetime, independent of pane,
  foreground and group. the child holds the edge and stays quiet with any
  process. the parent host registers admissions, including pending creation.
- **Foreground**: the pane terminal's foreground process-group leader, one kernel
  sample. Exec keeps PID and start identity, so only an equal before/after
  bracket proves a foreground unchanged.
- **Agent**: a managed Codex or Claude foreground. **Profile**: a named config entry.
  a coding launch resolves its router alias, provider and account home. A
  session's **launch profile** (`@skid_profile`) records what created it; an
  agent's **observed profile** is the configured home its environment names.
  Neither stands in for the other.
- **Connection**: a pane whose foreground is `ssh` or `mosh-client`. The source
  session owns the card and every control; the far end is display context
  ([remote context](#remote-context)).
- **Inventory**: one sample of every session of one admitted server lifetime, with
  each agent's terminal status. A sample, not an atomic snapshot.
- **Terminal status**: activity, interaction and optional account attention
  reported by the managed worker, or a reason the current status is unknown
  ([terminal status](../internal/api/status.go)).
  a surviving pre-cutover native pane is an ordinary terminal. inspect and
  inventory give it unknown agent status. its exact pane remains available for
  explicit raw terminal input and reads.
- **Dwarf**: a session's catalogue key in `@skid_character`
  ([dwarves](#dwarves)). **Group**: an optional label in `@skid_space_b64`
  ([groups](#groups)). **View**: one of needs input, all, a named group or
  unassigned ([views](#views-and-the-needs-input-queue)).
- **Attention**: the hub's record per session lifetime of ready and action causes
  and of the owner's acknowledgement ([notifications](#12-notifications)).
- **Workspace recipe**: the private graph and selected conversation IDs from which
  recovery rebuilds a lost server and requests native resumes
  ([recovery](#8-workspace-recovery)); never live inventory or provider history.

## 3. Topology and trust

A fleet is one owner's computers and phones. Each computer runs one `skid serve`:
the gateway for its own default tmux server, its fleet member and, on the hub
only, the notification observer. The Mac also runs a separate notification app.
Desktop clients and the phone call every gateway directly.

```text
                   phone: compose + xterm.js
               /             |              \
      https/wss :8443        |        https/wss :8443
             /               |                \
   devbox serve        macbook serve         arch serve
   systemd, linux      launchd, darwin       systemd, linux
         |                   |                     |
     local tmux          local tmux            local tmux
```

| Owner | Owns | Never |
| --- | --- | --- |
| A computer's gateway | Its tmux server, processes, observation, terminal controls and direct child admissions | Another host's tmux; execution on another's behalf |
| Desktop clients, phone | Composing enrolled gateways; their own presentation | Durable copies of inventory or attention |
| Hub | Fleet state, settings acceptance, invitations, attention and acknowledgement, Android push | Carrying terminal traffic; election; failover |
| Providers, the user | Provider installs, accounts, settings, history, daemons; Tailscale login and tailnet policy | |

### Trust invariants

1. Execution is host-local. A gateway observes and mutates only its own default
   tmux server. There is no proxy, coordinator or cross-host transaction, and one
   unavailable machine neither authorizes an effect nor blocks an independent
   session. a branch needs evidence from each host that owns one of its members. skid manages tmux only where it is
   installed and enrolled; SSH or mosh from a skid terminal is ordinary use of the
   source terminal, never inventory of the destination.
2. Local use needs nothing remote. The gateway listens on `127.0.0.1:7341`; a
   computer's own CLI reaches it with no tailnet login, internet, provider, phone
   or Firebase. Clients synthesize the loopback route only for their own machine
   (`fleet.Local.Target`); loopback is never advertised.
3. Remote access is the tailnet. `skid connect` points tailscale serve `https:8443`
   at the loopback listener. A remote origin is exactly
   `https://<lowercase dns name>.ts.net:8443`, with no path, query, user or
   fragment. There is no public ingress, funnel, cookie, CORS, proxy or redirect.
   Other HTTPS endpoints are a non-goal: they would need certificate trust and
   renewal, ingress ownership, address changes and installer support.
4. Every device has its own random 256-bit bearer; hosts keep only its SHA256
   verifier and compare in constant time (`internal/auth`). Each computer also has
   an installed local bearer that authenticates its own CLI as that computer. A
   source address grants nothing: tailscale serve also arrives over loopback.
   Computers administer, phones are clients: the hub refuses a phone bearer on
   invitation, removal, apply and computer reports with 403 `Forbidden`. A
   phone's fleet routes are join, the public view and its revision stream.
5. `Skidbladnir-Machine` must equal the addressed gateway's machine handle. It
   binds a pairing to an installation and never authenticates. A mismatch is 409
   `MachineIdentityMismatch`, discloses no handle, and reaches no tmux, body or
   upgrade. Session rows carry no machine: a client labels rows with the gateway
   it addressed, so no gateway speaks for another.
6. agents run as the trusted host user. the skid cli reads `fleet.json` and
   `machine-handle` as private `0600` files. jarvis's installer mounts the
   enrolled state read-only with ownership mapped to its service uid and
   verifies the matching cli under that identity.
   [jarvis installer](https://github.com/NielsdaWheelz/jarvis/blob/ff8425015e6262949754edd031e905fdf8a3f68d/deploy/install-agent-client)
7. Logs are content-free ([operations](#logs)).

Accepted limits: tailnet TLS plus bearer is the whole defence. Nothing signs fleet
state, so a removed phone sees only auth failures, and same-fleet phone repair
sends its saved bearer to the scanned invitation's `*.ts.net:8443` origin.
Revocation is eventual ([fleet](#4-fleet), invariant 6).

## 4. Fleet

`fleet.json` is the one machine file: this installation's handle, name and local
bearer, its membership `{deviceId, bearer, state}`, its applied settings and, on
the hub only, `authority {invites, reports}`, whose presence is the hub role.
`state` is the one wire-and-cache type:
`{fleetId, hub, stateRevision, configRevision, machines, members, settings}`, with
machines hub first, then in join order. Phones get the public view: machines and
`androidPush`, no members or settings.

| Path | Owner | Note |
| --- | --- | --- |
| Config `machine-handle` | Fleet | Written once; the only identity root |
| Config `config.yaml` | The user | Read on the hub only |
| Config `android-push-credentials.json` | The user | Hub only, optional |
| State `fleet.json` | Fleet, serve only | The hub's is the fleet; a member's is a replaceable copy |
| State `authority.lock` | Fleet | flock for serve's lifetime |
| State `notification-observer-v2.json` | Hub notifier | Attention, acknowledgements, receivers |
| State `workspace.json`, `workspace.lock` | Sessions | [Workspace recovery](#8-workspace-recovery) |
| State `session-branches-<machine>.json` | Sessions | relationship overrides, edit receipts, admissions, close fences and recovery mappings |
| State `serve.log`, `serve.log.1` | Logging | Mac only |
| State `install.lock` | Installer | |

Config is `${XDG_CONFIG_HOME:-~/.config}/skidbladnir`, state
`${XDG_STATE_HOME:-~/.local/state}/skidbladnir`. Private files are `0600` in `0700`
directories, written through `internal/privatefile`. Back up the handle and the
hub's `fleet.json` and observer file; a member's `fleet.json` is rebuilt by
joining again.

to restore an unversioned observer backup on macos, work on a disposable copy
of the hub's config and state. keep its machine handle, fleet document, member
roster and settings together. confirm the observer's `fleetId` matches
`fleet.state.fleetId` in both the copied fleet document and the destination.
set `restore_root` to the absolute path of the disposable copy under
`/private/tmp`, with `config/skidbladnir` and `state/skidbladnir` inside.
make tmux available on the path. verify the darwin arm64 v0.34.0 archive's digest against its
[release pin](https://github.com/NielsdaWheelz/skidbladnir/blob/02181e588e81d5101a6548e08f7fd5a1ff0a6c19/release-pin.json)
and its detached signature against the release public key. extract the binary
and run this from the directory containing the extracted binary.

```sh
(
  set -eu
  case "${restore_root:?set restore_root to the disposable copy}" in /private/tmp/?*) ;; *) exit 1 ;; esac
  export HOME="$restore_root" XDG_CONFIG_HOME="$restore_root/config" XDG_STATE_HOME="$restore_root/state"
  export XDG_DATA_HOME="$restore_root/data" XDG_CACHE_HOME="$restore_root/cache" TMPDIR="$restore_root/tmp"
  test -s "$XDG_CONFIG_HOME/skidbladnir/machine-handle"
  test -s "$XDG_STATE_HOME/skidbladnir/fleet.json"
  test -s "$XDG_STATE_HOME/skidbladnir/notification-observer-v2.json"
  mkdir -p "$TMPDIR"
  exec /usr/bin/sandbox-exec -p '(version 1)(allow default)(deny network*)' ./skidbladnir serve
)
```

the expected loopback bind denial occurs after the atomic observer save and
before inventory polling. verify format 2, fleet identity, every receiver and
every record against the original, including attention and acknowledgement
counters. the conversion replaces each old promotion flag with its relationship
revision when set. after verification, stop the destination hub before replacing
its observer file with the converted copy. keep the original backup until the
hub resumes its records.

### Fleet invariants

1. One writer. `skid serve` holds `authority.lock` and alone writes `fleet.json`;
   a mutation edits a draft and becomes visible only after one durable atomic
   replace.
2. Crash-only identity. Machine identity and hub role are constants of one serve
   process. A committed join or recover, and any failed `fleet.json` write, end
   serve with a nonzero exit, because a failed replace may have landed and only a
   restart can tell. launchd `KeepAlive` and systemd `Restart=on-failure` restart
   it; the independent terminal service preserves tmux and its agents.
3. The handle is written once. A `fleet.json` naming another handle refuses to
   start. Deleting the handle re-keys the host and breaks workspace recovery.
4. The hub is fixed. Members fetch only from it, plain JSON over tailnet TLS with
   their own bearer: `GET /v1/fleet`, adopt, `PUT /v1/fleet/self`, then wait on
   `GET /v1/fleet/events`. Failures back off from 1 s to 30 s; a local request
   that reaches the hub resets the backoff. There are no signatures, relays,
   epochs, transfer or election.
5. Cached membership never expires. A member keeps admitting the fleet's devices
   and serving terminals while the hub is down; edits, enrolment, removal and
   notifications wait for the hub.
6. Revocation is 401: at once on the hub, and on every other host at its next
   fetch, which also closes the device's live terminal and notification
   connections. Accepted effects are not undone. The removed device learns
   nothing else: a phone keeps its store; a computer whose hub fetch gets 401
   drops its cached members, admits only its own local bearer, keeps serving its
   terminals, and `skid status` says it was removed.
7. Invitations. The hub mints a five-minute single-use token, keeps only its
   verifier, holds at most 32 live and refuses while it has no remote origin. An
   invitation is `skid://connect/` plus unpadded base64url of
   `{fleetId, hub:{machine,name,origin}, token, expiresAt}`, at most 4,096 decoded
   bytes. `skid join` and the phone admit it as human ingress; the hub alone
   decides use and expiry. It carries no permanent credential.
8. Join is a bearerless `POST /v1/fleet/join {token, deviceId, kind, name,
   machine?, origin?, verifier}` carrying the hub's machine header. Conflicts are
   checked before the token, which only a committed join consumes. A computer
   already a member is re-keyed in place, keeping its position; anything else is
   appended. Names are unique case-insensitively and origins unique; a duplicate
   needs an explicit `--name`, never a silent rename. The hub cannot join its own
   fleet or be removed. A lost join reply leaves the token spent: run `skid join`
   again with a fresh invitation.
9. Joining replaces a computer's fleet in one write and restarts it. Its handle
   and tmux sessions survive; its own `config.yaml` stays in place, unused while it
   is a member, and nothing merges; phones paired to its former fleet stay there.
10. The phone stages its device ID and bearer before joining, so it recovers a
    lost reply by fetching with them; repair first fetches with the saved identity
    and stages a new one only on 401. A phone paired to one fleet refuses another
    fleet's invitation until its app data is cleared.
11. Membership reaches running clients without a restart: the desktop re-reads
    `fleet.json` each inventory pass; member hosts and the phone follow the
    revision stream. `stateRevision` grows on membership, origin and settings
    changes, `configRevision` on accepted-settings changes; a report advances
    `stateRevision` only when it changes the reporter's origin.

each installation publishes `parent-edit.format` after initialization. this marker
survives fleet recovery and loss of the journal. the hub keeps the slot in
its private authority. a write first persists
`parent-edit.json` with the next slot and the digest of its predecessor.
after a restart the hub can finish that exact publication. recovery on the
existing hub carries the same epoch,
generation and outstanding grant into its new fleet. a new hub's reduced
roster cannot establish what happened on its former peers. missing or
discontinuous history returns `503 ParentJournalUnresolved` on assignment.
there is no expiry. treat a whole-machine rollback as journal loss before
serving the restored hub. the two local files cannot witness their own joint
rollback. recovery requires demonstrably continuous history, or an offline
repair in which every participating computer acknowledges a new durable epoch.
see [recovering parent assignments](#recovering-parent-assignments).

### Fleet interfaces

Fleet routes authenticate with the caller's bearer unless noted, and bind the
machine header before authenticating:

| Route | Who | Contract |
| --- | --- | --- |
| `GET /v1/fleet` | Member | `state`; the public view for phones |
| `GET /v1/fleet/events` | Member | SSE `event: revision`, `data: {"stateRevision":N}` at connect and per revision; re-authenticates on each change, so a removed caller's stream ends |
| `POST /v1/fleet/join` | Hub, no bearer | `201` with `state` (phones: the public view) |
| `POST /v1/fleet/invites` | Hub, from computers | One invitation |
| `POST /v1/fleet/apply` | Hub, from computers | Accept the hub's `config.yaml`; status |
| `DELETE /v1/fleet/members/{deviceId}` | Hub, from computers | Removal; refuses the hub |
| `GET, PUT /v1/fleet/parent-edit` | hub, from computers | observe the current slot or acquire its exact empty epoch and generation |
| `POST /v1/fleet/parent-edit/settle` | hub, from computers | settle the held grant with paired participant receipts |
| `PUT /v1/fleet/self` | Hub, from computers | `{origin?, version, application}`, the caller's own report |
| `/v1/local/{status,network,join,apply,recover}` | Installed local bearer | The CLI's control surface; a member's apply and network report forward to the hub |

The fleet CLI (`cmd/skidbladnir/fleet_cli.go`) prints text on stdout; with `--json`,
every command but `connect` prints the resulting status as one JSON line instead;
errors stay text on stderr.
It exits 0; 1 on failure; 64 on usage, printing the reason and the command's help
on stderr. `-h` or `--help` prints that help on stdout and exits 0:

| Command | Effect |
| --- | --- |
| `skid connect` | Refuses when the running service's version differs from the CLI; then checks that Tailscale is running with MagicDNS and an HTTPS certificate domain for this host and, on Linux as a non-root user, this user as Tailscale's operator when `tailscale debug prefs` can be read, naming every missing fix at once and changing no tailnet or host policy; points `https:8443` at the gateway, replacing any 8443 handler, and shows Tailscale's own text when that fails; reports this host's origin; prints one invitation line, plus a QR on a TTY |
| `skid join [--name NAME] [--json]` | Reads one invitation line from stdin, enrols this computer, restarts its service; a failure changes nothing |
| `skid remove DEVICE_ID [--json]` | Removal at the hub |
| `skid recover [--json]` | A new fleet with this computer as hub, from its cached accepted settings with itself as default machine; restarts; startup then accepts its own `config.yaml` when valid |
| `skid apply [--json]` | The hub accepts its `config.yaml` |
| `skid status [--json]` | Lists devices in enrollment order. This computer shows its running release, discovered origin and applied settings state. Only the hub holds the other computers' last reports. A missing report appears as `unknown` |

A command that needs the hub uses loopback and the local bearer on the hub, else
the hub's origin and this host's fleet bearer; with no hub origin it fails with
`hub has no remote address; connect tailscale on the hub and run skid connect there`.

Fleet errors are `{code, message}`: 400 `InvalidRequest` or `ConfigInvalid`; 401
`Unauthenticated` (including a removed device) or `PairingInviteRejected`
(unknown, expired or used token); 403 `Forbidden` (a phone on a route from
computers); 409 `FleetConflict`, including `this computer is not the hub` from a
member; 413 `RequestTooLarge`; 503 `HubUnavailable` from local routes while the
hub has no origin; 500 `InternalError`. Errors carry no routing; nothing
redirects a credential.

Accepted limits: join, recover and failed writes restart serve (3–10 s; WebSockets
drop and clients reattach). Moving or losing the hub is a new fleet
([operations](#fleet-operations)).

## 5. Configuration

One human file, `${XDG_CONFIG_HOME:-~/.config}/skidbladnir/config.yaml`, read on
the hub only (`internal/hostconfig`):

```yaml
version: 1
profiles:                    # ordered; [] is valid and the installed default
  - name: work               # profile key
    label: work              # the account; defaults to name
    command: codex-work      # alias accepted by the installed agent router
    provider: codex          # codex or claude for an agent launch
    home: ~/.codex-work      # optional; requires provider
# shell: /bin/zsh            # absolute bash or zsh; default: each host's login shell
# terminal: apple-terminal   # mac notification clicks: apple-terminal | ghostty
# default_machine: laptop    # desktop creation default, by machine name
# editor: 'code "$1"'        # desktop: run where the browser shows; $1 is the folder
# android_push: ...          # optional; see android push
```

### Configuration invariants

1. Strict human ingress: at most 64 KiB, one document, unknown or duplicate keys
   and wrong types refused, then field rules with path-named errors. There is no
   `hub` or `machines` key, no per-machine override, include, interpolation,
   credential or endpoint override. an agent profile's `command` selects an
   installed router alias. the host qualifies it before each birth or resume.
   `editor` is shell text. Every host reads the
   same `shell`, `terminal`, `default_machine` and `editor`; `editor` runs on the
   computer showing the browser ([browser](#browser)), as `terminal`
   serves the Mac that takes a notification click.
2. The installer writes the commented default once and never rewrites it; skid
   never edits human YAML.
3. The hub accepts its file at serve start, on `skid apply`, and in the background
   whenever a desktop browser opens on any computer. Acceptance is atomic: a valid
   file replaces the accepted settings, advancing revisions only on a change; an
   invalid one answers `ConfigInvalid` and the accepted settings stay. There is no
   file watcher; clients never upload settings; the hub stores accepted settings
   as JSON, not YAML bytes. profile labels default to the profile key. an explicit
   label must contain 1–64 unicode scalars in plain nfc and some non-whitespace
   text. control characters, bidi controls and line or paragraph separators
   are refused. labels are unique per provider after case folding. the hub
   refuses a provider-less label that folds to `terminal` and any label that
   folds to `unknown` or `unverified` ([account states](design-language.md#4-voice)).
   label refusals name `profiles[i].label`.
4. `default_machine` is checked against the fleet's machine names
   case-insensitively at acceptance. A removed machine still named there makes the
   next apply `ConfigInvalid`; until then a default naming no member resolves to
   self. a matched name uses the spelling in the fleet roster.
5. Each host resolves accepted settings itself (`hostconfig.Resolve`): the shell
   is the configured one or the account's login shell and must be an executable
   bash or zsh; terminal defaults to `apple-terminal`; provider homes default to
   `~/.codex` and `~/.claude` and expand against the destination home. A host
   applies the same profile rules to a desired revision read from its fleet file
   or received from the hub. a host whose new settings do not resolve keeps its
   previous applied settings across restarts and reports `invalid_host`.
   membership and revocation still apply.
   A fresh host whose first settings do not resolve refuses to start.
6. Resolved settings swap into the session manager as one snapshot under its gate
   and affect later launches only; existing sessions keep their launch.
7. Joining adopts the destination's settings without merging; profiles of a former
   standalone hub are copied by hand.
8. A provisioner may own the hub's file through this same contract
   ([consumers](#consumers)); skid has no provisioner mode.

**label guide.** use lowercase account names of at most 9 cells so the mark
form fits the usage band's 11-cell name. space digits for readability (`work 2`).

## 6. Host sessions and tmux

Each gateway serves one host: its local default tmux server, that server's
sessions and the processes in their panes. tmux owns live session metadata. the
gateway persists direct admissions that may outlive its tmux server, and replays
no terminal effect. §6 to §9 are the contract of
`internal/{sessions,tmux,terminalservice,group,catalog,terminalcontext,agentcontrol,agentruntime,process,quota,workdir,pressure,checkout}`.

### terminal service

one fixed native user service owns the default tmux server. the installer provisions
it; dev-server is optional. gateway tmux commands are connect-only (`-N`), including
creation, recovery and attachment. native clients use the same server. an externally
bootstrapped default server is a conflict; skid never adopts it or stamps its options.

`terminalservice.Inspect(ctx, observed, present)` reports managed, absent,
unavailable or unmanaged ownership, or an observation error. the result includes
the job and server processes that proved ownership. it brackets the native service
pid with kernel start identities and the observed tmux process. mac uses `launchctl list`
and verifies the host is tmux's parent in the same process group; linux uses
`systemctl --user show --property=MainPID` and requires tmux itself be that process.
no job pid plus no reachable server is absent; a running job without a reachable
server is unavailable. errors never prove absence. recovery and drain separately
check any recorded source process. cache admission only for the exact server lifetime,
including an empty server, before any epoch/metadata write or terminal effect.

on mac the signed `skid terminals` host starts and waits for package-manager
`tmux -D -c 'exit 78'`; launchd supervises it in its ordinary process group. linux
systemd supervises that tmux command directly. skid installs an
`OOMPolicy=continue` drop-in and reloads the user manager. if the kernel kills
a child, the server and surviving panes keep running. unexpected tmux completion restarts; a
collision exits without a restart loop. `-c` bypasses the default client command,
which could otherwise create unintended sessions during concurrent startup. a
collision can still run the existing default shell's initialization. skid preserves
normal user configuration; incompatible exit settings fail readiness with an action.

on linux, a host can install `skid-work.slice` in its user systemd configuration.
each new pane shell then gets its own scope under that slice. its children
inherit the scope. systemd starts each managed worker as a transient service,
so a queued start survives a gateway restart. the gateway, tmux servers and
existing panes keep their current placement. automatic launches
use `skid-work-auto.slice`; the host can limit how many run concurrently. a
queued launch stays pending until a slot opens. the host owns the memory limits
and slot count. direct launches use the parent slice. if the whole slice hits
its ceiling, linux can kill a process in any of its workloads.

this is a process-lifecycle and consent-identity boundary, not containment. providers
remain shell children and retain their own accounts, execution and history. native
mac responsibility, grant persistence and crash cleanup remain
[unqualified](issues/terminal-service-qualification.md); private sockets and scratch
homes do not isolate privacy state. accounting separation alone saves no energy.

### tmux facts relied on

Observed on Linux tmux 3.4 and Darwin tmux 3.7b through 3.8; the behaviour binds,
the versions do not. Hosts run their package channel's latest stable tmux; a new
version counts as qualified only after requalification. See the
[archived observation procedure](https://github.com/NielsdaWheelz/skidbladnir/blob/d1733a890a3783776568f3561d495ecdda05c6d6/docs/terminal-observation.md#7-requalification).

- Concurrent tmux clients of one session share its current window and active pane;
  navigation in either is visible to the other. skid targets a session and never
  moves another client's selection.
- Members of a tmux session group share windows and processes, so deleting one
  member can leave them alive through another. skid creates no session groups.
- `if-shell -F` inserts its chosen branch immediately after itself, and one
  client's queue drains before tmux returns to other event work
  ([`cmd-if-shell.c`](https://raw.githubusercontent.com/tmux/tmux/3.4/cmd-if-shell.c),
  [`cmd-queue.c`](https://raw.githubusercontent.com/tmux/tmux/3.4/cmd-queue.c)):
  a guard and its effect cannot be split by another client.
- `set-option -s` stores a user option among the server options, which format
  lookup checks before session, window and pane options, so a local option
  cannot shadow the epoch
  ([`options.c`](https://raw.githubusercontent.com/tmux/tmux/3.4/options.c),
  [`format.c`](https://raw.githubusercontent.com/tmux/tmux/3.4/format.c)).
- Through a tmux client, raw ctrl-j (`0x0a`) is newline without submit and raw CR
  (`0x0d`) submits in the stock provider TUIs.
- A SIGKILLed TUI emits nothing, so only tmux and kernel facts prove liveness.
- Every tmux invocation drops inherited `TMUX` and `TMUX_PANE`, so a gateway
  started inside tmux still addresses the default server.

### Host invariants

1. Every effect on a session is one `if-shell -F -t $N` queue whose guard pins the
   server lifetime and the session ID (terminal effects also the active pane),
   with the effect and a trailing applied marker in the same queue. A refusal
   mutates nothing; a client failure after start means the effect may have run.
   No gateway lock, pre-read or retry substitutes for the guard.
2. One tmux client talks to one server for its life, so a script bracketed by
   equal server-identity records, printed first (`B`) and last (`E`), ran on that
   server; unequal records are `WorkspaceSourceChanged`.
   a focused read admits only the exact session id in that queue. a row or
   confirmed absence names this server lifetime. an absent server or a
   failed read supplies no named absence to branch inspection.
3. Names, titles, launch profiles, dwarves and groups never select or authorize a
   live terminal effect. Recovery alone uses title inference as private restart
   intent after proven loss. Rename, cwd change and agent replacement keep every lifetime-addressed
   operation valid; a new server or a reused ID never matches an old token.
4. skid metadata are session-local tmux user options. A server, global or
   global-window `@skid_*` definition makes format values unattributable, so the
   reader falls back to `show-options -t` per session. Window- and pane-local
   definitions are unsupported and shadow undetected; skid writes none. Malformed
   optional metadata reads absent and is never repaired on read, except the dwarf
   key.
5. One capacity-one, context-aware manager gate serializes inventory
   normalization, creation, rename, group, kill and recovery; an expired waiter
   starts no tmux work. Checkpoint metadata discovery releases the gate, then
   validates its immutable recipe anchor, settings and final observations before
   committing. Terminal reads, input and attachment take no gate: they read
   immutable settings and are guarded in tmux.
6. A mutation is attempted once. Lost completion is `unknown` and never replayed,
   rolled back or compensated; clients reconcile from a later inventory.
7. managed sessions report their worker's status. native codex activity comes
   from its foreground's osc 7501 pane report. visible requests, notices and
   the guarded composer are still read from its screen. native claude reads
   its screen. native agy supplies its last bound activity sample. an ordinary
   shell, a remote shell or an unrecognized foreground has unknown agent activity.
   an unavailable observation distinguishes a timeout, a failed
   foreground sample, a failed worker status read and a worker that reports
   itself unavailable. an account attention reason and optional usage reset
   come from the worker. fleet account quota is a separate read.
8. an agent observation is bound to the row's session lifetime, pane and
   foreground process. the host checks the managed worker protocol and
   re-proves the tmux server lifetime after collection.
9. One pane's failure or refusal never fails another pane or the inventory. Only
   required facts (the tmux snapshot, normalization, the lifetime proof, the
   budget) fail a host's inventory.
10. inventory projects the live terminal. explicit passage review reads visible managed
    provider items on request and binds input to the exact foreground and thread.
    recovery records the thread id reported by the observed worker and its
    provider and account. the host checks writer ownership before reopening it.
    account quota reads follow [§9](#account-quota-and-usage). the qualified
    provider diagnostics use typed conversation controls. the account daemon
    or supervisor is a separate read from the managed worker's process.

### Inventory

`GET /v1/sessions` runs under 5 s, covering admission, normalization, enrichment
and projection; a late or failed required step is `500 InternalError`, never a
partial answer.

1. Read: one `-N source-file -` script prints `B`, an inherited-definition probe
   (`show-options -q` at `-s`, `-g` and `-g -w` for the six session keys), one
   `list-sessions -F` record per session (eight builtins and six keys as
   `#{q:@skid_…}`), the probe again, then `E`. Any probe line triggers one more exec
   reading local options per session. Fields are `#{q:}`-quoted with an unescaped
   `|` terminator and decoded before record boundaries; duplicate IDs and bad
   required fields are rejected; a transcript is bounded at 8 MiB, and overflow
   fails rather than truncates ([inventory parser](../internal/tmux/inventory.go)).
2. admission: inspect and prove native management for each new server lifetime,
   including an empty server, before stamping its epoch and reading it again. the
   remembered lifetime is a hint; the brackets are the proof. a managed empty server
   succeeds with `sessions: []`; absent, unavailable or unmanaged service is
   `503 TerminalServiceUnavailable`. a server that vanishes or is replaced after
   admission retains its source/target error semantics.
3. Normalization, under the gate: dwarf repair, then automatic naming. A write
   projects only when tmux printed its applied marker.
4. projection, outside the gate: sample the foreground of each row. observe
   native screens, native agy reports and managed worker sockets under one
   shared two-second deadline. ordinary shells and ssh or mosh connections
   carry an unknown agent status.
   re-prove the tmux server lifetime after the collection.
5. Envelope `{machine:{handle, platform}, observedAt, recovery, profiles,
   sessions}`; `observedAt` is taken after normalization; rows arrive in numeric
   tmux-ID order, and clients own display order.

A row is `tmuxId, activePaneId, tmuxName, nameMode, identityToken,
character{key,displayName}, attachedClients, terminalStatus, status` plus optional
`launchProfile, agent{paneId,pid,startIdentity,provider,profile?,label?},
connection{transport,id?}, objective, group, cwd, foreground, foregroundUnknown`.
an agent's `label` is present exactly when its `profile` is. for an agent with a
supported provider and the current session protocol, clients refuse a row that
breaks this, which fences its machine as any invalid row does. `status` is the
host-rendered presentation ([status presentation](../internal/api/status.go)). A
row describes the current window's active pane. optional `rawPanes` lists every
verified skid shell in the session, with its pane id, generation, window id and
indices, cwd, tmux's current command name, and `foreground`. `foreground` names
the program holding a pane's tty and is absent while the pane's interactive
shell holds it at its prompt. an inconclusive sample carries `foregroundUnknown`.
an imported pane carries these fields at row level. owned panes carry them in
`rawPanes`, since every pane of a session shares one row. a connection row
has no agent or cwd.
`attachedClients` counts direct workspace clients plus viewers of its owned
panes. each shell’s permanent tmux anchor contributes zero. a profile
is `{key, label, provider?, accountScope?}`; inventories carry `profiles: []`,
never null.

clients request `Skidbladnir-Status-Protocol: screen/1` to read independent
activity, interaction and notices. native codex uses source `codex_pane`.
a request can coexist with known activity. an error or interruption
describes the displayed turn. a clipped or conflicting sample retains the facts
it establishes. these observations carry no managed decision id.
inventory, creation and inspection default to the v0.38 status contract for
older clients. the desktop browser, human cli output and android request
the screen facts. scripts opt in with `--json=screen/1`. an older gateway
returns the status it supports.

inventory only displays objectives that meet the creation rules below. reading an
invalid objective leaves its original tmux option intact.

inventory rows, creation receipts and remote terminal contexts take an observed
agent’s profile key and label from the same settings snapshot. a later observation
can show a renamed profile or omit a profile that no longer matches the process.

### Creation

create an agent with `PUT /v1/agent-sessions/{launchId}`. the request names
the session protocol, profile and folder. a saved conversation adds its
provider, account and thread. `GET` on that id observes the birth. first
input has its own id. people and jarvis use the same route. [launch contract](managed-session-parity.md)

`POST /v1/sessions` creates an ordinary terminal with `kind:"terminal"`.
`POST /v1/sessions/{tmuxId}/shell` opens a terminal beside an existing
session. both terminal routes return `201 {observedAt, session}` and work
with zero agent profiles.

1. Validation precedes any tmux effect: cwd (exact `~` or `~/…` under the service
   home, else absolute, cleaned, at most 4,096 bytes, no C0/C1, U+2028/2029 or
   bidi controls, an existing searchable directory), a profile of this host's
   current settings, a name matching `^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$` and unused,
   an objective of 1–240 unicode scalar values in NFC, excluding C0/C1 controls,
   U+2028, U+2029 and bidi controls, and a canonical group label. A present but empty name, objective or group is
   invalid; null is absent. Optional model (1–255 UTF-8 bytes) and effort (1–64)
   reject controls and edge whitespace. the execution host resolves the router
   alias, native executable, worker and qualified launch options before tmux
   creation. an unsupported agent profile reports setup required.
2. One `new-session` queue creates the session, stamps the epoch if absent, sets
   `@skid_profile` (agent only), `@skid_auto_name_b64` (omitted name only),
   `@skid_character`, the encoded objective and group when supplied, and prints the
   identity. An omitted name is the smallest free `skidbladnir-<profile>-<N>` or
   `skidbladnir-terminal-<N>`, in automatic mode.
3. The pane runs `skidbladnir terminal-exec <b64url cwd> <launch> <b64url shell>`
   as direct tmux argv, and the tmux client runs in the cwd so tmux stores it for
   later windows. terminal-exec drops inherited `SKIDBLADNIR_*` launch markers,
   sets `SHELL`, `SKIDBLADNIR_SHELL=1` and `SKIDBLADNIR_STARTUP_{PID,CWD,HELPER,AGENT}`,
   and execs the configured bash or zsh as a login shell. The reason: tmux expands
   cwd formats, falls back after a failed directory entry, substitutes an invalid
   default shell and parses trailing semicolons, and encoded argv meets none of
   those. A shell removed after settings were applied fails only that pane with
   `terminal startup failed`; the host reports `invalid_host` at its next settings
   commit.
4. `shell-init`, sourced at the end of bash and zsh login startup, runs once in the
   intended shell before its first prompt: it removes itself and the startup
   variables, enters the cwd (on failure it reports and stays home), and for an
   agent launch requires tty stdin and stdout. the shell runs the host-built
   launch command once. the worker runs in the foreground and its exit returns
   control to the shell.
5. the router selects the profile's account and rechecks the executable and
   worker at dispatch. model, effort, additional directories and the exact
   resume target enter through the managed launch contract. the selected
   provider and its worker supply the effective settings.
6. shell-here reads the source once (lifetime, active pane, its PID and cwd, local
   group), refuses an SSH or mosh foreground or an unavailable cwd with
   `WorkingDirectoryUnavailable`, and creates a terminal there in that group, its
   queue guarded by the source lifetime, so a vanished source or a new server
   creates nothing and starts no server. The two sessions are then independent.
7. Outcome ([dispatch](#gateway-wire-invariants), item 3): failures before tmux
   accepted the command are definite (`dispatch:not_sent`). After acceptance any failure is `500 dispatch:unknown`,
   with `target{tmuxId,identityToken,paneId}` once the complete target was read
   back; nothing is retried or cleaned up. `201` proves an observed session, not
   shell or provider readiness; its status usually precedes the provider's first
   draw.

### Attach and handoff

both shell creation actions start a login shell in a single-pane session on the
host's private tmux server. its workspace pane holds a permanent attached client.
the shell inherits the outer workspace's tmux identity and its history limit at
birth. direct ssh and mosh retain native navigation. a shell created outside skid
is available through direct tmux. a custom tmux binding that reads the outer
pane's cwd sees the anchor's directory after the shell changes directories.

1. the authenticated `GET /v1/sessions/{tmuxId}/terminal` request carries the workspace identity and one exact pane binding. skid-created shells use a generation. imported panes use the selected root process identity. the upgrade echoes that binding and the desktop or touch subprotocol. the viewer sends a bounded initial size.
2. the manager resolves the actual pane and its spawn serial. the tmux server checks membership and incarnation when it binds the client. both kinds of visit use the same native pane client and binary pty. its private control stream reports readiness, desktop link gestures and rejected sizes. the gateway sends `Hello` after readiness. disconnect releases the viewer. pane replacement ends the visit and rejects its queued input.
3. the latest explicit visit size sets the pane's geometry. fitting an imported pane can change sibling geometry. focus stays independent. the foreground program owns requested mouse events. native shell history uses tmux copy mode, shared with other viewers of that pane. `ctrl+]` then `d` leaves a desktop visit. doubled `ctrl+]` sends one literal. [control and release contract](native-terminal-controls.md) when other regions are visible, the first `ctrl+]` yields input to [desktop pane navigation](desktop-pane-navigation.md). the mounted stage retains its tty reader. its private duplex connection carries ordered gestures and exact visit grants. the browser owns selection and sends actions to existing sidebar, tab and session owners.

### Naming

1. for a terminal, tmux's `session_name` is the displayed name. An omitted creation name is automatic; a
   supplied name, a saved rename and any unmarked or externally renamed session
   are manual. `@skid_auto_name_b64` holds base64url of the last automatic name:
   automatic exactly while it decodes canonically to the current name. Anything
   else is manual, and a valid marker naming another name is unset by the next
   inventory.
2. inventory reads an owned terminal's application title from its inner pane.
   codex can append the working directory after ` | `. skid removes that suffix
   when it matches the pane's directory. for an enrolled native claude session,
   the foreground process's registered thread can supply a saved custom or ai title
   from the project's journal. this metadata read covers the first and last 64 kib.
   ordinary tmux panes supply their own
   `pane_title`. automatic names use valid UTF-8 of at most 4,096 bytes without controls, bidi controls,
   U+2028 or U+2029; ASCII-lowercased; each run outside `[a-z0-9]` one hyphen;
   trimmed; cut to 64 and re-trimmed. An empty, invalid or non-ASCII-only title
   changes nothing. A current name already equal to the base or one of its valid
   suffixes stays; otherwise the base, then `<base>-s<N>`, then `<base>-s<N>-2`,
   `-3`, … from the inventory's names.
3. A naming write is one guarded queue: lifetime, current name and marker as format
   lookup sees them; automatic renames also check the active pane id, outer title
   and, for an owned inner pane, the outer pane's process id; any
   rename also that no other session holds the name. The rename precedes the
   marker change, so an interruption reads manual. tmux runs with `-u` because it
   sanitizes non-ASCII output under a non-UTF-8 locale; every literal crosses as
   `#{l:}`.
4. `PATCH /v1/sessions/{tmuxId}` `{identityToken, expectedNaming, naming}`, each
   `{mode:"automatic"}` or `{mode:"manual", name}`. Expected automatic accepts any
   current automatic name; expected manual needs that exact current name, which may
   lie outside skid's grammar. Saving the current name while automatic switches to
   manual; automatic resets ownership even with no usable title. `204`, then
   inventory. A changed mode or name is `SessionNameChanged`; a held name
   `SessionNameConflict`; a write failure on a still-valid lifetime is `500` and
   may have applied.
5. managed agents have a conversation id and a display name. an explicit launch
   name takes precedence. automatic naming follows the selected conversation's
   title. until a title arrives, the automatic name is the [identity owner's
   words form](design-language.md#4-voice), for example `claude · work`.
   claude writes its own title to the session journal. for a fresh unnamed
   managed codex conversation, the worker requests one title from the selected
   thread's model after the first user input is admitted. the saved title is a
   fallback for an unnamed native thread. a later manual or native rename takes
   precedence.

### Dwarves

Every returned session carries a valid catalogue key in `@skid_character`.
Inventory repairs an absent or invalid key: among this inventory's least-used
keys, the greatest `sha256(seed NUL key)`, with seed `epoch NUL $N` (at creation,
the minted epoch candidate), written only while the session's format value is the
sampled one. A lost race re-reads once: vanished is omitted, valid is accepted,
otherwise one more guarded attempt; non-convergence fails the inventory. Valid
keys never change; the key survives rename and process replacement and never
derives a name. Only the key persists: clients derive the seal and colours from
it ([design language §11](design-language.md#11-dwarf-seals-procedural-portraits)).
`internal/catalog` embeds the catalogue and panics at start on an invalid or
duplicate key.

### Groups

1. A session belongs to zero or one group: a canonical label in session-local
   `@skid_space_b64` as canonical unpadded base64url. There is no group registry,
   ID, lifecycle, launch context or tmux session group; equal labels group across
   hosts by exact equality.
2. Canonical label: 1–64 scalars, at most 256 UTF-8 bytes, NFC; no C0/C1, U+061C,
   U+200E–200F, U+2028–202E or U+2066–2069; no edge U+0020 and no other Unicode
   whitespace; interior spaces kept. `group.Parse` is the only grammar, and
   metadata and responses carry only canonical text. A write is a draft: the
   gateway canonicalizes it to NFC, then parses (`group.ParseDraft`), so clients
   send drafts as typed ([group parser](../internal/group/group.go)).
   Order: ASCII-case-folded bytes, then exact bytes; unassigned last. Invisible
   code points are admitted ([issue](issues/group-label-invisible-characters.md)).
3. NFC is plain UAX #15: x/text's whole-string normalizer inserts CGJ after 30
   non-starters and composes across a blocking starter, so the label owner reuses
   only its per-scalar tables. Those tables follow the Go toolchain (Unicode 15.0
   before go1.27, 17.0 from it); `scripts/build-host-binary` holds the go.mod
   family. A toolchain move changes equality for newly assigned code points,
   and nothing checks it.
4. `PUT /v1/sessions/{tmuxId}/group` takes exactly `{identityToken, group}` (empty
   clears; absent or null is invalid): one guarded set or unset, `204`, last
   applied write wins, the same value and clearing an unassigned session succeed.
   Any tmux error is `500 dispatch:unknown`; a refusal is `SessionNotFound` or
   `SessionIdentityMismatch`; a bad label is `422 GroupInvalid`, never echoed.
5. Invalid or absent local metadata projects unassigned; globals are never
   inherited.

### Nested sessions

tmux records birth membership, creation admission and proven previous lifetimes.
the child host owns the current relationship. it resolves the live tmux lifetime
and overlays the committed `{parent, revision}` from its branch store. inventory
loads one store snapshot. a held row carries `parentUnresolved` and remains
browsable and attachable. if the store itself is unreadable, inventory marks
every relation on that host unresolved. root creation remains available. a recipe can restore a lifetime, but cannot roll back an
edit. creation uses an exact reservation on the parent. a lost creation outcome
leaves the reservation pending. an untouched root has revision `base`.

a transfer preserves the subtree, terminals and groups. the desktop sends an edit
id, exact child, expected relationship and desired parent. an explicit null
clears the edge locally. a nonblank assignment first acquires the hub's generation
and proves every ancestor through to a root. the destination reserves the exact
generation before the child atomically records the new relationship and its
decision. each participant checks the full grant and its own fences. editing
writes zero tmux options. a clear starts a fresh notification baseline.

the client completes the destination with the child's commit, or fences the child
first and cancels the destination with its abort. a canceled reservation fences a
delayed reserve. the hub releases only on matching terminal receipts from both
hosts. an explicit save can resume bookkeeping for the same operation. settling a
different operation needs a separate decision. an unavailable participant may
hold all nonblank assignments indefinitely. the former parent's exact registration
can be cleaned up later and does not hold the slot. if an exact unlink arrives
while its reservation is pending, the destination remembers the retired
generation through restore. completion still acknowledges the child decision
and leaves that generation absent from the live children.

the clients classify each registration by its child's authoritative relationship,
after proven recovery mappings. matching parent and revision means live. a
disagreement or proven permanent absence means obsolete. an unavailable or
undecided child blocks close. preview observes each host and lists every live
target. confirmation revalidates the plan, takes mode-bound fences, prunes the
obsolete generations and closes leaf first. an unprepared raw close refuses a
parent or undecided membership. uncertainty stops dispatch. a delayed unlink
cannot retire a later registration for the same child.

branch writers preflight protocol 3. the managed agent cutover fences previous
callers before they can reserve a parent for a rejected legacy launch. the host
requires the protocol on branch operations, parented creation and fenced close.
older writers receive `409 BranchProtocolMismatch` before dispatch. ordinary
root terminal creation remains available.
the branch route accepts `inspect`, `reserve`, `complete`, `prepare`, `release`,
`unlink`, `set-parent`, `edit-status` and `abort-edit`. the wire types are in
[branch.go](../internal/api/branch.go).

the gateway reads the format-2 branch store. a new workspace publishes its empty
store before its format marker after checking for saved or live branch data.
an unmarked workspace with a saved recipe, branch decisions, an interrupted
conversion or live family metadata requires the signed v0.34.0 gateway. pause
branch writers and run that release with the original private state and tmux
lifetime, then retry. pre-cut close fences remain held after conversion and
across restore.

### Remote context

1. Inside skid shells and tracked inbound connections, `terminal-context-init`
   defines `ssh` and `mosh` functions, unless the user has one, that mint a
   128-bit connection ID and pass it as `SKIDBLADNIR_CONNECTION` with argv
   unchanged. An interactive remote shell with a TTY consumes the variable,
   registers its session leader and sets `SKIDBLADNIR_TERMINAL_CONTEXT=1` so nested
   shells keep the functions. Forwarding the variable (SSH `SendEnv`/`AcceptEnv`
   or Tailscale `acceptEnv`) is a deployment prerequisite outside skid.
2. A registration `{bootId, pid, startIdentity, tty}` lives at
   `~/.cache/skidbladnir/terminal-contexts/<id>.json` (`0700`/`0600`). Registering
   first prunes other-boot, unreadable and dead records; reads never prune. It
   holds only while the root is the same live session leader on the same nonzero
   TTY on this boot. It records association, never lifetime, status or history.
3. The source row carries `connection{transport, id?}` and hides cwd and agent.
   `GET /v1/terminal-contexts/{id}` answers `{observedAt, cwd?,
   agent?{provider,profile?,label?}, connection?}` (at most 64 KiB, with
   the [inventory's agent identity fields](#inventory)) or `404 TerminalContextUnavailable`.
   A further transport reports only its connection; tmux or screen in the
   foreground is unavailable; every read is bracketed by an equal process sample.
4. Clients resolve a marker across every paired peer in one 2 s pass, following
   onward connections up to 8 hops with a cycle stop; exactly one answering peer
   matches, none or several is `remoteUnknown`. Remote facts describe; the source
   keeps attachment, availability and every action, and no gateway calls another.

### Host interfaces

| tmux option | Scope | Value | Written by |
| --- | --- | --- | --- |
| `@skid_server_epoch` | Server | `v1-` + 32 hex | Creation, first admitting inventory, recovery |
| `@skid_character` | Session | Catalogue key | Creation, inventory repair, recovery |
| `@skid_auto_name_b64` | Session | base64url automatic name | Creation without a name, naming; unset by recovery |
| `@skid_space_b64` | Session | base64url label | Creation, group route, recovery |
| `@skid_family_b64` | Session | birth parent, creation admission and verified prior lifetimes | creation and recovery |
| `@skid_profile` | Session | Launch profile key | Agent creation |
| `@skid_objective_b64` | Session | base64url objective | Creation |

| Entrypoint or variable | Contract |
| --- | --- |
| `skidbladnir terminal-exec`, `agent-exec`, `terminal-context new\|register` | Private; one producer each in this binary or its shell integration |
| `shell-init`, `terminal-context-init` | `deployment/providers`, sourced by installed shell blocks |
| `SKIDBLADNIR_SHELL=1`, `SKIDBLADNIR_STARTUP_*` | Set by terminal-exec, consumed once by shell-init |
| `SKIDBLADNIR_CONNECTION`, `SKIDBLADNIR_TERMINAL_CONTEXT=1` | Connection marker and nested-shell scope |

| Package | Owns |
| --- | --- |
| `tmux` | Every tmux invocation: guarded effects, inventory, explicit text capture, attachment, workspace capture and reconstruction, literal encoding |
| `sessions` | Lifetimes and token admission, inventory normalization and projection, creation, naming, dwarves, group writes, terminal targets and input, recovery policy |
| `agentcontrol` | worker status collection, inspect, explicit terminal input and managed peer addresses |
| `agentruntime` | Profile resolution, provider recognition, account attribution and scope |
| `process` | Kernel foreground, environment, cwd and boot identity: Linux `/proc`; Darwin `KERN_PROC`, `KERN_PROCARGS2`, `proc_pidinfo` and `proc_pidpath`, never parsed `ps` |
| `group`, `catalog` | Label grammar and order; the frozen dwarf catalogue |
| `terminalcontext` | Connection registrations |
| `quota` | host-local codex observation and confirmed grant redemption, claude cache observation and bounded native usage requests |
| `workdir`, `pressure` | Directory admission, listing and search; pressure sampling, policy and history |
| `checkout` | Git reads of the folder a pane stands in, and their document |

sessions imports neither agentcontrol nor quota; the gateway composes them. Log
events: `Session.Created`, `Session.Killed`, `Terminal.ObservationFailed`,
`Terminal.CleanupFailed`, `Workspace.RecoveryChanged`.

### Host accepted limits

- five-second sampling misses brief transitions.
- Names follow titles only while some client inventories the host; titles lose
  punctuation and Unicode; a rename away and back between samples is undetectable.
- Window- or pane-local `@skid_*` definitions shadow undetected.
- Remote context is unknown without forwarding, integration or a unique answer,
  and unavailable under an inner tmux or screen.
- recovery residuals live in its spec.

## 7. Observation and agent control

### Terminal observation

the gateway samples status only from the selected managed worker's socket.
an ordinary terminal, including an old provider pane, carries unknown agent
activity and interaction. ssh and mosh keep their connection metadata.

the inventory collects managed status under one deadline. inspect admits its
exact lifetime and pane, then queries the worker for status and, when requested,
managed review controls. a socket failure or deadline returns an unavailable
status. the gateway logs its reason and duration without screen content.

the gateway and go clients share [status presentation](../internal/api/status.go).
account quota comes from the account usage routes.

### Terminal control

`POST /v1/sessions/{tmuxId}/terminal/{op}` takes `{identityToken, paneId}` and only
that op's members; the gateway checks shape and bounds once. Every op runs under
10 s, and each tmux command stops waiting 100 ms after its context ends.
raw text, keys and interrupt-and-close apply to ordinary terminals. managed
conversation input and controls use their typed routes.

| Op | Members | Result | Contract |
| --- | --- | --- | --- |
| inspect | `explain?` | `{terminalStatus, diagnostics?:{rules}}` | Fresh resolve, one sample, 2 s; `rules` present iff explain, possibly empty; a failure after admission is `200` unavailable |
| read | `maxBytes?` 1–32,768, default 16,384 | `{text, source:"terminal", scope:"terminal_history"\|"visible", truncated}` | The visible screen under an alternate screen, else the retained tail; a foreground change across the read is `TerminalUnavailable`; the newest text fitting one response |
| address | `foreground?` | `{sender,digest}` | Resolve a named pane and its recognized foreground; a launch stamp must match the current process |
| text | `text` | Write receipt | Deliberate paste and Enter |
| keys | 1–16 of `enter escape ctrl-c up down left right tab backspace page-up page-down` | Write receipt | Deliberate keys |
| close | `closeId?, protocol?` | `{interrupt:written\|not_sent\|unknown, terminal:closed\|not_closed\|unknown}` | Validate the lifetime, send ctrl-c once, end owned connections, delete the exact session |

Text is nonempty valid UTF-8 of at most 32 KiB, without NUL. `DELETE
/v1/sessions/{tmuxId}` takes `{identityToken, closeId?}` and closes without the
interrupt: one guarded `kill-session` queue after the gateway closes its owned
connections, answering `204`. Only the selected session is removed; shared windows
or processes of a tmux session group may survive. There is no working or idle gate:
the guarantee is the exactness of the target, not semantic safety.

1. Input is staged in a unique tmux buffer before the final foreground
   revalidation; paste (bracketed) and Enter run in one guarded branch that also
   requires a live pane; a refusal runs neither, and cleanup removes only that
   buffer within 1 s. raw text and keys require the exact active pane of an
   ordinary terminal.
2. Bytes written prove terminal delivery only, not a program's or provider's
   acceptance, submission or completion. Ctrl-C and closure prove no cancellation.
   No step joins job control, the screen read and consumption, and no supervisor
   pretends to.
3. close inside its 10 s: validation ends 2 s before the deadline; the interrupt
   gets at most 2 s, ending by deadline − 8 s. an unsuccessful or uncertain
   interrupt stops the close before deletion. connection cleanup gets at most
   6 s, keeping the last 2 s for guarded deletion. cleanup failure is logged
   and the exact still-matching target can close. `not_closed` means refused
   before deletion and `unknown` means possibly deleted. Closure proves nothing about
   shared-window, background or remote work.
4. wait is a client loop over inspect: capture the target once, sample at once and
   every 5 s, 60 s by default, at most 1 h, checking the
   [wait predicates](../internal/fleetclient/wait.go). An unavailable sample fails the wait; `TerminalTargetChanged`,
   `SessionNotFound` or `SessionIdentityMismatch` end it `target_changed`. Provider
   exit or restart in the same pane is the same target.

peer replies resolve an exact managed foreground and reserve a direct managed
note. the address binds the machine, pane and process identity.

people, peers, asides and jarvis use the same managed session. the execution gateway reserves each launch uuid and claims the provider, account and thread before resume. an ambiguous native writer blocks a conflicting managed launch. a fresh terminal has a separate terminal-only creation route.

the conversation home reserves an input or control uuid before the execution worker contacts the provider. enter starts or steers. tab queues a distinct turn. the worker serializes native queue admission where a provider can combine queued messages. live provider requests carry their own targets. clients show approvals and current work from the worker's observations. on loss, observing the original uuid can recover an action. a return includes the actual native turn and accepted user item. the caller checks its length and sha256 before acknowledging it. [managed session contract](managed-session-parity.md)

Accepted limits: terminal input is not atomic with consumption; remote panes get
generic controls only.

### passage review

a session's lifetime handle names a collection. its home gateway owns stable mark
numbers, revisions, outbound reservations and returned receipts in one private
document. multiple machines can supply passages to one collection. the source
gateway freezes a bounded terminal capture, provider page or checkout diff.
android can also freeze visible screen text, including tmux borders and wraps.
only a source that observed a pane or a provider item can identify it as such.

the home reads each mark and its delivery state at the same collection revision.
a client may name up to 16 mark id/revision pairs it holds for this page. for an
exact match the home returns the reference and current state. otherwise it
returns the full mark and state. the client resolves references against the
values it offered. pages contain at most 16 entries and fit the one-mib
response budget. a change before the next page invalidates its cursor. readers
publish after the last page. note conflicts still read the individual mark.

a selection names half-open utf-8 byte ranges on displayed grapheme boundaries.
keeping it copies its words, nearby lines and origin to the review home.
a device keeps its draft segments and caret privately. a quote segment carries
the revision it cites, so reopening it survives edits, mark deletion and an
offline origin. a desktop note, search or question caret follows the displayed
character when an edit joins its two sides. reopening a question uses the same
boundary for its saved byte offset.
the checkout host resolves the displayed worktree and row before
reading a diff. the retained hunk records its paths and base at capture.

review requests admit 64 kib of encoded json. each send admits 32 kib of
expanded utf-8. clients may drop surrounding context to fit a keep, preserving
the selected words, source offsets and omission labels. a review response
admits 1 mib so a client can reopen a turn containing both its original
evidence and its frozen outbound input.

before sending, the device saves its action id, payload digest and originating draft revision.
for a private draft it sends the rendered text and revision. the caret and surrounding
quotation context stay on the device. for shared marks it sends their ids and revisions.
the home resolves those marks and freezes the exact outbound input for either send.
once the phone commits the home digest, it keeps only the target, mode and observed
root or editor revision from its request. a missing home reservation can no longer
be recreated. older witnessed actions shed the same bytes on the next notebook save.
the paired client carries the frozen input to the destination, which persists a claim before contacting
the actor. only the caller that confirms a new destination claim may dispatch
the input or launch the aside. a retry observes any existing claim. another
client can read both records using the same id. receipt
custody, provider acceptance and ambiguous contact have different effects.
queueing preserves the draft. provider acceptance clears only the exact
submitted revision. a lost reply permits observation of the existing action.
an explicit resume uses the original id and bytes when the destination has no
claim and the home has never seen a receipt. after custody, the destination
consults the original worker even if another pane has focus.

choosing or canceling a destination restores the invoking field or list, caret
and scroll. destination inspection leaves the editor usable and sends nothing.
recovery follows the recorded action. queued or claimed deliveries allow
inspection. an unknown delivery also permits explicit local archive. retire
the choice after the local save succeeds. a late receipt updates its original
action and returns focus only if the same chooser opening still owns it.

managed launch is opt-in for an eligible profile. the worker owns the prompt,
its caret, approvals, queue and provider connection. direct input binds the
actual receiving root. queueing reserves a separate root at the next idle
boundary. an insert checks the editor revision and leaves the text in the
prompt. a stock editor offers literal paste only when its foreground and
composer can be verified before the paste and its literal contents observed afterward.

an aside is a separate supervised managed session. excerpt mode receives the
selected evidence. history mode uses a completed provider cutoff and can see
the rest of that turn. the passage retains the source profile and directory
for confirmation after the original session closes. the source attests the
selection and the child checks its own history and effective settings. its
tools see the live checkout. the claude worker indexes row addresses from the
native journal in memory. paging reads the requested rows. a historical child
opens the source journal once to locate and verify its selected occurrences
before asking the provider to fork. later native replacement metadata can
affect how retained tool results appear in that fork.

the client establishes branch membership before sending a question. if the
bound child's target makes the encoded input too large, the home records
the refusal. the child stays supervised and can receive a shorter question.
the home turn get takes no query parameters and immediately returns the turn
and its collection revision. the execution host’s result get takes an optional
page offset and waits up to six seconds for the sealed answer.
after each answer page put, the home returns the next durable byte offset and
collection revision. a sealed answer also carries its result metadata, and
`acknowledged` is true once the home has recorded the execution host’s
acknowledgement. a reader keeps the question and launch from its full turn.
the home retains sealed results from the execution host. deletion waits for
verification at home, acknowledgement at the execution host and settlement of
the supervisor admission. stopping names the active root. folding an answer
returns to the passage and leaves the child available in the terminal list.

## 8. Workspace recovery

The [recovery implementation](../internal/sessions/recovery.go) owns the recipe,
the restore algorithm and the failure vocabulary. The contract:

1. the recipe guides reconstruction after proven server loss. on a gateway
   restart, reconcile surviving panes with the durable lifecycle store.
2. Loss is proven only by a changed boot identity, or the saved server PID absent
   or reused (kernel start identity). A missing socket or a failed observation
   proves nothing.
3. restoration targets only a managed empty server, after validating destination
   readiness/settings and durably claiming the confirmed schema-2 recipe
   (`attempted=true`), and rebuilds final panes at their
   saved local cwds. the checkpoint takes a managed thread id from the live
   worker and verifies its host writer. on restore, the lowest eligible pane
   gets the first claim on that provider, account and thread. a conflicting
   holder, missing id or unavailable profile produces an explained shell.
   a lost ordinary terminal returns as a shell. links to a reconstructed
   window use its fresh tmux id even if the staging index changes. the final capture checks a classic tiled
   layout against the same bounds, nested splits and mapped panes on tmux 3.8.
   json layouts retain their additional fields, including previous-pane order.
   Reconstruction is never merged, rolled back or replayed.
   an absent/unavailable destination delays until the existing tick without consuming
   the claim; unmanaged destinations refuse reconstruction. recovery never starts tmux.
4. One writer holds a flock on `workspace.lock`. Recovery starts after the listener
   and reconciles every 30 s and after each confirmed create, shell, rename, group
   and kill. Source admission precedes required epoch/character preparation;
   checkpoint captures then read without mutations and preserve actual tmux names.
   Automatic naming belongs to inventory. Provider reads run outside the manager
   gate within a 2 s sub-budget of the existing checkpoint deadline. Final source/graph/process/settings
   validation and durable publication run under it. capture compares sessions and
   windows by native id, links by slot and target, and panes by native index.
   renaming a session can reorder tmux’s listing without changing that graph.
   A checkpoint failure never
   changes a confirmed mutation's outcome.
5. Every inventory carries `recovery {state:"tracking"|"recovered"|"delayed"|"broken",
   savedAt?, failure?{at,phase,cause}, resume?{requestedPanes,
   skippedAgentPanes}, notice?{summary,action?}}`. Counts occur only in recovered
   and mean startup dispatch, never provider success. `savedAt` is the
   capture time of the last confirmed recipe. Ordinary observation/preparation/save
   failures delay until a fresh attempt on the tick; failure never proves loss.
   Broken latches startup ownership/admission failures, positive source conflicts,
   failed restoration preflight/claim and any post-claim failure for the process
   lifetime. The host renders `notice`, clients add the host and the local save
   time. Failed recovery leaves live inventory
   authoritative, and clients never use a recipe as inventory or revive old
   terminal authority from it.
6. The first restored checkpoint seeds only dispatched targets as recipe intent;
   the next ordinary capture replaces them. Schema 1 is rejected. Cutover retains
   the old recipe separately and arms a fresh schema-2 baseline while tmux lives;
   no migration or compatibility reader exists.

## 9. Quota, pressure, directories and checkouts

### Account quota and usage

1. the hub's accepted configuration owns the ordered list of codex and
   claude profile names. the one quota projection returns a row for each
   name, even without a reading. two aliases retain two rows. distinct
   verified accounts for one name yield one `account conflict` row with no
   amounts or actions. machine names, home scopes, seat ids and transport
   messages stay out of quota presentation.
2. `GET /v1/quota/v2/profiles` reads the projection through any enrolled
   gateway. foreground refresh can request detail for visible keys. the
   answering gateway groups requests by verified seat. internal GET
   `/v1/quota/v2/host/observe` reads locally, with an optional profile key for
   detail. codex reads use the existing app-server unix socket, bracket the
   native quota request with login observations, and cap the exchange at
   five seconds and native frames at 4 mib. summaries skip grant detail.
   the gateway leaves tokens alone and starts no codex daemon. cloud quota
   belongs to the verified provider account. a codex seat is one provider
   user and workspace. claude uses its verified native account id.
3. for claude, the gateway reads `~/.claude.json` for the default profile and
   `<profile home>/.claude.json` for a named one. claude's nonempty
   `<profile home>/.config.json` takes precedence. if redirecting claude to
   `~/.claude` would select a second, distinct global config, the gateway
   marks that default profile unavailable. the footer knows its actual
   `CLAUDE_CONFIG_DIR` and reads the file claude selected.
   `cachedUsageUtilization.accountUuid` must match `oauthAccount.accountUuid`
   in the same file. a matching cache with a positive, nonfuture `fetchedAtMs`
   independently dates the facts in `utilization.limits`. unique unscoped
   `session` and `weekly_all` rows supply general fields. one model-only
   `weekly_scoped` fable row supplies its own fields. duplicate rows supply
   no facts for that meter. a percentage of zero is a measurement.
   `resets_at: null` clears the deadline. an omitted or malformed field
   leaves its last observation intact.
   [profile file location](https://code.claude.com/docs/en/claude-directory) ·
   [model-scoped usage rows](https://code.claude.com/docs/en/agent-sdk/typescript#sdkusagereport)
4. a home scope is `sha256(provider NUL canonical home)`. current
   computer enrollments author bindings for their own profiles. the fleet
   id and applied config revision must match the viewer's accepted fleet
   and revision. verified switches replace bindings. sign-out and proven
   incompatible identity clear them. incomplete reads leave their last
   established identity intact within the same scope. a configuration
   edit can leave a profile temporarily unknown while bindings resume.
5. gateways exchange dated account facts and their own binding snapshots
   at startup and once per minute through authenticated
   `GET /v1/quota/v2/host/evidence`. passive exchange reads saved facts,
   including facts previously observed on other computers. it starts no
   provider process and calls no peer. a gateway can project a reading
   after the original observer disconnects when it retained both binding
   and facts. the claude formatter uses only local files and suppresses
   amounts for a known configured profile in conflict.
6. quota evidence retains each measurement's original time through reads,
   saves and exchanges. claude amount and deadline fields merge by native
   fetch time. codex retains coherent window pairs, per-meter values,
   measured count and detail independently. codex orders measurements by
   gateway utc time, with detail, then stable origin, then canonical
   sample content breaking ties. ordinary host clock synchronization is
   required. a newer count and the newest different count invalidate
   older terms even after a delayed count change back. zero clears expiry.
   positive balances need one complete matching detail for a known next
   expiry. earlier incomplete or expired terms never establish it.
7. a matching native cache under 60 s old with at least one admitted fact
   satisfies demand. otherwise a full usage read may start one attempt per account
   and host in configured home order. starts are at least one minute apart.
   failure or an unchanged measurement holds that account for five minutes
   from completion. retries require new usage demand. one attempt has a
   separate 30 s process budget. its gateway owns cancellation, group cleanup
   and join. each process has a 1 mib output limit.
8. the gateway resolves the native install under `~/.local/share/claude/versions`.
   `auth status` verifies the existing first-party pro, max or team login,
   config directory, organization and expiry. host and hybrid managed policy
   preclude a read. claude applies the team's own server-managed policy, which
   may run organization hooks. a personal remote-policy artifact precludes a read.
   the control process runs in safe, restricted mode with strict mcp configuration,
   empty tools, disabled session persistence and a clean environment.
9. the gateway sends two stream-json control requests. a successful `initialize`
   reply admits the experimental `get_usage` with `skip_behaviors: true`. each
   reply must match its request id. the second must report account limits for
   the verified plan, zero model cost and api time, and empty model accounting.
   skid sends no user message. a successful read requires clean process exit
   and a newer measurement under 60 s old for the same login and settings. an
   unsupported control or stale cache takes the ordinary failure backoff.
   diagnostics contain no account content.

10. `GET /v1/quota/v2/profiles/{key}/prepare` selects a reachable
    matching installation privately and returns its fresh direct count and
    individually valid grants. replicated terms inform the display. the
    fresh direct observation authorizes review. the client presents the
    account and exact terms, defaults to cancel, and retains the private
    machine, home, seat, measured count and detail order.
11. `POST /v1/quota/v2/profiles/{key}/redeem` goes directly from the
    confirming client to that gateway with the private pin and request uuid.
    the gateway checks currently known binding, conflict, count history and
    terms, then checks the native seat, count and grant on the same socket
    used for the provider write. preflight takes up to five seconds, inside
    a thirteen-second gateway and fifteen-second client budget. a conflict
    still in transit or an external switch after native preflight can arrive
    too late. [native reset parameters](https://github.com/openai/codex/blob/rust-v0.171.0/codex-rs/app-server-protocol/schema/typescript/v2/ConsumeAccountRateLimitResetCreditParams.ts)
12. a definite refusal sends nothing. the client dispatches at most once.
    a missing reply means `outcome unknown`. clients retire actionable
    terms and keep the typed outcome under the reviewed profile and
    account. reconnecting and refreshing only read. the entire quota
    subtree cuts over together. previous-format peers contribute no
    bindings or measurements, and previous clients cannot spend.
    qualification uses only synthetic grants.

### Pressure

`GET /v1/pressure` returns `{unsupported, current, history}`, sampled in process
every five seconds. Both platforms report CPU, normalized load, swap and disk.
Linux also reports memory available and CPU, memory and I/O PSI; Darwin reports
native system memory pressure (`Normal | Warning | Critical`). Linux's
`unsupported` set is exactly `memoryPressure`; Darwin's is exactly
`memoryAvailablePercent`, `cpuPsiSomeAvg60Percent`, `memoryPsiFullAvg60Percent` and
`ioPsiFullAvg60Percent`. `unsupported` is sorted, unique and constant for a running
gateway; `missing` holds only supported signals that failed; absent metric keys
equal the union of the two.

Warm/hot thresholds: memory available 15%/8%, disk 15%/5%, normalized load
1.0/2.0, CPU PSI some avg60 20%/50%, memory and I/O PSI full avg60 1%/5% on Linux;
Darwin's warning is warm and critical hot. Required inputs are disk and load plus
Linux memory and PSI or Darwin memory pressure; a missing required supported
signal yields level `Unknown`, an unsupported one never does. CPU and swap are display
only. Levels escalate at once and step down one level per continuous 60 s below
the held level. Pressure never blocks creation. History holds at most 180
chronological samples from the last 15 minutes; its last item is `current`.

### Directories

Listing and search admit what creation admits and cache nothing; neither starts
tmux, a shell, an agent or another gateway.

- `POST /v1/directory-listings {directory}` takes a browse token: exactly `~` or
  `~/c1/…/cn` with no empty, `.` or `..` component, at most 4,096 bytes of valid
  text; anything else is `InvalidRequest`. It answers `{machine, directory,
  parentDirectory?, children:[{directory, kind}], omitted}`: the token's immediate
  child directories, read through an `os.Root` at home so nothing escapes it. A
  symlink is listed as `SymbolicLink` when its relative target resolves from the
  link's containing directory to a searchable directory inside home. files, links to files,
  absolute or escaping links are skipped, and unreadable or unsearchable
  directories set `omitted`. Children sort ASCII-folded, then exact. More than
  4,096 scanned entries, 256 children, 32 KiB of path text or a 64 KiB response is
  `DirectoryListingTooLarge`, with no partial result; an unreadable token is
  `DirectoryListingUnavailable`. A listing is advisory: creation validates again,
  and an entry may change kind under it ([FIFO hang](issues/directory-listing-fifo-hang.md)).
- `POST /v1/directory-searches {terms}` runs the `zoxide` found on serve's `PATH`
  (`query --list -- <terms>`): 1–8 terms without whitespace, at most 256 bytes,
  under 1.9 s, stdout at most 64 KiB. It answers at most 64 existing searchable
  absolute paths in zoxide order within 32 KiB, `omitted` when any were dropped; no
  zoxide is `DirectorySearchUnavailable`, an oversized answer
  `DirectorySearchTooLarge`. zoxide's own bookkeeping may update its database on
  query.

### Checkouts

A checkout read says what git holds in the folder a session's active pane
stands in. Its git commands fetch nothing and take no optional locks. Git's
status can run the repository's clean filters.

- `POST /v1/sessions/{tmuxId}/checkout {identityToken, paneId}` resolves the
  terminal target and has a 3 s budget. The report carries `observedAt`,
  `home`, and `folder`, plus `repository` inside git. The folder is the
  checkout root or the pane's folder outside git. Git discovers the root under
  `GIT_CEILING_DIRECTORIES` at the host's home. `worktreeOf` identifies a
  linked worktree, `branch` identifies the current branch, and `head` is
  the first seven hex digits of its commit. `operation` names an in-progress
  rebase, merge, cherry-pick or revert. `default` describes `origin/HEAD` when
  it resolves and `fetchedAt` is the newest `FETCH_HEAD` across the worktrees.
- `changed` counts status records and `conflicts` counts unmerged records
  across the whole stream. `files` retains up to 32 records and 8 KiB of paths
  in Git order. The row identity is `{code, path, from?}`. Line sizes are
  optional `added` and `removed` pairs alongside it. One tracked numstat
  compares the status commit, or the empty tree, with the worktree. Bounded
  Git reads measure untracked regular files up to 1 MiB and untracked symlinks.
  `lineCountReason` records binary, submodule, special, conflict or unmeasured
  rows. Repository `lineCountCoverage` is complete, partial or unavailable.
  The repository pair appears only when every change is accounted for,
  including records omitted from `files`. Measurements completed within the
  checkout budget survive a later file read running out of time.
- `upstream` carries `name`, `ahead` and `behind`. `remoteGone` marks a
  configured upstream whose ref disappeared. `committed` and `pushed` carry
  counts and up to 20 aligned subjects and object IDs. The first walk is HEAD
  excluding upstream and default. The second walks all merge bases of HEAD
  and upstream, excluding default. Shallow history omits the second walk.
  `oldCopies` identifies a remote divergence made entirely of patches already
  on the local branch. A verified merged GitHub pull request can also establish
  that the default branch already carries a squash-merged topic. `pullRequest`
  carries a verified GitHub number, URL, state and optional checks. The checkout
  looks up the configured origin tracking branch by its remote name against
  origin's default branch. An open review takes precedence. Historical matches
  require the applicable head. A review can survive an empty pushed section.
  `pullRequestTarget` identifies that origin, base and tracked head for
  same-target reconciliation after a lost reply.
- `sharedWith` names other sessions in the same checkout. One inventory
  read revalidates the caller's session. Up to eight candidate sessions are
  considered, with one root lookup per distinct descendant folder. The result
  excludes nested checkouts.
- `next` is absent or a singleton for the left footer action. The optional
  `push` object governs the right action. It carries `ready` and, when
  blocked, a `reason`. The host derives outgoing work from the branch's push
  destination and local Git refs independently of the `committed` list.
  `canCreatePullRequest` independently offers `pr` when the checkout can write
  a message, the local tip equals its published origin tip, the pushed range is
  nonempty and a forge read proves there is no applicable review. Staged and
  unstaged edits can coexist with this offer.
  To start an offered write, send
  `POST /v1/sessions/{tmuxId}/checkout/steps {identityToken, paneId, worktree, branch, steps, pullRequestTarget?}`
  with the selected verb as the sole member of `steps`. A `pr` request
  includes the displayed `pullRequestTarget`. The host resolves the pane and
  rereads Git before accepting the verb for the same worktree, branch and PR target.
  A concurrent run on the same worktree yields `CheckoutBusy`. A changed
  worktree, branch or action offer yields `CheckoutChanged`. Acceptance is 204,
  before Git finishes. The report then shows `running{step,since}` or `last{at,steps,failed?{step,line}}`.
  Results live in the host process. A receipt at or after the Git observation
  requires a fresh read before the controls rearm. A lost answer also calls
  for a read. Each write requires a user gesture. Upgrade the desktop and
  checkout gateways together for this contract.
- Git pulls with `--ff-only`. Push sends the current branch to one checked
  destination without force. Edits in the index and worktree stay in place
  while the branch publishes. Tracking refs use Git's remote configuration.
  Distinct repositories use distinct remote names. A push with several
  destinations or an ambiguous target is blocked. The first push of an
  untracked branch sets its upstream on `origin`. A model-backed commit
  prepares its message from a scratch index, the staged change and the
  previous ten messages, then stages on the real index and
  commits with hooks enabled. A commit includes what is on disk at staging,
  including changes by sharers while the message was written. The steps have
  independent time limits and kill their process groups on timeout. Resolve
  submits a direct managed message to the exact pane. pr creation generates its
  text from the published range, then rechecks eligibility and the observed
  Git objects and forge target before sending through the host's authenticated
  `gh`. GitHub uses branch names, and the review follows later pushes. A
  known review stays readable during a same-target checkout write, with
  checks omitted until the forge is read again. A confirmed create URL bridges
  list lag. An inconclusive create calls for another observation of the same
  target, and `pullRequestOutcomeUnknown` reports that the host is idle
  without a confirmed result. The host never resubmits on its own.
- `CheckoutUnavailable` reports Git unavailable, a timed-out read, a folder
  that cannot be read, or Git failing in that folder.

## 10. Gateway wire and errors

Admission, in order, for every request: an unescaped `/v1` path; bearer
authentication; machine binding; no query; a declared body of at most 64 KiB; a
canonical path matching one route (anything else, `HEAD` and trailing slashes
included, is 400). `/v1/fleet*` and `/v1/local/*` go to fleet, which admits its
own; `/v1/notifications/*` go to the hub's notifier.

| Route | Section |
| --- | --- |
| `GET /v1/sessions` | [Inventory](#inventory) |
| `PUT/GET /v1/agent-sessions/{launchId}`, `POST /v1/sessions`, `POST /v1/sessions/{tmuxId}/shell` | [creation](#creation) |
| `PATCH /v1/sessions/{tmuxId}` | [Naming](#naming) |
| `PUT /v1/sessions/{tmuxId}/group` | [Groups](#groups) |
| `GET /v1/sessions/{tmuxId}/terminal` | [Attach and handoff](#attach-and-handoff) |
| `POST /v1/sessions/{tmuxId}/terminal/{op}`, `DELETE /v1/sessions/{tmuxId}` | [Terminal control](#terminal-control) |
| `GET /v1/terminal-contexts/{connectionId}` | [Remote context](#remote-context) |
| `POST /v1/directory-listings`, `POST /v1/directory-searches` | [Directories](#directories) |
| `POST /v1/sessions/{tmuxId}/checkout` | [Checkouts](#checkouts) |
| `POST /v1/sessions/{tmuxId}/checkout/steps` | [Checkouts](#checkouts) |
| `/v1/quota/v2/*` | [account quota](#account-quota-and-usage) |
| `GET /v1/pressure` | [Pressure](#pressure) |
| `/v1/fleet*`, `/v1/local/*` | [Fleet](#fleet-interfaces) |
| `/v1/notifications/*` | [Notifications](#notification-interfaces) |

### Gateway wire invariants

1. Request bodies are `application/json`, decoded strictly (`internal/strictjson`):
   duplicate or unknown members, invalid UTF-8 and trailing data are 400, oversize
   413. an object request rejects a `null` body before dispatch. nullable fields
   may hold `null`, including an explicit null parent. responses are same-release data decoded
   tolerantly. An undecodable response is a lost one, so an observation
   shows that machine unavailable and a possibly
   dispatched mutation is `unknown`.
2. Each JSON document is declared once in Go: `internal/api` holds the inventory,
   session, terminal-operation, profile-usage and error documents and the vocabulary
   they carry (terminal status, name mode, recovery, account quota)
   with the host's status and recovery copy; pressure,
   directory, checkout, notification (`internal/attention`) and WebSocket
   (`internal/terminal`) documents belong to their producers. Kotlin declares its
   own readers by hand; there is no codegen, digest or schema lock. Optional
   members are omitted, never `null`.
3. Errors are `{code, message, dispatch?, target?}`. `not_sent` means no effect
   happened; `unknown` means one may have, and no client replays it. A session
   mutation route's error defaults to `not_sent` unless its handler says
   `unknown`; rename has no default, because its internal error can follow a
   naming effect. `target` appears only on a creation's `InternalError` with
   `unknown`, once the new session's lifetime and pane were captured; a lost
   creation response yields no target, and nothing invents one. Producers own the
   copy (`internal/gateway/errors.go`, `internal/auth`, fleet, notifier); clients
   show it and branch on codes.
4. Status classes: 400 malformed; 401 authentication, with
   `WWW-Authenticate: Bearer`; 404 absent session or context; 409 changed identity,
   name conflict, machine mismatch or refused terminal input; 413 oversize; 422
   domain validation; 503 terminal service, hub or notification state unavailable; 500
   `InternalError`, content-free, for every unmodeled defect.
5. the terminal websocket takes the inventory identity and shell binding in
   `Skidbladnir-Session-Identity`, `Skidbladnir-Pane-Id` and
   `Skidbladnir-Pane-Generation`. the upgrade confirms both pane headers.
   client text frames are
   `Resize | Detach`, gateway text frames `Hello | Presence | Error`; binary frames
   carry PTY bytes both ways (`internal/terminal`). `TerminalConfigurationUnsupported`
   is a frame, not an HTTP error. One socket owns one tmux client; a write stalled
   for 5 s ends it, and the gateway pings every 10 s, releasing a peer silent for 5 s
   more; there is no replay or gateway scrollback, and any loss means reconnect.
6. Bounds that cross components: request body and terminal frame 64 KiB; geometry
   20–1024 × 5–512 cells. Feature bounds live with their owners.
7. Each request logs one `Request.Completed` with method, route pattern, status,
   duration and error code; no diagnostics enter HTTP documents.

### Error codes

| Code | Status | Meaning |
| --- | ---: | --- |
| `InvalidRequest`, `RequestTooLarge`, `Unauthenticated` | 400, 413, 401 | Admission |
| `MachineIdentityMismatch` | 409 | The machine header names another installation |
| `WorkingDirectoryInvalid`, `WorkingDirectoryUnavailable` | 422 | Creation cwd, by grammar or by existence |
| `ProfileUnknown`, `SessionNameInvalid`, `ObjectiveInvalid`, `GroupInvalid` | 422 | Creation, rename or group input |
| `SessionNameConflict`, `SessionNameChanged` | 409 | Naming |
| `SessionIdentityMismatch` | 409 | The token names another lifetime |
| `SessionNotFound` | 404 | No such session |
| `TerminalServiceUnavailable` | 503 | inventory/create cannot reach an admitted managed terminal runtime; creation is `not_sent` |
| `TerminalTargetChanged`, `TerminalUnavailable` | 409 | exact terminal control admission or availability |
| `TerminalContextUnavailable` | 404 | No live registration |
| `DirectoryListingUnavailable`, `DirectoryListingTooLarge`, `DirectorySearchUnavailable`, `DirectorySearchTooLarge` | 422 | Directories |
| `CheckoutUnavailable` | 422 | Checkouts; the message is one of four sentences |
| `CheckoutChanged`, `CheckoutBusy` | 409 | The displayed checkout changed or a step is running there |
| `NotificationsUnavailable` | 503 | Hub notification state |
| `InternalError` | 500 | An unmodeled defect |

Token admission order: a malformed ID is not found; a malformed or foreign token
is a mismatch; no server or an absent ID is not found; another server is a
mismatch. Create, shell, group, delete and terminal routes answer errors as
`dispatch:not_sent` unless an effect may have run: possibly written input,
possible deletion, accepted creation and failed group writes are
`dispatch:unknown`. Fleet codes are listed under [fleet](#fleet-interfaces).
shell-here retains its exact source's not-found/mismatch precedence; direct terminal
creation and inventory report terminal-service unavailability as 503.

## 11. Desktop clients

the desktop uses the same gateways as the phone. there is no desktop daemon or
durable desktop state. each run reads gateway inventory, the hub's notification
state, `fleet.json` and, beside a session from 162 columns, the shown row's
checkout. the browser presents facts from those observations.

| Owner | Owns |
| --- | --- |
| `internal/fleetclient` | Peer routing from `fleet.json`, one HTTP/WebSocket transport, references and handles, tolerant decoding, handle resolution, remote-context resolution |
| `internal/fleetview` | The shared status projection (`ProjectStatus`) and the shared copy (`ErrorMessage`, `WriteText`, `RecoveryNotice`, `GroupHeading`) |
| `internal/agentcli` | `skid` argument parsing (the only request validator), help text, human and `--json` rendering, exit codes, browser launch, and the private `rail` and `stage` commands including the stage's private typed visit outcome |
| `internal/sessionui` | peers, selection, folds and tabs. the shared desktop frame owns one shown stage tenant, one checkout read fenced by that binding, and paint and input routing |
| `internal/terminalclient` | Bridging a TTY to one exact session over the terminal WebSocket and acknowledging the visit |
| `internal/compositor` | The private browser tmux server: launch, the stage's floating pane and its rectangle (`State().Stage`), pane focus and pointer routing, stage lifetime, popups and every control call |

### managed conversation screen

the worker projects each native item into immutable visible bytes and optional step facts. a step id joins a call to its result without moving either item. body offsets refer to bytes in the complete item, including when the gateway serves a partial window. the worker reports turn state and recorded times alongside the page. the host clock also travels on unchanged responses and stays outside the revision fingerprint.

the terminal derives stretches from main-thread prompts. fold state belongs to the viewer. the reader lays out graphemes, source ranges and inserted marks once per block and measure. painting, hit testing, selection and citations share those rows. expanding work changes which ranges can be selected. a citation keeps its original item and byte endpoints.

the chat budgets its stage for the transcript, composer or request panel. the browser's [desktop frame](desktop-frame.md) places the stage, shared sidebars, window status and keys. an open diff covers the window and may quote straight into the chat. direct managed entry shows only the chat, status and keys. a root stop uses the existing work receipt against the displayed session, pane, thread and epoch.

### Desktop concepts

- **Peer**: one fleet machine as `fleet.json` lists it: label, handle, origin,
  bearer. The roster follows `fleet.json`, re-read every tick; clients never write
  host state.
- **Row**: one session with its peer's label, handle, inventory `observedAt` and
  availability (the peer's current inventory succeeded).
- **Execution context**: where a row's work runs: `local` (this host's pane cwd and
  agent), `remote` (the host that answers for an SSH/mosh connection chain) or
  `remoteUnknown`.
- **status view**: the host's sign and words with browser overlays. a failed
  host's rows read `—`. checking holds the sign and queue place while the host
  is re-read. the hub supplies ready over an idle sign.
- **guest**: the selected lifetime when fleet inventory still lists it but its
  group, queue or search view excludes it. it keeps live facts and action admission.
  the needs-input view admits top-level sessions only.
- **captured target**: a confirmation or editor retains its exact reference,
  session name and listing host.

- **Table**, **rail**, **stage**: the browser alone, the browser beside a visit,
  and the compositor's floating pane holding that visit. The visit has one
  **shown row**. From 162 columns the browser also draws the **right sidebar**
  right of the stage, which describes the shown row. While a tab exists it
  draws the **tab bar**, one line of the tabs ([bar](#browser)).
- **Keys**: tmux's active pane. The rail or the stage has them; the right
  sidebar and the tab bar never do.
- **Compositor**: the browser's private tmux server, absent from fleet inventory.

### Desktop invariants

1. At most once. A write is sent at most once: no retry, no redirect, and requests
   carry no `GetBody`, so net/http cannot resend. Once a write may have left, any
   failure without a definite gateway rejection is `dispatch: unknown`. No CLI or
   browser path repeats an unknown write; a later deliberate command is a new
   write.
2. Exact targets. Every effect is addressed by a captured reference. Names, labels,
   row positions, rendered or shortened paths and provider text never become
   identities, mutation inputs or inferred facts. folds keep captured targets
   through refresh, rename, reorder and pane change. an unavailable or replaced
   lifetime disables its action. the gateway rechecks lifetime and pane.
   the browser indexes current rows by their own lifetime. parent relationships
   may follow a former lifetime to its sole observed owner on the same host
   when a current row does not own that reference. conflicting former claims leave the relationship
   unresolved.
3. One resolution. A handle resolves once per invocation over one complete
   inventory of its scope (`--machine` narrows it). An exact reference needs no
   inventory, except `info`, which reports its row. parent and close handle
   discovery can take an exact match from a successful peer when an unrelated
   peer is offline. branch membership is then resolved at the parent hosts.
4. Tolerant same-release reading. Responses decode with plain `encoding/json`:
   null is absent, unknown keys are ignored. The client checks only what it
   branches on: the answering machine handle, IDs that form a reference, and the
   closed enums (status, name mode, provider, read state, write and close
   outcomes, checkout file codes). A failed check rejects the whole document as
   `protocol_error`, a lost response: the peer reads unavailable and a possibly
   sent write is unknown.
5. availability. attachment needs a listed lifetime and no failed read from
   its listing host. this gates a visit's start. a checking row admits attach and local inspection. effects
   need a current successful host inventory and any hub read still owed for that
   row. a write fences its host's reads until the post-write inventory. a reply
   sampled before the write cannot restore eligibility. a typed access or machine
   identity rejection of a browser read or write invalidates its host immediately.
6. one read per stream. each peer has at most one inventory and one remote-context
   pass in flight. the browser has a hub read, a usage read and a checkout read
   for the shown row. busy reads can
   owe one successor. ticks skip occupied
   lanes. inventory and remote context replies must belong to the current read
   and the same continuous roster membership. a checkout reply must belong to
   the current read, and a new visit fences that lane. starting a visit clears
   the open
   fold. browser reads keep their lanes and ticks during the visit.
7. fleet-wide views. views and suggestions use retained fleet inventory. failed
   hosts keep their last rows and a notice. a healthy host is checking before its first read and after the browser writes to it. a return starts one
   coalesced read of every host and marks no row checking. a switch starts none.
   a checking row keeps its sign and queue place. the caption shows
   `checking` while it fits.
8. ready is the hub's verdict for an idle row with the same observed foreground
   (provider, pid and start identity). after a visit ready follows the return's hub read. a failed hub read removes ready
   and a visit's acknowledgement error leaves the browser's hub evidence intact.
   the cli keeps no notification state.
9. creation. `n`, `N`, `T` and `c` reveal and select the returned lifetime before
   attaching. from needs input or a non-matching group, adoption selects the new
   session's group. failed or unknown creation preserves view and selection, and
   a later attach to a created row does not repeat creation. a closing browser
   does not enter a session it created. a creation that returns while the stage
   has the keys selects and reports the new row and leaves the visit as it is.
10. return and selection. a visit's end keeps the view, cursor and open fold and
    reports an unexpected end against the session and listing host. when the stage gains
    the keys an open fold closes as its escape would and the cursor selects the
    shown lifetime, as a guest when the view excludes it and inventory still
    lists it. if the shown lifetime is ineligible as a guest, the cursor stays.
    a pending write holds input until its receipt. closing retires its proposal
    in the same update that reconciles the rows. every drawn row has a retained lifetime.
    a close receipt with `terminal: closed` removes that lifetime immediately,
    independent of the interrupt result. a successful inventory replaces its
    peer's rows. a roster removal drops the peer's rows. a rebuild follows a
    surviving selection, including its guest if the view now excludes it.
    after removal, pick the first surviving successor in the old view order,
    then the nearest surviving predecessor. if only new rows remain, pick the
    first. an empty view has no selection. movement, a view change or adoption
    ends a guest. a view change keeps a common lifetime or starts at the first
    row. an old enrollment's close receipt can still prove exact loss after
    re-add. fence the replacement's earlier reads when adopting that receipt.
    restart begins at the first row of `all`.
11. Display text. Every external string is sanitized with `displaytext.SingleLine`
    and measured in display cells before styling. Styled fragments never pass back
    through sanitization, which maps ESC to a space. Colour never carries meaning
    alone. `NO_COLOR` keeps the signs and words and strips every style, including
    the work line, the Fable underline and the pointer's underline.
12. A visit starts on `enter`, shift+enter, option+1–9, a click on a tab or
    session name, or a creation. It keeps its reference for life. Each of
    these opens the reader for a managed session.
    Moving the cursor shows, resizes and acknowledges nothing. Keys move by the
    owner's key or click or a visit's end. The rail reads who has them from the
    compositor before each write's result and each input but pointer motion,
    which acts on nothing. Its keys are the
    table's, so beyond a return's read and the right sidebar's checkout read it
    sends only what the table would send.
    Before exiting, terminalclient joins both readers and restores the TTY,
    resetting remote presentation modes and restoring cooked mode.
13. Quota is evidence only: usage never supplies readiness, attention, admission
    or control.

### Desktop pointer acceptance

- In the table and the 28-column rail, each focused vertical wheel event moves
  one visible row, including children. Each horizontal event steps through needs
  input, all and the ordered groups. Both clamp at the ends. Neither visits or
  acknowledges a session. The terminal owns acceleration.
- The first primary click focuses the pane and acts on release if the same
  painted control is still eligible. A visible session name, including clipped
  text and the rendered child suffix, follows `enter` admission. Clicking the
  shown lifetime returns its keys. A disclosure selects its parent and toggles
  its visible direct children. Each complete click on the same disclosure toggles once even
  before the arrow repaints. Another view in the strip and a group heading
  select the exact view and keep a surviving selection or pick the first row.
  Clicking the body of a numbered tab selects it. Clicking its `×` closes that
  slot, including when the tab is in the background. Both controls use the
  numbered shortcut's modal rules and check the slot's target on release. The current view, blank cells
  outside a control, metadata, status signs and overflow counts are inert.
- The painted frame owns pane-cell hit areas, including clipping and overlays.
  A release cannot redirect a press to a replacement. A key or paste that
  reaches the browser, a drag, a resize or focus loss cancels a press; on the
  right sidebar a drag cancels it only off the pressed row. An open sheet owns
  input. A close-branch preview permits vertical wheel over its list. Pending
  or disabled actions cannot dispatch.
- Pointer motion with no button and no modifier underlines the control a
  primary click on its cell would act on: a session name, a disclosure, another
  view in the strip, a group heading, a tab label, its close button, or a
  control of the right sidebar.
  Over a managed reader no tab is underlined: the reader asks
  the terminal for motion only while a button is held. One
  control is underlined at most, and only while the terminal has focus, no
  write or key handoff is in flight and no editor or sheet is open; a tab is
  underlined wherever its click is admitted, over the key map too. The
  underline is single, in each cell's own text colour, and is drawn only while
  the frame paints that control on that cell; a cell with an underline of its
  own, such as a sign whose work continues, keeps it. A name whose terminal target
  changed is another control. Hover ends on motion to an inert cell or with a
  button or modifier held, on a press, release or wheel step the browser
  takes, on a key or paste, a resize, a key handoff, the pane losing focus,
  the terminal's focus changing, and the second tick after the motion. Hover
  needs no keys. It moves no
  cursor, changes no caption, hint, fold or band, sends nothing to a host and
  runs no tmux command.
- Wheel never transfers focus and browser gestures deliver no stage input.
  A subscribed stage receives its own mouse events. The browser's pane takes
  mouse input with or without the keys, and tmux sends it every primary press,
  drag and release on its cells. Without the keys it acts only on primary
  presses and releases over the right sidebar and the tab bar and ignores
  every other press, release and wheel step. A wheel step over a divider, the
  tab bar over a visit or the sidebar does nothing. The stage takes none
  without the keys, and of a drag only one
  begun on it: tmux ends a drag on the pane under the pointer, so the press
  records whose gesture it is. a plain drag over a shell that leaves the mouse
  to the viewer copies the selected stage text on release. in a local desktop
  browser, ctrl+click opens a web link at the shell prompt. a program that
  requests the mouse receives its own gestures. the viewing terminal's
  mouse-reporting override remains available for selection and links.
  The injected outer PTY journey covers native event counts, focus, clipping,
  overlays, target replacement and stage isolation in a 110-column split.
- The right sidebar's controls are part of the browser's frame and follow its
  rules. A press moves no keys and fills the pressed control until release; a
  release acts on it if the fresh frame still holds it, with the same operand,
  where it was pressed and under the pointer. A frame that put another control
  where it was pressed, or took it from under a pointer that still sees it,
  answers `listing changed. click again.`; a control gone to blank, or a
  release off it, does nothing. While a fold or a write holds the list a
  press still fills and its release does nothing. Dragging off the row
  cancels. A press within 300 ms of the last one on the sidebar does nothing.
  The sidebar writes action feedback on the row above its rule, where a
  commit's receipt shows. Session links confirm the shown session, relation and exact
  destination pane before selecting a rail row or guest and opening that
  destination.

### Session family

The tree settles parent edges from the child host's inventory before applying
any view or disclosure. Current lifetimes take precedence over former aliases.
A former lifetime resolves when one session on its machine claims it. The
tree suppresses disputed edges and cycles. The sidebar shows the direct family of
the session on screen. Its checkout report supplies the independent sharer list.

A partial inventory identifies the rows it observed and marks retained rows as
last seen. A family without observed children spends no row when coverage is
complete and shows a quiet inventory indication when coverage is incomplete.
A branch reveal selects and unfolds that branch in the existing rail and
gives it the keys. It preserves the stage and acknowledges no session. Group
views keep the reveal when the branch fits. Search and needs input reveal
through all.

the chat retains a reading-history back link. the sidebar handles structural
family links for either tenant. direct managed entry has no family links and
never lends its tty. one chat owns drafts and pending replies for each open
conversation, and its history owns the saved reading position and focus.

### Desktop interfaces

- **Files**: clients read `fleet.json` (written only by serve) from
  `${XDG_STATE_HOME:-~/.local/state}/skidbladnir`; `--config DIR` selects another
  state directory. The creation default is the hub configuration's
  `default_machine`, else this machine. Opening the browser asks the local service
  to apply the hub's configuration (`POST /v1/local/apply`, 10 s, failure ignored;
  `skid status` reports it).
- **Gateway calls**: every request carries `Authorization: Bearer` and
  `Skidbladnir-Machine`. the terminal websocket adds the session identity and the
  two selected pane headers described in [attach and handoff](#attach-and-handoff).
  request bodies allow 64 kib. inventory and review responses allow 1 mib. other responses allow 64 kib.
  An operation has 15 s, a directory search 2 s, a remote-context pass 2 s, a hub
  call 3 s, a checkout read 5 s. No proxy; redirects are never followed.
- **Remote context**: for an SSH/mosh row the client follows the connection chain
  through `GET /v1/terminal-contexts/{id}` on every unfailed peer
  ([remote context](#remote-context), item 4).
- **Hub**: the browser reads `GET /v1/notifications/state` each tick; a visit sends
  `POST /v1/notifications/handled {slot, episode, readyGeneration}` for the row
  read at entry, and the hub ignores a stale capture
  ([notifications](#12-notifications)).
- **Terminal WebSocket**: the client requires a 20–1024 × 5–512 TTY, sends `Resize`
  before anything else and waits at most 15 s for `Hello` or `Error`. binary frames
  carry PTY bytes both ways. the client ignores `Presence`. desktop visits use
  `ctrl+] d` to send `Detach` for just this connection and `ctrl+] x` to give
  the exact visit to [close review](session-shortcuts.md). only a doubled prefix
  sends a literal prefix. unused suffixes are consumed. bracketed paste reaches
  the guest unchanged. the decoder preserves framed legacy, csi-u and xterm input.
  `skid enter` resends `Resize` on SIGWINCH. browser visits resend it when
  the size settles and differs from the last send. SIGINT,
  SIGTERM and SIGHUP end the visit. Each write has 5 s and is never repeated.
- **compositor.** `skid` starts a private tmux `3.8-skid3` server attached to
  the terminal. `skid rail` runs the browser and `skid stage` runs each visit. The
  server binds `ctrl-]`, Home, End, option with `1`–`9`, the
  primary button with or without option and the plain wheel, and never enter
  with a modifier, which agents use. Option with the primary button reaches
  only the pane with the keys, and only when that pane asked for the mouse.
  The nine option shortcuts go to the rail's pane whoever has the keys, so no
  stage program receives them; while a popup is open it takes them. The server
  records whether the terminal has focus and whether the rail, a window under
  110 columns or the stage's exit ended the visit. the stage atomically publishes
  one bounded outcome per visit. the rail consumes its `kind`, `summary` and
  independent `diagnostics` once. a missing or invalid outcome leaves the cause
  unknown. only a generic post-ready disconnect can be explained by a close.
  The window has one tiled pane, the browser's, always the whole window: the
  browser draws the rail, the dividers, the tab bar and the right sidebar on
  it and leaves the stage's cells blank. The stage is one borderless floating
  pane over them. The first visit makes it, empty, as the server's first pane
  after the browser's, so nothing may make a pane, window or session before
  then; a popup makes no pane. It keeps that id for the server's life and is
  hidden, never destroyed, between visits. Its rectangle spans the window's
  width under 110 columns, starts right of the rail and divider from 110,
  and ends left of the second divider and sidebar from 162. The bottom
  three rows belong to the bar. When the remaining height exceeds five rows,
  the tab bar takes row 0, so a visit has room for a tab from nine window rows.
  The browser reads the rectangle from compositor state. `skid-place` places
  the pane before its program starts and places it again on resize.
  tmux unzooms a window to resize a floating pane, so the pane is placed only
  while a visit is live; otherwise the browser's pane is zoomed over it. A
  primary press gives the stage the keys, or beside a visit from 110 columns
  gives them to the rail on its 28 columns; on a divider, the tab bar or the
  sidebar it moves none. The server wakes the browser when the keys move. The
  checkout popup covers the stage rectangle and keeps the attached pane at
  its current dimensions. The checkout host supplies the captured git text.
  The fetch blocks pane navigation. The browser checks the stage after the
  fetch, and the compositor checks again before opening the popup. A failed
  popup shows a notice. A failed compositor paint ends the browser.
- **Editor**: the folder control and `e` run `/bin/sh -c <editor> sh <folder>` once on
  this computer. The report's folder, the checkout's top or the pane's own
  outside git, is `$1`, never part of the shell text. The child has its own
  session, `/dev/null` on all three streams and the
  browser's environment less `TMUX` and `TMUX_PANE`. One command waits for it
  and never signals it. While it runs the button does nothing; quitting
  abandons the wait and leaves the child running. launching is silent. a failed
  start or a non-zero exit produces a notice. an exit by signal reads status 128 plus the
  signal.

### CLI

`skid --help` (or `-h`, or `skid help`; `internal/agentcli/run.go`) is the command
reference: a section for people, then the automation guide, which ends with every
command's own help. `skid help COMMAND` and `skid COMMAND --help` print that one
entry on stdout and exit 0; `skid help install|update|uninstall` runs that
command's own `-h` (`internal/install`), which owns its text. `skid --version` is
`skid version`, byte for byte; the installer parses it. install/update/uninstall
exit 2 for an owner action-required refusal and 1 for an installation failure;
cleanup failures remain failures. the bootstrap preserves the installer's exit.
dev-server keeps only a
pointer to `skid --help`. Ordinary commands are `list`, `info`, `enter`, `read`,
`send`, `text`, `keys`, `wait`, `stop`, `close`, `start`, `shell` and `group`,
beside the fleet commands of [§4](#fleet-interfaces) and `update`/`uninstall`.

- **Targets**: a handle is `t-` plus the hex of the first 8 bytes of SHA256 over
  `["skid-terminal-handle", machine, tmuxId, identityToken]`. It names a lifetime,
  not a pane, so it resolves to the session's current pane; collisions are not
  promised away, and a selector over an incomplete inventory refuses. `--ref` takes
  a full reference as base64url JSON, at most 4,096 characters, admitted only if it
  re-encodes identically; it pins lifetime and pane, so automation captures it once
  and reuses it. Names are creation input only; any other target text is
  rejected before any effect.
- **Output**: exit 0 only for a confirmed outcome; 1 for any failure, unknown
  delivery, partial list or close, or unmatched wait; 2 for invalid input or a
  missing TTY. `--json` writes one envelope, `{ok:true, result}` or
  `{ok:false, error{code, dispatch, target?}}`, with full refs; control results
  other than close reports are bounded at 64 KiB. For list, the 1 MiB limit
  includes the final newline and applies after filtering and enrichment.
  plain `read` prints the gateway’s complete returned text. `read --json` keeps
  the longest whole-rune suffix that fits the framed envelope. `truncated` records
  any cut at capture, gateway encoding or cli encoding.
  An oversized list exits 1 in either mode. JSON returns `output_limit` with
  dispatch `not_sent`. Human output reports the error on stderr. Ordinary output
  uses handles and machine labels; `read` prints text on stdout and its metadata on
  stderr.
- **Groups**: `list --group LABEL | --unassigned` filters locally after decoding and
  never narrows the lookup; `start --group LABEL` and `group TARGET --set LABEL |
  --clear` send the typed draft; `--set` acknowledges `{group}` after `204`.
- **info**: one row's facts; `--explain` inspects the same target and prints the
  status and evidence from that sample, replacing the row's status.
- **wait** follows [terminal control](#terminal-control), item 4.
- **stop** interrupts an ordinary terminal. **close** closes a managed agent's
  local provider and terminal and keeps its saved history. closure checks the
  original writer process and generation lock. already-started external work
  may continue. for ordinary terminals, close sends one interrupt and waits for
  confirmed delivery before deleting that terminal.
  `close --terminal-only` closes without interrupting. a parent lists its
  complete branch before interactive confirmation. redirected input/output
  or `--json` returns the proposed targets and performs no close.
- **start**: `start [NAME] (--machine LABEL | --machine-id HANDLE) (--profile PROFILE [--model MODEL]
  [--effort EFFORT] [--stdin] | --terminal)
  [--cwd DIR] [--group LABEL] [--delegate | --parent HANDLE]` creates once.
  `--delegate` verifies the calling skid session. `--parent` resolves an exact
  session selected by the caller. `--machine` selects the literal
  enrolled name. `--machine-id` selects an enrolled handle across renames and
  fails before dispatch if that handle is absent. `--stdin` waits for the
  captured worker and reserves one managed prompt. the result reports creation
  and prompt delivery independently.

- **Consumers**: jarvis or the owner decides reuse, steering and waiting. skid
  enforces no provider workflow or completion protocol, keeps no durable terminal input receipts,
  and never certifies task completion; longer waits and persistence belong to the
  caller.

### Views and the needs-input queue

Shared with the phone, except the desktop's [search](#browser). Views are
exclusive, never intersecting filters, in this
order: `needs input`, `all`, the observed named groups in `group.Compare` order,
then unassigned. A selected group stays while empty; a label appearing or
vanishing moves the strip's other views, never the selected one. Built-in
views and same-named groups remain distinct: views are typed values, never
indices or label text.

Needs input holds top-level rows signed request, error or ready, in that order.
Ties keep each client's stable session order. Membership and order derive from
the typed sign on [desktop](#desktop-invariants) and [phone](#phone-invariants). A failed host's rows leave the list and a
healthy host's rows keep their places while it is re-read. The `needs input` view in the strip
reserves one cell for the first row's sign and leaves it blank when the list is
empty.

A row leaves when its last reason ends: ready when a visit's output acknowledges it
or fresh non-idle replaces it; a request or worker error when a fresh observation no
longer shows it. A replaced foreground never inherits ready. Selecting, opening
a row, changing views and failed entry acknowledge nothing; opening a terminal never
answers a request or clears an error; there is no manual dismiss; tmux visits
outside skid acknowledge nothing. `all` groups the roots and shows children under
their parent in stable order. a group view keeps matching children reachable,
including when their parent is outside the filter, and identifies that parent.
unavailable parents leave their children visible with `parent unavailable`.
on the phone, a current lifetime owns its parent reference ahead of former
claims. a unique former owner on the named machine links historical ancestry.
competing former claims make the edge unresolved.
the desktop and phone read each host independently. during a transfer, those reads can
disagree about which session is the ancestor. if the observed parent links form
a cycle, each member appears with `parent unresolved` on desktop or
`parent relationship unresolved` on the phone. other children
stay under their observed parents. the next coherent inventory restores the
ordinary tree. the needs-input queue continues to use the host's relationship.
counts describe observed children, with incomplete inventory indicated.
a selected browser guest can remain in a view it has left. group choices come
from complete retained inventory. A hub read
failure hides ready, keeps requests and notices, and shows
`notifications unavailable` outside every view. The queue is a human view, never
control admission: `wait --state needs-input` stays the explicit-request
predicate.

### Browser

the view strip and optional tab bar sit above the list body. the settled
shelf takes at most half that body and pins its last line above usage.
live work and folds share what's left. a fold leaves only the shelf heading,
so admission measures the prospective fold's room. the viewport scrolls
only live rows and gives rows priority over section decoration. optional
usage, full-width window status, selection caption and keys follow the
shelf. [shelf contract](settled-shelf.md) · [window notices](desktop-window-notices.md)

search inherits the shelf scope of the view it started from. its words
filter live rows, not the saved catalog. agent history has its own search.

**size.** the browser clips text to physical cells. the bar, the window's
last three rows, holds status, the caption and key hints in every layout.
the minimum window height is four rows, which keeps one list row. below it
skid paints only `enlarge`. `q` and `ctrl+c` quit unless a browser write or a
quota redemption is in flight.
skid drops other key presses, pastes and mouse events, and continues handling
resize and focus. the strip requires five rows and six columns. the browser
tab bar requires six rows. the blank after the strip and bar requires twelve.

a key that opens an effect fold or sends its action checks the current
window. `x`, `s` and their send keys require the whole question and effect.
`r`, `g`, `p`, `c`, `N` and `n` and their sends require their fields and controls,
with eight cells for a value. terminal attaches, `T` and creation submits require
a stage of 20–1024 columns and 5–512 rows before fencing reads. an existing
chat fits at 12 columns and six stage rows. a creation that returns
outside that range selects the session and reports the refused attach. a fold
that loses room keeps its text, and its send rearms when it fits. a refusal
names the action and reason. navigation, inspection, draft input, closing a
fold and refresh keep their ordinary key rules from four rows up.

**rail.** from 110 columns a visit sits beside a 28-column rail and a one-cell
divider. below 110 the stage fills the body. tmux resolves the stage rectangle,
and the browser uses the same geometry for paint and hit-testing. the stage
ends above the bar. it keeps its tab at nine rows and drops it at eight.
below eight rows or twenty usable shell columns tmux returns the keys to the
browser and status asks for a larger window. the host keeps the session
running. attach again explicitly after enlarging.
the rail is the table at 28 columns: the same keys, pastes, hints, folds, key
map and size refusals. while a visit exists every key set, a disabled fold's
included, ends with `ctrl-]`, which returns the keys to the stage, and
`ctrl-d`, which ends the visit. `enter` on the shown row returns the keys and
on another row attaches. `q` and `ctrl-c` quit skid, and the session keeps
running on its host. when the keys go to the stage an open fold closes as its
escape would, unless a write is in flight. a visit's end keeps the fold, so
`ctrl-d` gives it the full width. while the stage has the keys the hint line
reads `ctrl-] browse`.
a click on the rail's 28 columns or on the stage gives it the keys, and one on
a divider, the tab bar or the right sidebar gives them to neither, though what
it opens may take them. the wheel, and a drag on
the stage, reach the program with the keys when it asked for mouse input.

**right sidebar.** from 162 columns the browser draws a second divider and a
32-column sidebar right of the stage. the title is the branch or detached
commit, or the folder outside git. the folder block names the checkout,
linked worktree and sharers. nonempty `uncommitted`, `committed` and `pushed` sections rise from the
bottom, with their files, subjects and counts together. the uncommitted heading
shows the whole checkout’s line counts or names the coverage gap. file rows use
the same aligned count columns. the two stage tenants share that display.
the remote fact belongs under the committed section. the sidebar ends above
window status. its last body row holds the checkout action on the left and
push at the right edge. both can be offered at once. one pending write disables the write controls.
a completed commit appears as a clickable subject in `committed` when
that comparison is available. the conditional review row directly above
the rule offers `create pull request`, shows progress or an unknown outcome,
or links the confirmed number and shows available checks or closed status.
the whole numbered row opens its exact URL in the viewer's browser, even
when the checkout is remote or a write is running. creation keeps focus in
skid. if the opener fails, the row offers to copy the URL. a short window folds
subjects and spacing first. push blockers can occupy the review row.
command receipts appear in window status.

the browser reads the shown visit when the sidebar appears, the active pane
changes, work ends, the user presses `ctrl-r` or the report turns a minute
old. while a checkout step is running the sidebar reads once a second. a read
failure clears the active report. `e` opens a local folder in the configured
editor and `d` opens the first visible kind of change. both can ask for a
checkout in a narrow visit. the folder, sharers, file rows, branch, section
headings, subjects and incoming range act across their marked rows. the
footer has disjoint targets for the two verbs. the branch copies its full
name. git reads freeze into the existing passage reader. a section heading opens its patch and a subject its
commit. the checkout host checks the worktree and the selected section or file
again before capturing it. the popup preserves the stage's dimensions.

**strip.** other group labels share a cap, from 24 to 7 cells. when that no
longer fits, the farthest groups hide behind counted `←n` and `n→`. as the
window narrows the wordmark goes, then `needs input` shortens to its sign,
then only that sign and the current view remain, with at least three cells for
the current label. the sign alone is the smallest strip. left and right clamp.
a view change keeps a lifetime present in the new view, otherwise selects its
first row.

**bar.** while a tab exists the browser draws the tab bar, one line. beside a
visit from 110 columns it is the first line of the stage's columns and as
wide as the stage, so from 162 the right sidebar keeps its own first line;
under 110 it is the window's first line. over a visit it needs nine window
rows, leaving three for the bar and five for the stage. in the table with no
visit it is line 2, under the strip or the search box in its place, from six
rows wherever the strip is drawn. it uses the table's margin and leaves the
last column blank. the rail beside a visit and a standalone reader have no
tab bar. tabs appear in number order.
each has a number, a name of up to 20 cells and a padded `×`. agent status
signs and stale indicators appear when space permits. shell tabs omit the
shell prompt sign. rounded upper corners enclose each tab, and the active
tab uses heavy corners. narrow bars shorten names and use a compact
number and close button, with `▌` on the active tab. all nine numbers and
close buttons fit in 20 cells. clicking a tab body follows option-number.
over a reader a press on the bar is the
browser's, and so is what follows while the browser holds that press, which
a motion ends; every other pointer event is the reader's, one row up, so its
own rows, hit areas and pointer mode are as without the bar.

**search.** `/` opens a box in the strip's place, in the table and the rail.
it is a table key, also admitted from the key map, and refused where the strip
is not drawn. typed characters and pastes are its text, `q`, `/`, `t`, digits
and `` ` `` included.
backspace deletes one character and `ctrl-u` empties the box. from the first
character the body is a view of its own, outside the strip's order: every
retained session on every machine for which each typed word, ignoring case,
is inside its name, its group heading, its listing machine's label, its
agent's words form (`claude · work 2`) or its working directory. status does
not match. rows are flat in `all`'s order under their own group's headings. the box shows `/`, the words and `m of n`, listed of retained.
the count gives way before the words' head. results follow inventory. a
highlighted row that stops matching stays as a guest, uncounted, with `no
longer matches` in its caption. an edit keeps the highlight on its row while
it matches, else moves it to the first match. no match reads `no matching
sessions`.

up or down leaves the box for the list. there every key is its table shortcut
and `/` returns to the box with its text. enter attaches the highlighted
session in the active tab from either. shift+enter opens it in a new tab.
escape ends the search. with a fold open, the first escape closes the fold. the
view it began in returns, and the highlight keeps its row where that view
shows it, else returns to the row it left, as a guest where the view excludes
it, else to
the first row. an emptied box returns the same way and keeps the keys. a view
step or a click on a group heading ends the search and keeps the highlight
where the new view lists it. an attach, a successful creation and the keys
going to the stage end it. a visit's end keeps it. a search has no group, so
`N` and `n` seed none.

**table.** at one column the status sign fills the cell. from two columns
the cursor's lip occupies the first cell and the sign the second. at widths
three through seven the disclosure cell is third. from eight columns a blank
follows the status, then the indentation, one disclosure cell and the name.
root names start in column five. each tree level indents two cells, capped
to leave three name cells wherever they fit. a row without children in this
view leaves its disclosure cell blank. two spaces separate
lanes. after name, the lanes are group in needs input (at most 16 cells),
profile (the widest mark form, at most 16), model/effort (20) and
place (at least 24, and the rest of the line). while any tab exists, a blank
and the tab's digit follow the name lane on every row, blank where a row has
none. when several tabs show a session, its row shows the active number
if applicable, otherwise its lowest number. those two cells leave the
names' room before any
lane is admitted, as the shown row's `▐` cell does beside a visit. names and
groups measure all listed rows, including retained rows. the profile lane
measures the mark forms of profiles with a provider and of listed agents.
a lane of width zero takes no gap. `all` and group views
share starts. status, footer and agent exit leave those starts fixed. the name target is the longest listed
name capped at 40. the lanes are admitted in order while leaving 32 cells for
names, or the target if smaller. place requires the full target. with no later
lane, names take the whole line after the spine, less the digits' two cells,
and the digits follow the longest listed name.
automatic names keep the head when cut.
manual names keep both ends when there is room for at least three cells.
model/effort shows the currently verified parts for each host's own live agent.
the row shows a model alone, `effort high` alone, or `gpt-6.2-sol · high`.
it shortens the model by display cells to leave room for effort. when no model
grapheme fits beside it, the row uses the effort-only form and shortens it if
needed. the model/effort lane can displace place at intermediate widths. a
narrow table, checking or stale host, shell, child pane or connection wrapper
omits the reading.

place gives the directory's last component and a slash, with `/` for root and
`directory unavailable` when missing. it prefixes the execution host and a
colon only when that host's handle differs from the browser's. the host label
is capped at 12 cells. a cut directory keeps its tail. an unresolved remote
reads `remote context unknown`. stale rows keep place and drop group and agent
facts. only `all` and a search draw group headings. the table keeps a heading with its
first row when both fit. an inline fold can cover the heading while it
keeps the cursor in place.

the caption names the session and listing host, then the status label and
its stale or guest markers as applicable, then the host's detail, then the
agent's words form in quiet, ahead of `subscriber unverified`.
a nested row names its own group when it differs from the visible root heading.
`children in all` means a known direct child is visible there and hidden here.
these hints precede optional place, which yields before the words form.
model and effort appear only in the table lane, including when a historical native report supplies the caption's
other details. position comes last.
as room falls, the caption drops optional facts whole. status and loss have priority. dashes frame the caption from 12 cells of room.
the creation fold's caption names its selected host. a compact weekly
quota summary may occupy one row above status when the band is hidden.

one presenter ranks questions, waits, receipts and current issues for the
window. embedded views borrow it. standalone checkout has its own instance.
a failed or partial catalog read contributes one issue per affected source
while that list is visible. `f2 issues` shows reasons and offers any current
recovery action. routine refresh and readily visible success leave the row
quiet. [notice priority and inspection](desktop-window-notices.md)

**folds.** one editor or sheet at a time. inline folds stay beside the selected row, moving later lines down or
earlier lines up without moving the selected row or table scroll. their cap is
`max(1, min(16, (body − 1) / 2))` in whole lines. foot folds cover at
most 11/20 of the body's last lines, including the title. the key map, which
cannot scroll, also takes every line below the list's last row. they can
cover the cursor but cannot cover a notice. fold text fits the window. an inline fold
draws nothing in a one-line body, and a clipped fold keeps its focused line
visible.

space and the name-adjacent disclosure toggle the visible direct children.
descendant expansions survive a fold. keep the selected parent's screen line
when the first child fits. otherwise scroll only enough to reveal both rows,
yielding a group heading when necessary. one drawable line keeps the parent.
space on a leaf is inert. down selects the first child and enter attaches.
a nested row names its host when it differs from its displayed parent's.
disclosure changes no visit, input or acknowledgement.

`x` previews each exact session and machine. managed agent terminals close
with their saved history. ordinary terminals receive an interrupt first. a
mixed branch lists the effect for each member in closing order. the branch
confirmation scrolls through its full list. `s` opens an inline
question for the selected pane. enter or `y` confirms once against the captured
mode and targets. before the preview arrives, enter and `y` do nothing.
a terminal repeat after readiness counts as a confirmation. the close receipt
returns control immediately. complete closure is silent. `! details` opens
exceptional results, including preview, interrupt, cleanup and fence failures.
each member’s detail distinguishes a skipped close, a refused or unsent request,
and an unknown outcome. only a confirmed closure removes its lifetime.
each attempt stays available across later actions until cleared or browser exit.
escape, `n` and `q` cancel. any other key press closes the
question or the preview unsent and is consumed, so stray typing cannot hold it
open for a later enter. the preview's scroll keys, `ctrl-r`, the interrupt
question's `u` and a visit's two keys keep their own effects. a paste closes
nothing.
sending or canceling returns to the table. `r rename…`, `g group…` and
`p parent…` open editors directly on the selected available lifetime. a write's draft and uncertainty survive until a
fresh read settles them. pending reconciliation blocks another edit. matching
fresh metadata resolves an acknowledged write or reports observation after an
unknown outcome, then returns to the list. conflicting metadata keeps the
draft for review. a definite rejection cannot become success because a separate
writer matched. name edits retain their expected naming state. saving an unchanged
automatic title claims manual naming, while `ctrl-a` restores automatic ownership.

the parent picker filters eligible lifetimes by name and host. arrows choose,
enter or tab accepts, then enter saves. `ctrl-u` or backspace to an empty
query chooses top-level.
an untouched orphan keeps its edge. review shows the selected name and host.
a vanished candidate, unresolved text or stale relationship requires review.
an unconfirmed save keeps its original edit id and choices across escape and
reopen. the user can reconcile that edit or separately review a predecessor.
a durable abort releases the draft for editing again. see the
[desktop parent editor contract](desktop-parent-editor.md) for phase ownership.

when an interrupt loses its subject before submission, the question closes. a
captured confirmation key cannot activate the successor until deliberate
navigation. a lost metadata or parent editor keeps its input and disables save.
its visible draft can still be edited while a write is pending. that write
keeps its original subject and submitted value.
navigation parks its unsaved value and acts once. `! details` exposes parked
values for copying or discarding, including when the list is empty. an already
sent write retains its own settlement. a seeded creation draft becomes
standalone and keeps its fields, focus and any valid search.

`N`, `n`, `c` and a saved conversation that needs a new writer use the
same creation form. `N` reads the last confirmed fresh agent's machine,
profile and interface from `new-session.json` in client state. each machine
keeps its own last directory. without a record, use the configured default
machine, its first agent profile and managed when available, and the most
common live folder or home. `n` uses the default machine, terminal, home
and the open view's group. `c` copies the row's machine, launch profile,
interface, folder and group in an inline fold. a shell's profile is terminal.
an agent that skid did not launch opens on the default profile. a saved
conversation uses its own machine, profile, folder and account, with the
remembered interface for that machine and profile when available in memory.
an archive opens on managed. `T` asks the selected local session's host for
a terminal with its folder and group.

the form holds machine, profile, interface, directory, group, parent, name
and extra dirs in that order. the six-row fold starts on directory, on the
first unavailable selection, or on interface for a saved conversation.
terminal skips interface. managed codex and claude offer extra dirs, or repos
for a new worktree. arrow keys move the candidate. tab and up/down settle
what the row shows and move through the available fields. a filter without
a match restores the committed value on leaving, while enter refuses it.
enter settles and validates the whole form. a removed selection stays
visible with its reason until explicitly changed.

absolute paths and home paths are literal. the directory strip shows the
committed path, up to four observed folders by session count, and home.
typed search words match known folders immediately. the host search follows
after 150 ms, appends distinct matches and leaves the selected candidate in
place. a reply is admitted only for the machine, text and revision that
requested it. changing machine chooses its directory and keeps the profile
and interface. until a group is accepted, directory changes choose the most
frequent group in that folder, then the view's group or unassigned. changing
profile keeps a supported interface or chooses the profile's first supported
one. stored conversation identity survives typing and leaves the form only
after a different machine, profile or directory settles.

`ctrl-a` keeps an entered absolute extra dir and `ctrl-x` removes the last
one. claude's `ctrl-t` trusts the listed directories for this launch.
on directory, `ctrl-t` browses worktrees. worktree and scratch choices belong
to placement, and managed antigravity permits an existing folder only.
`ctrl-e` edits defaults without changing the form's profile. the group and
parent editors outside the form keep their own keys.

the form paints and validates from local state and inventory. a fresh
managed submission resolves the host's defaults revision before assigning
its launch id. escape cancels a pending revision read and retires its reply.
claude workspace approval prepares the exact account and folder before
dispatch. once submitted, checking or parking the launch keeps the original
request and id. `N` opens a fresh form. the pending launches section has a row for each
unconfirmed launch or parked workspace approval. enter checks the selected
launch or resumes the selected approval form. the first confirmed
creation updates the private recall record, including when the reader open
remains pending. terminal, retained, forked and process-recovered drafts
leave recall alone. scratch changes the last
target and keeps its directory map.

**tabs.** the browser holds up to nine numbered slots and remembers which is
active, including when the list fills the window. a tab remembers its session
and the managed writer or shell pane it opened. a replacement writer or pane
generation cannot inherit that tab. two tabs can share the same terminal or reader.
the first open takes 1. selecting a row and pressing `enter` opens it in the
active slot. `shift+enter` takes the lowest free number, including for a session
already open. when all nine are occupied it refuses before opening anything.
a refused or failed open retains the previous contents and active number.
the terminal confirms its first output to the browser locally. a first
managed-reader open needs a successful page read. while that read is pending,
ordinary typing cannot run browser commands. escape cancels the open.
a cached reader can reopen while its source is offline, subject to the existing row checks.
when a numbered shortcut leaves a shell, its input stops immediately. type
when the destination appears. keystrokes during the switch are discarded.

option+1 through option+9 select a numbered tab from the list, a visit or an
embedded reader. a click names the same slot and session that were under the
pointer when pressed. selecting another tab for the session already on screen
just changes the active number. a tab switch preserves the managed reader's
draft and reading position and adds no entry to its back history. ordinary
reader links and back still navigate within the active tab. a standalone
`skid enter` has no tab bar.

clicking the active tab’s `×`, or pressing `t` in the list, closes that tab
and returns to the list. the lowest surviving number becomes active.
clicking a background tab’s `×` keeps the current view and focus.
closing a tab leaves its session running.
surviving tab numbers stay put. the final close
leaves the list ready to open tab 1 again. a session removed from the fleet
loses all its slots. filtering it out or losing contact with its machine
preserves them. tabs belong to this browser run and end when it quits.

**keys.** the same entries drive dispatch, hints and the `?` map. from 72 cells
of fold text the map shows session, create and browser keys in three columns,
then a sign legend and the colour path. under 72 cells the keys share one
column, followed by the legend and colour path. in either layout key lines
beyond the fold's capacity end with `… n more keys`. in three columns the
colour path and then the legend give way before the session keys. unavailable
entries are quiet. an admitted table key closes the map and acts, and `ctrl-d`
keeps it. the hint line takes
admitted entries by rank when they fit and ends with its kept close or quit
entries, which leave from the front when they alone do not fit. beside a visit
the kept way out is `ctrl-] back` and `q` is in the map alone. during a search
`esc cancel` is kept last: after `q quit` in the table, in place of
`ctrl-] back` beside a visit. the map names open in the current tab,
new tab, close tab and option+1–9. tab and shift-tab wrap through rows
that need input.
movement keys close an open fold before navigating. the key map handles
controls before printable keys supply text. a paste supplies literal text only
to the active editable field. an empty paste preserves the value, candidate and
any directory read. escape closes a fold, returning an
editor to the list. `q` quits from the table, closes confirm, terminal and
keys, and types in a text field. `u` shows and hides the usage band on the
table and in a confirm. it waits for the terminal's colours. showing it requires the whole grid and margin, 80 columns
with Claude or 71 without, and room for three band lines. hiding it needs
no room. the band starts hidden in each run and only `u` changes it.
`ctrl-r` refreshes inventory and usage in every fold. `ctrl-c` quits from any fold. a write in flight refuses every key until
its result lands, `ctrl-]` and `ctrl-d` included. a click on the stage still
moves the keys. see `?` for the
remaining keys and the [design language](design-language.md#17-terminal-browser)
for the palette.

### Desktop usage

`shift-u` opens the usage page even without sessions or room for the usage
band. it has two views: `quota` is what is left, `spend` what was used. left
and right step between them; a click on the other view's name acts as that
key and is refused where the key is. the page opens on `quota` every time,
with the cursor on the focused session's profile, else the first account. up
and down move the cursor; `pgup` and `pgdown` scroll half a body without
moving it. `?` lists the view's keys. escape, `U` or `q` closes the page.
claude settings open on the viewing computer and the page shows the url.

- the compact weekly summary, the `u` band and the page use the same
  ordered profile projection, `usageRows`. selecting a session selects its
  configured profile. the band clips rows after selection and layout.
  the band and quota page show each profile's mark form. the hub enforces
  [case-folded label uniqueness per provider](#5-configuration), and a name
  cut to the band's 11 cells takes `#n` when cuts collide. the band reads each
  row's 5h, 7d and fable windows; the page reads `usageRow.windows`, every
  window it draws. a window has a meter (empty for the account's own
  allowance), a length (zero when unknown), a balance, a usable percent, a
  refill and the age of its oldest reading. a balance is a share of 0–100,
  an amount without a scale, unread or disabled. a refill is a time left,
  negative once passed, none pending (claude's refill without a time) or
  unknown. codex lists its 5h and 7d windows, then each named meter's
  windows, shortest first; the `codex` meter shows only where it differs
  from the own windows. claude lists 5h, 7d and fable and keeps a window
  with a refill and no amount. antigravity lists one bucket per window,
  without a length. the `/usage` report keeps its own formatters.
- opening either surface requests its facts. the band requests detail for
  visible codex rows when it can display expiry. the page hides the band
  and, by the same rule (`quotaDemands`), requests detail for every codex
  account not in conflict: one host prepare per account about once a minute.
  one read per seat serves shared demand. a passed deadline clears the date
  and requests a refresh. prior measurements keep their original age.
- the band and the page share one gauge rule, `gaugeCells`, described below
  for the band's weekly gauge. on the page each window's stem uses its own
  length, and a window without a length or past its refill draws none.
  fable's cells between what the week can fund and what fable has left draw
  quiet `╌`. every gauge on the page starts in one column: a label longer
  than its cell (`30d`, `150m`) widens the cell on every row and the gauge
  gives up the difference. a page row whose reading is an hour old or whose
  refill passed draws its gauge and amount quietly; the band's fade is its
  own.
- `quota` draws a block per account in fleet order: the name line with one
  age, the oldest of its windows' readings; the own windows; codex's banked
  line; then each named meter's windows under a quiet heading. a line states
  its own age only when its reading is staler than the account's. the
  cursor's block adds only what `enter` acts on: a codex account's banked
  resets, a claude account's settings address.
- the cursor's codex account has an offer: none, reading, ready (the host's
  preparation and the marked reset) or failed. the page prepares only
  while `quota` shows, only a ready codex account with a banked count above
  zero, and again once a minute or at a grant's expiry. a held offer stays
  shown and spendable while it is read again. a reply for an earlier cursor
  is dropped, and a usage read that contradicts a ready offer withdraws it.
  the mark stays on its reset while that reset is selectable, else falls to
  the first selectable one before the page paints. `tab` moves it.
- the review is none, asking or sending. `enter` asks `use this reset for
  <account>? [y/n]` in the status row, or refuses with `enlarge to confirm`
  when the cursor's block is not wholly shown. asking or sending freezes the
  offer: a prepare reply that lands then is dropped. while asking only `y`,
  `n`, escape and `ctrl-r` act, and a usage read that contradicts the offer
  withdraws the question. while sending no key acts.
- the page spends what was shown. a reset is selectable while the profile
  and the preparation are ready with the same account labels, the profile's
  count equals the route's, the route's order is detailed and under an hour
  old, the fleet and its revision are the viewer's, the route's machine is
  reachable and the grant has not expired. `y` sends only when fleet,
  profile, machine, account scope, seat, count and order still equal the
  question's and the marked grant is still selectable. otherwise it refuses
  with `reset offer changed` and sends nothing. a dispatched reset has a
  single receipt associated with its original profile and account until the
  client exits.
- `spend` reads every machine in the machine filter when first entered
  after `shift-u`, on `ctrl-r` and on a range or filter key. stepping views
  reads nothing, and the range and filters last while the browser runs.
  `1`–`4` choose 24h, 7d, 30d or 90d. `m` cycles all and each machine in
  fleet order, and clears an account filter whose machine it leaves. `p`
  cycles all, codex and claude, and clears the account filter. `a` cycles
  all and each account the answered machines list. a read asks each machine
  for the range ending at the viewer's clock (`at`) in the viewer's zone.
  each machine is a `source`: reading, ready or failed. a reply for an
  earlier read is dropped. a gateway that predates `at` answers
  `InvalidRequest` and is asked again without it
  ([issue](issues/usage-history-old-gateway-retry.md)).
- `counted` totals, in fleet order, the machines that answered for the
  window of the first that answered. under an account filter only that
  account's machine counts. it is recomputed on every paint. a counting
  machine still reading is marked `reading…`, a failed one `no answer` and
  one that answered for another window `not counted`; none adds to a total.
  every machine in the filter is still read, so `a` can cycle. models order
  by cost, unpriced last by tokens. the range line names the counted
  window, else the read's own.
- spend's cursor is a row id, for a machine, model, kind or day, never an
  index. it survives a reload. once every machine has answered, a cursor
  whose row did not return takes the first row.
- spend's zone is the viewer's, read once when the model is built
  (`viewerZone`: `TZ`, else the zone `/etc/localtime` names, else utc), so
  no key waits on a file.
- `enter` on a model row opens the price fold under it: closed, editing or
  writing. editing holds four fields, input, output, cache read and cache
  write, in usd per million tokens, for the machines in the filter. a field
  shows the value they share, `mixed` or `unread`; an untouched field keeps
  each machine's own value. while the fold is open its keys are the only
  keys. a valid `enter` writes, one line per machine: `saving…`, `saved` or
  its failure. all saved closes the fold, reads the page again and reports
  `price saved · <model>`. a failure keeps the lines. once every machine has
  answered, `enter` retries the failed machines: a request already sent
  goes again as the same bytes, one never built is built then. escape stops
  waiting, closes the fold and reads again; a late reply is dropped. `x` on
  a model row with a price clears it on the same machines, without a
  question. prices stay per machine
  ([issue](issues/usage-prices-fleet-owned.md)). a model without records in
  the last 90 days has no row, so its price cannot be seen or cleared here.
- every key paints its effect in its own update; reads arrive later and
  repaint. no I/O sits between a key and its paint: a range or filter key
  names the new range or filter and marks every machine `reading…` at once.
- a band window fades when its refill passes. codex also fades by native
  measurement age. claude's stale ages follow its original fetch times.
  faded windows keep their values and draw them quietly. a passed refill
  draws no stem. the profile name quiets when all its windows fade.
- the base grid is 78 cells with the fable column and 69 without. positions below assume a full-width weekly gauge.

  | Column | x | Width | Align | Header |
  | --- | --- | --- | --- | --- |
  | Name | 0 | 11 | left, `…` | `usage` |
  | Weekly gauge | 13 | 24 | | |
  | 7d | 38 | 5 | right | `━ 7d` (`═ 7d` plain) |
  | Fable | 45 | 7 | right | `  fable`, its first cell a sample of the Fable underline |
  | Weekly countdown | 54 | 7 | left | `┴ refill` |
  | 5h | 64 | 5 | right | `5h` |
  | 5h countdown | 71 | 7 | left | `refill` |
  | banked count | after the base grid | at least 6 | right | `banked` |
  | grant expiry | after banked count | at least 11 | left | `next expiry` |

  A right-aligned header ends at its column's last cell; a left-aligned one
  starts at its x. `┴ refill` is eight cells: it takes one cell from the gap
  after its column and is cut with the column when large counts shorten
  it. the fable column exists when a claude row is known. without
  it, later columns shift nine cells left. a visible codex row adds the banked
  column. the gauge yields space for the count. extra width adds the expiry
  column. with a six-cell count, dates appear at 91 terminal columns, or 100
  with fable. a missing window is blank and an unknown amount prints `—`.
- the band fits in half the body left by the fold after the footer is reserved. Profiles past
  its cap become one overflow line. When fewer than three lines fit or the
  grid and margin are too wide, the band keeps its state and stays hidden.
- the weekly gauge has up to 24 cells. for width `w`, general 7d left fills
  `round(left × 2w / 100)` half cells, bounded to keep the empty and full
  states distinct. the gauge draws heavy `━`, `╾` for a half cell and light
  `─` for spent. the plain path rounds to whole cells with the same bounds.
  a full plain gauge draws `═`. the weekly stem and countdown use the general 7d deadline.
  While it is ahead, its stem sits in cell `clamp(⌈time left × w⌉ − 1, 0, w − 1)`,
  time left being the share of a seven-day window still to run: `┷` on heavy,
  `┵` on the half cell, `┴` on light, `╧` on plain heavy. An unknown general
  amount leaves a blank track with its stem.
- The Fable underline runs beneath the weekly gauge on its scale.
  It spans `round(fable × w / 100)` cells from the left, at least 1 above 0
  and at most `w − 1` below 100, none at 0 or without a Fable amount. On eligible
  plans, the included Fable allowance is half the weekly limit and spends from
  it ([Anthropic's plan terms](https://support.claude.com/en/articles/15424964-claude-fable-models-on-your-plan)).
  Each point of general left funds two of Fable. While Fable is at most twice
  the general amount, the underline is single throughout. Beyond that it is
  single for `round(2 × general × w / 100)` cells, bounded alike and capped
  one cell short of the underline's end. The remaining cells are dotted for
  the unfundable part. With the general amount unknown it is single throughout.
  It is gold, quiet when Fable's window fades. It runs under every glyph in its
  range, including blanks, stems and the reveal's marks. The 7d window, weekly
  refill and reveal determine the glyphs and their ink.
- Countdowns round down to whole minutes and show the two largest units:
  `2d 4h`, `3h 12m`, `41m`, `<1m`. A passed deadline shows its age: `<1m ago`,
  `12m ago`, `3h ago`, `2d ago`, `5w ago`, else the year and month. A countdown
  wider than seven cells is cut. The weekly column prints one countdown, the
  general weekly refill's. countdowns are quiet. one turns ink when its own
  window is at 0% left with a future deadline.
- `checking` and `unavailable` print as italic muted words at column 13, the
  rest of the row blank. A profile with neither a state nor a window prints a
  quiet `—` there. The selected row's profile is bold. With no profile the band
  is `usage` and the declaration state at column 13.
- the compact summary carries `7d quota left` and every row's general weekly
  percentage when it fits, or the selected row as `name 7d 72% left`. A
  row without a 7d amount reads `name —`, or `name 7d —` alone, and a state
  keeps its word. Its roles are the band's: an unknown `—` is quiet, a state's
  word italic muted, and a faded week's item quiet.
- once a displayed claude fact is an hour old, the expanded row uses its
  gauge cells for the oldest displayed sample's age. the collapsed weekly
  amount and each used percentage in the managed footer carry their own age,
  rounded down to hours, days or years. a poll keeps the provider's fetch time.
- The band redraws when a sample changes a drawn value and when the clock
  changes a countdown, a stem's cell, an age or a fade. Nothing else moves in it
  but the reveal.
- Showing the band with `u` on the full path starts the reveal. A sample or a
  return from a terminal never starts it. Time since `u` counts in frames of
  1/15 s. A gold chomper crosses each gauge with a known general amount from its
  last cell at two frames per cell, `◕` then `●`. Wholly spent cells ahead of it
  are quiet `╍`, except a stem. Cells behind it are settled. It holds `◕` for
  both frames on the first wholly spent cell and then leaves. A gauge without a
  wholly spent cell stays settled throughout.
- The frame depends only on elapsed time and the current samples. A new profile
  joins at the current position, and a changed number can add or remove a
  chomper. An exhausted gauge settles at frame 48 (3.2 s); the reveal's own
  tick chain ends at frame 49. Toggling the band or entering a terminal
  advances its generation and retires any outstanding tick.

### Desktop errors

- `dispatch` is `not_sent` before transmission, for client refusals and for known
  gateway rejection codes; a write's other failures are `unknown`. A body's own
  dispatch wins. An unknown error code is still the gateway's answer and keeps its
  dispatch; an empty code or unknown dispatch fails the decode.
- Client codes: `machine_unknown`, `unavailable`, `protocol_error`, `input_limit`,
  `output_limit`, `handle_not_found`, `handle_ambiguous`, `inventory_incomplete`,
  `terminal_unavailable`, `readiness_timeout`, `cancelled`, `configuration_invalid`,
  `invalid_input`, `input_unavailable`; gateway codes pass through
  ([error codes](#error-codes)). `fleetview.ErrorMessage` owns the wording both
  clients print.
- A create whose follow-up failed after the host created it reports `created` with
  the new handle; uncertain creation reports `unknown`, to inspect, never relaunch.

### Desktop accepted limits

- A visit from the split is 29 columns narrower for every client, including the
  phone, until another client is used, and 62 narrower from 162 columns; crossing
  162 resizes it. While a tab exists it is also one row shorter under the tab
  bar, at every width, and the first tab made or the last one gone while it is
  on screen resizes it once; a managed reader under the bar is one row shorter
  too. Resizes wait for one settling interval
  after tmux applies the final PTY size. A switch costs one blank frame and a
  process start. Narrowing under 110
  while the rail has the keys ends the visit.
- The right sidebar describes the shown row only; another session's git is seen
  by visiting it. Its counts against the remote are as old as the last fetch. A
  squash-merged branch leaves the pushed section when GitHub reports a merge
  into the default branch and the observed branch contains the merged head.
  the merged review remains reachable while its head is the published tip.
  A repository without `origin/HEAD`, or whose remote is not named `origin`,
  reads `default branch unknown`. A repository at the home folder is unseen from
  its subfolders. The folder is the pane's foreground process's: an agent whose
  tool shell moved reads, and shares, where it started, and an ssh or mosh
  foreground the host could not sample reads as its local folder. Sharing is
  unseen outside a repository, and sessions in nested checkouts count against
  the eight asked. `changed` counts git's records. a file removed from the
  index and kept on disk is two.
  The file list takes the rows the sidebar has left, in git's order, so a
  checkout with standing edits lists them for as long as they stand.
- A checkout read is up to a minute old and costs its host a target resolution
  and, in a repository, one inventory read; a failed one blanks the report.
  `status` runs the repository's clean filters, as the owner's own `git status`
  there would. With optional locks off the index is never refreshed, so a filter
  runs again on each read of a tracked file whose stat changed, until another
  git refreshes it.
- the configured editor runs on this computer. `editor` runs in a plain `/bin/sh`
  with the browser's `PATH`, so a shell alias or function is not found. It opens
  the checkout's top folder, so a session deep in a monorepo opens the
  whole repository. While a launcher runs the button is dead, and quitting
  abandons the wait, contrary to the
  [archived concurrency rule](https://github.com/NielsdaWheelz/skidbladnir/blob/d1733a890a3783776568f3561d495ecdda05c6d6/docs/rules.md#concurrency-and-lifetimes) against detached goroutines. the checkout host reads the selected diff with its bounded git runner.
- The browser drops a press on the right sidebar within a fixed 300 ms of the
  last one there, timed as it hears them: two clicks that far apart are two
  clicks, a click on a second control sooner is dropped, and so is every press
  of a burst after its first. A drag begun on the stage and released over the
  right sidebar loses its release, as over the rail, and so does one released
  over the tab bar's line, which was the stage's before a tab existed: tmux ends the drag on the browser's pane, and `send-keys -M` sends
  an event only to the pane under the pointer.
- The dividers and the rail's quiet follow the keys on the browser's repaint
  after the server wakes it, a compositor read after tmux has moved the keys
  and redrawn the stage.
- The compositor re-encodes each key. Killing the launcher with SIGKILL leaves
  its private server and directory. SSH needs the terminal's terminfo on the
  remote host. Replacing the terminal service's tmux path requires a drain or a
  checkpoint-preserving restart. The terminal's mouse selection spans the rail
  and the right sidebar.
  A browser open across an update starts later visits with the new release.
- The browser accepts a literal `ctrl-]` in a paste. `escape`, `q` and `ctrl-c`
  stay in the rail when it has the keys, and the last two quit skid. A stray
  movement key then `enter`, or a stray option+number, can switch sessions
  and send subsequent typing there. a view excluding the shown row omits its mark.
- option+1–9 are reserved throughout a browser visit. a shell
  loses readline's and zsh's digit argument. An escape and a digit that tmux
  joins are option and that digit, so vim's escape and count become a tab key.
  The compositor's escape-time is 0, which joins them only within about 1 ms,
  but tmux waits 500 ms while a question to the terminal is unanswered: any in
  the first 5 s, and the window's size in pixels (`CSI 14 t`) for as long as
  the terminal leaves it so. A link that bunches keys joins them too. Apple
  Terminal sends these keys only with "use option as meta key" on; without it
  option and a digit types its symbol into the session. Under 110 columns a
  refused option key shows nothing from the stage, which covers the browser
  and its notice. Inside a managed reader the
  browser reads the keys itself, and its key decoder joins an escape and a
  digit from 1 to 9 that follow within its 50 ms escape timeout into the
  option key, so neither stroke reaches the reader. a refusal uses the
  full-width status row. the keys keep their own last row. an option key from the chat that starts a
  visit can draw the table over the whole window for a frame before the
  session's pane. A reader reopened within a second of its last page read can
  run a second poll beside its own, as after `ctrl-]` and `enter`; option-number makes that round trip one stroke, so quick flips between two readers
  can add page reads until one is left for a second. both tenants use the
  same list, tab bar and numbered rows when the window fits them.
- A search covers every session and cannot be combined with a group's view.
  A session renamed by its pane title can leave the results while they are
  read, unless highlighted. Opening a session ends the search. The words are
  not kept across runs. A box hidden by a resize keeps the keys, as any fold
  does. Search and the draft's parent field match by different rules.
- A fast move off a control into the stage or out of the window leaves its
  underline until the second tick, up to 10 s. A pointer at rest loses its
  underline 5 to 10 s after its last move and regains it on the next. skid asks
  the terminal for every motion while it runs. With the stage holding the keys,
  each press, release or wheel step that reaches the browser's pane costs one
  tmux read, also one it then drops: a primary press on a divider, a primary
  release off the right sidebar and the tab bar, or a middle, right or
  modified one. A lost
  focus-in report leaves hover off, and a lost focus-out report leaves it on,
  until the next. A terminal
  that reports no focus is never gated, and a skid started in an unfocused
  window hovers until the first report. A short name is a small target. With
  an empty queue the needs-input view's underline runs two blank cells past its
  words.
- The rail has the table's keys and no guard of its own. A click or `ctrl-]`
  to the stage discards a half-typed draft or rename. at 28 columns the creation strip shows one candidate, the hint line holds
  two entries, `u` is refused and the
  interrupt question breaks a long name inside a word.
  The rail discards keys it handles while a switch is pending. In the stage,
  keys wait for the new visit and `ctrl-c` can end it before readiness; those
  typed after an option stroke and before the rail starts its visit, about
  16 ms on an idle machine, reach the stage being left.
- an intentional detach is silent. a close receipt absorbs a generic disconnect
  from the same visit and closed lifetime in either arrival order. distinct
  input, restore, protocol and notification faults remain visible. a fresh
  inventory establishes any loss of host access.
- `ctrl-c` is refused in flight for up to 15 s; a held `ctrl-c` then quits as soon
  as the outcome lands, possibly unread, and a restart keeps no record. After `n`,
  `N`, `T` or `c`, a creation attaches if the stage fits, unless the stage has
  the keys. Quitting from there
  takes `ctrl-]` first. The browser's keys act immediately, in the table and the
  rail, even after an unexpected end.
  Stray keys can create, interrupt or close a session or quit skid; `T` sits
  beside `t`, so a stray shift starts a terminal session. A question closes on
  a stray key, so only a delayed answer is prevented.
- Duplicate suppression lasts only while an action is in flight; a later `n`
  creates another terminal. There is no exactly-once creation or remote
  cancellation.
- `n` restarts at the default and costs an Enter even with one machine;
  unavailable machines stay in its cycle; first creation waits for inventory, with
  no optimistic bypass.
- a longer listed name or group can move or drop lanes for every row, as can a
  wider mark form when a host first reports its profile or agent. the first tab
  moves every later lane two cells right and the last one's removal moves them
  back; in the 28-column rail, with a 9-cell profile lane such as `⬡ unknown`,
  a name of 10 or 11 cells then loses the profile lane, and under 10 columns
  names keep one cell at 8 and two at 9. admitting a lane can cut more names as the window
  widens. a name longer than 40 cells is cut wherever a later lane fits. below
  about 18 cells, cuts can make names look alike. directories repeat within a
  group. a home reads as its last path component. `skid info` shows the full
  path and context.
- an external close waits for a successful read.
  a guest keeps context after leaving a filter. reorder can move the cursor with the selected lifetime or its old successor.
- a foot fold can cover the cursor. short windows clip field reasons and
  key maps. draft values are sent whole even when the display clips them. a narrow
  window needs more height to show a whole question within its cap. for a
  26-cell name, closing takes 23 lines at 40 columns or 13 at 80. a refusal can
  scroll the table and its explanation can be cut, disappearing at one line.
  at one column under `NO_COLOR` the cursor has no mark. a window-size message
  can rearm a send before the next repaint.
- The usage band takes body lines while it shows. At 80×24 with four profiles
  the header and rows take five lines. Taller bands leave less room for an
  open fold. Showing the band can scroll the table and make a question too
  tall to send. With two notices and the band at 80×24, `c` and `N` need
  more room. Hiding the band does not scroll back. Profiles past its cap can
  include the selected row's own profile, which stays hidden with the others. Names sharing their first ten cells can read alike. `u` cannot
  hide the band from an editor or creation form. On the table,
  `q` quits with it shown. Opening it uses the last known readings; Claude's
  cache can predate the last gateway poll. The countdown displays whole
  minutes, so `40m` can mean 40 m 59 s. The all-profiles rule is longer than
  the selected form and gives way first. the minimum-width band gives the
  banked count priority over the grant expiry. the selected profile’s
  bold is its only link to the table, and it vanishes under `NO_COLOR` with
  every fade.
- under `NO_COLOR` a stale codex reading loses its fade. a lapsed deadline
  still shows its age. claude's age labels also work on the plain path.
- fable's deadline controls the fade of its own window. only its amount is printed.
- The stem sets quota left against time left, an even-spending norm for work
  that comes in bursts: a fresh window reads behind after one burst. It
  resolves about 4.2 points at full width and states no rate or forecast, though the eye will
  read one. The 5h window has no stem.
- The Fable underline resolves whole cells, about 4.2 points at full width. The full path's
  general gauge resolves half cells. One reserved dotted cell can stand for an
  excess of a single point. Fable at 0% and a row without Fable both draw no
  underline. The Fable column distinguishes `0%`, blank and `—`.
- The dotted boundary represents twice the general amount left, a point the
  gauge leaves unmarked. It assumes the included Fable allowance is half the
  weekly limit. A promotion or plan change can move the funded boundary.
- The full-path reveal repaints fifteen times a second for 3.27 s. The font
  supplies its discs. Another font may draw `◕` and `●` larger, smaller or not
  at all. In MesloLGS NF their sizes differ, so the chew can read as a pulse.
  The design language's §1.4, §1.6, §12, §14, §15 and gold's row stand as
  written against it.
- usage reads each minute while the browser runs.

- Group views hide other groups and do not sort by urgency; labels share one cap,
  can read like built-in views, and may differ only in invisible characters.
- ready and the queue follow sampled worker reports. an unknown sample can hide
  a request. a successful visit can acknowledge the observed cause. an agent exit
  can be missed ([issue](issues/agent-exit-attention.md)). tie order differs
  between clients.
- claude's global config is a provider-owned file with a private cache schema.
  its contents can remain old until claude fetches usage again. the footer
  floors used percentages and the desktop shows their complements. ordering
  uses the fetching machines' clocks. the reset countdown uses the reported
  deadline and the desktop clock. codex window pairs come from one
  measurement. countdown and age updates can lag by the browser's five-second
  tick.
- the first frame uses the plain palette. a terminal that answers tmux's size
  queries out of order can type a reply into the pane with the keys. the browser
  samples the theme once, so theme changes need restart. on the full path the
  pigments are fixed by the design language.
- Dimming is partial and requires the full palette. The plain path keeps faint
  and bright yellow. Faint varies by terminal and
  vanishes under Mosh. Bright yellow can be weak on light themes. `▌`, `▏`, `←`, `→`,
  `…`, `●`, `■`, `≡`, `·`, `—` and the band's `━`, `─`, `┷`, `┵`, `┴`, `═`, `╧`
  have ambiguous East Asian Width and can wrap a frame. Faint can dim the Fable
  underline in quiet cells of the gauge, including spent, blank and faded cells.
  A faded Fable underline takes the text colour.
- The work line is a double frost underline and the Fable underline is single
  or dotted gold. The terminal and intervening tmux determine whether each
  retains its style and ink, draws as a single line in the text colour, or
  disappears. A terminal that lacks SGR 58 support can read its colour
  parameters as other attributes, such as blink, faint or a stray colour,
  across the underlined run. `NO_COLOR` strips both marks and the header's
  underlined sample. The Fable column keeps its number. The font places the
  underline within the row and determines its gap below the general line.
- browser help points to the live key map. a killed visit can outlive its pane
  briefly while it joins the bounded hub acknowledgement.

- A cancelled browser can race its input reader
  ([issue](issues/bubbletea-canceled-input-race.md)); SIGTERM can be ignored
  ([issue](issues/tui-sigterm-hang.md)).

### Desktop rationale

- One table with one cursor forms the rail at its narrower width, with one key
  set: a second set for the rail would be a second browser to learn and to keep
  in step. Search is one more view, so the collection stays one and the
  cursor, guest and inventory rules are the views' own. The strip
  gives left and right a visible referent and names views. Digits or `tab`
  cycling would name different views on different days, since group views come
  from observed labels. A tab's number names the slot for its life,
  independent of the selected list row or the session currently in that slot.
- tmux composes the browser's whole-window pane and the stage floating over it
  with the terminal's own input and rendering. One pane draws everything that
  is not a session, so one painted frame decides what the pointer underlines,
  what a press fills and what a release acts on, and each pointer rule is
  written once. A deliberate attach switches the stage, so cursor movement
  resizes no session. The lip, the dividers and the dim show whether the rail
  or the stage has the keys. Under 110 columns the stage covers the window but
  for the tab bar's line, so `ctrl-]` ends the visit rather than hide a live
  session behind the rail.
- The pointer underlines and never moves the cursor. Whatever hover sets can
  outlive the pointer, which no terminal reports leaving: an underline left
  behind is paint, and a cursor left behind is what `enter` and `x` act on. An
  underline needs no second raised tone and survives the plain path. It carries
  no colour of its own because Mosh misreads an underline colour. Focus gates
  it because a terminal can spend the click that focuses it. tmux 3.8 cannot
  bind bare motion without taking every unbound key, so nothing reports the
  pointer crossing into the stage.
- the right sidebar describes the shown row and no other, so a button can only
  act on what is on screen. the host reads git, not the agent's memory of its
  work. empty sections disappear and `—` means unread. a press on it moves no
  keys, so a click leaves them where the control's own act puts them.
- folds preserve the table and put an answer or question beside its subject.
- one fixed cell for status leaves room for trailing columns. the glyph shapes
  survive `NO_COLOR`. a failed host's rows read `—` so a glance cannot mistake
  an old request for a current one. needs input puts requests and errors first
  because they can block work, then ready, then interruption, usually the
  owner's own stop. a notice tells how the turn ended and takes precedence over
  the owner's menu. the caption keeps the words near the cursor.
- a row prints the facts that distinguish it. the profile carries the provider
  association, and the host appears in place only off this machine. keeping
  headings as labels keeps changes to a row's facts local to that row.
- a small pane still shows sessions. effects need room for the controls or
  confirmation the user acts on.
- the compact usage band keeps quota in view while
  working, and a fold is the one fold open, takes the keys and locks the
  table. the band is the rule's quota opened out, so it hangs under the rule.
- each visible column aligns across rows. a column is one quantity and a missing window is
  blank, so providers differ only in which cells are empty. the general weekly
  deadline owns its column even when a model-specific deadline differs.
- In the band only the week has a gauge. A 5h percentage measures a different allowance
  from the week's, so a shared track would invite a comparison it cannot
  support, and a five-hour window is spent in bursts rather than rationed.
  The usage page gives every window its own row and track, so none shares one.
- A cell can display one glyph and an independently coloured underline. Giving
  Fable the underline keeps the general gauge visible over their shared range.
  Their common scale lets Fable's end read against the stem.
- Escape never quits because Codex and Claude train a reflexive escape, often
  right after `ctrl-] d`.
- Styles are plain `x/ansi` values: lipgloss 2 would pull its own ultraviolet
  revision. ultraviolet already runs ahead of the one Bubble Tea 2.0.9 was
  released with, for one fix: the renderer resizes its screen model before
  diffing, so a rail widened to the table is repainted from what was drawn.

## 12. Notifications

The hub's notifier is the one owner of attention. It reads every machine's
inventory, keeps one record per session lifetime with the owner's
acknowledgement, projects records into one verdict per session and hints clients
when that projection changes. Clients reconcile native notices against it and
keep only one in-memory `alerted: slot -> episode` map per process
(`internal/notifier`, `cmd/skid-notifications/reconcile.go`).

```text
gateways (5 s per machine) -> hub notifier: records -> projection
  -> GET /v1/notifications/state     (every client)
  -> sse "data: changed"             (mac app)
  -> fcm {kind:"hint"}               (phone, optional)
<- POST /v1/notifications/handled    (dismiss, click, a visit's first output; any device)
```

### Attention concepts

- **Slot**: `{machine, tmuxId, identityToken}`, one session lifetime and the
  native notice ID; the slot plus its pane is the [reference](#2-concepts) a click
  or entry targets.
- A record's foreground is its [agent](#2-concepts) as `{provider, pid,
  startIdentity}`: one process lifetime.
- **Record**: phase `quiet | armed | ready`, `readyGeneration`,
  `attentionEpisode`, `cause` (`ready`, or `action` with a request, a screen notice, or both),
  `handledEpisode`, `ackedReadyGeneration`
  (`internal/notifier/transitions.go`). Episodes and generations are observer
  revisions: monotonic, never timestamps, never served.

### Attention invariants

a child retains its actual status without an attention episode. the hub clears
any obsolete notice for it and neither allocates its notice nor projects one
onto the parent. a root whose relationship revision differs from both `base`
and its last recorded revision establishes a fresh baseline. an already pending
question stays visible on the session without generating a new alert.

1. a pending request or working activity arms ready.
   ready requires observed idle activity, no interaction and no screen notice.
   an unavailable worker or host leaves the recorded phase unchanged. a request
   or a visible interruption or error can raise a notification. only the
   managed worker can supply an address for answering a decision.
2. Ready means the same foreground was seen non-idle and later idle. It
   establishes availability to receive input. First-ever idle is quiet.
3. Identity: pane, process or agent replacement resets a record; SSH/mosh agents
   are never local targets; names, titles, groups and profiles never identify.
   A complete inventory retires absent lifetimes; failed machines, unproven
   foreground absence and removed machines keep their records, so a re-enrolled
   computer resumes its acknowledgements.
4. An episode is allocated when a cause appears, changes or belongs to a new
   foreground. Action outranks latent ready; resolving a request to reveal pending
   ready alerts again, acknowledged ready does not; renames never allocate.
5. Durability: a commit is saved before it is published; unchanged inventory
   needs no write. Every value a client holds was saved under a revision at least
   as large and a restart allocates above it. Startup
   marks every machine a gap until its first fresh read. a missing file starts
   empty. an existing file must have format 2, a canonical fleet id and valid
   records with distinct slots. saved causes and their acknowledgements survive
   restart. only then may a different fleet
   start empty. a new fleet deletes the old file before it commits. any other read, decode or save failure
   pauses attention and answers 503
   `NotificationsUnavailable`, never an empty state. The observer retries
   admission on its existing five-second tick while the gateway and terminals
   keep running (`observer.go`, `cmd/skidbladnir/standalone.go`). keep an untouched
   copy of a rejected duplicate-slot file. stop the hub before replacing the
   active file with an independently verified same-fleet copy. it must preserve
   the records, acknowledgements and receiver state, with an allocation revision
   at least as high as the rejected file's. a later inventory cannot distinguish
   competing historical episodes or recover an unrecorded acknowledgement.
6. Projection, per session of a fresh machine (`transitions.go`): `clear`
   when there is no cause, the episode is handled, or the cause is ready and its
   generation acknowledged; otherwise title, body and episode with `post` while
   qualified terminal evidence still shows the cause (ready: only while pending)
   and `keep` otherwise, which never posts and never removes. Ready is pending
   when the foreground is known, the phase ready, the status idle and
   `readyGeneration > ackedReadyGeneration`; only then the row carries
   `readyGeneration` and `foreground`. A gap machine has no rows, and its
   notices are neither posted nor removed.
7. Acknowledgement is the owner's, held by the hub. `POST handled {slot,
   episode, readyGeneration}`: each nonzero field applies only while it equals
   the record's current value, so stale acks are no-ops, and every well-formed
   body answers 204. dismiss sends the episode. a phone click sends it immediately.
   a mac click sends the clicked episode after the terminal confirms creation.
   a visit (`skid enter`,
   browser entry, the phone's terminal page) reads its row while dialing and,
   after the first nonempty output, sends that row's episode and ready
   generation. The state read runs beside dialing and never delays output.
   a detach before the first output posts nothing. relinquishing the desktop
   tty cancels unfinished notification work. a failed read or acknowledgement
   after presentation is secondary. the visit reports `notifications unavailable`
   without delaying detach or close review.
   Acknowledging on any device clears everywhere; a watched session alerts like
   any other.
8. Reconcile, per client (`reconcile.go`): read the OS's delivered notices,
   then the hub's state. `clear` cancels a copy or an alerted slot; `keep`
   silently retitles a same-episode copy; `post` silently updates a same-episode
   copy, does nothing when `alerted` holds the episode, posts audibly when
   allowed, else cancels the older copy. Delivered notices without a row are
   cancelled unless their machine is a gap. An audible post, dismiss or click
   records the slot in `alerted`, so a process never re-alerts what the owner
   has seen, even when the ack failed. A failed read applies nothing.
9. The hub samples each machine on its own coalesced five-second lane with a
   five-second deadline; a sleeping machine delays no other (`observer.go`).
   The hub is a readiness dependency without failover. Clients show a pending
   ready only beside a direct idle row with the same foreground: direct
   inventory qualifies ready and never creates it.

Recovery rereads the actual file, reconciles current membership and push settings,
and durably saves before reopening with every machine a gap. Only fresh inventory
qualifies readiness; late reads from cancelled lanes cannot restore freshness.
Failed requests are never replayed: a replacement may fail after rename, so a
saved acknowledgement can survive a 503. Corrupt or unreadable state stays
untouched until repaired; missing or other-fleet state retains the startup rule.
Current settings are retained during the outage, including receiver revocation
and push changes. File operations remain synchronous under the observer mutex;
five seconds bounds retry cadence, not filesystem latency. Cancellation admits
no new recovery attempt and shutdown joins the observer's workers.

Failure logs `Notifications.Unavailable` with classified phase (`read`, `decode`,
`admit`, `write`) and known operation/errno, once per changed classification;
recovery logs `Notifications.Recovered`. No raw errors or paths. Unavailable copy:
`notification state unavailable; retrying automatically. check hub storage and
service logs if this persists.`

Content: the title is the session name with control, format and separator
characters replaced (`displaytext.SingleLine`). the body is `ready` or the
request phrase (`api/status.go`). No
machine, directory, profile, objective, question or transcript. Alerts share one
prominence and the platform's default sound and respect do-not-disturb.
Excluded: provider hooks, agent-exit detection, foreground suppression,
per-device acknowledgement, priority tiers, custom sounds, snooze, mute, inline
replies, history or replay, Linux popups.

### Notification interfaces

| Route (hub) | Contract |
| --- | --- |
| `GET /v1/notifications/state` | The projection; phones also get `receiver.status` |
| `GET /v1/notifications/events` | `text/event-stream`: `data: changed` at connect, per projection change and before closing on observer failure; `: keepalive` every 60 s; no IDs or replay |
| `POST /v1/notifications/handled` | Strict JSON at most 4 KiB; 204 |
| `PUT /v1/notifications/receivers/me` | Phones only, else 403; [Android push](#android-push), item 3 |

The gateway authenticates the device. For a phone it passes the enrolled device
id to the notifier for receiver access. Responses are `no-store`. A member answers 503 `NotificationsUnavailable` `notification hub
unavailable; check skid status and service logs`.

Mac app: the signed `Skid.app` in the Mac archive, one instance per state
directory, run by its own launch agent. One loop syncs on stream hints, wake,
permission, setup, dismiss and click; a hint during a fetch discards that
result; the stream reconnects with 1-30 s backoff. `skid notifications setup`
asks the running app to present its setup window on the main thread and waits
up to three seconds for acknowledgement. the private owner file identifies
the message port across directory aliases and admits one app per state directory.
registration keeps the requested bundle path. stopping the app matches both the
selected bundle and executable by filesystem identity, including through `current`.
A click runs
`skid --config STATE enter --ref REF` in a new Ghostty window or Apple Terminal
`do script`, per the accepted `terminal`. macos may ask for automation permission
before dispatch. if the terminal confirms creation, the click acknowledges its
original episode even when focusing the window fails. if permission is denied
or creation is unconfirmed, the click leaves the episode open. a separate window
shows the exact command to select or copy. quitting also closes that window. another sync never opens a window or repeats the sound.

`skid notifications setup` exists only on macOS; elsewhere it exits 2.

Phone: one `needs-input` channel; tag = slot; sync after FCM hints, resume, the
foreground's five-second cadence and fleet changes (`NotificationOwner.kt`,
`NativeNotifications.kt`).

### Android push

Optional. The hub sends content-free FCM messages straight to Google with the
user's own Firebase project and credential; skid runs no notification backend.
Omitting `android_push` is healthy: no Firebase initialisation or registration,
no setup error, and pairing, sessions and Mac notices all work.

```yaml
android_push:              # public client options; setup: docs/phone.md
  project_id: your-firebase-project
  application_id: '1:123456789:android:0123456789abcdef'
  sender_id: '123456789'
  api_key: your-public-android-client-key
```

1. Public options reach phones in the fleet view as `androidPush {id, projectId,
   applicationId, senderId, apiKey}`; `id` is lowercase hex SHA256 of
   `skidbladnir.android-push.v1\nPROJECT\nAPPLICATION\nSENDER\nAPIKEY` and names
   the configuration everywhere (`hostconfig/config.go`). The private
   service-account export (`0600`, at most 64 KiB, matching `project_id`, Google
   token URI) never leaves the hub (`internal/fcmpush/client.go`); serve
   checks the opened file at startup and on `skid apply`. unreadable or
   inadmissible credentials disable the sender. unchanged accepted options and
   bytes keep the current sender and its cached token.
2. One APK serves every project: no compiled Firebase identity; the phone
   initialises Firebase at process start from its fleet's options. Options are
   immutable within an Android process, so a change fences push and reports
   restart required. After a project change the phone unregisters before it
   registers again: a cached registration can report success while delivery
   fails (`FirebasePush.kt`).
3. Each phone has one receiver `{deviceId, floor, fid?, failed}`.
   `PUT receivers/me {configuration, generation, fid}` for the current
   configuration activates when `generation > floor` and is 204 for the
   identical active tuple; anything else, or push off, is 409 `ReceiverConflict`
   (`internal/notifier/receivers.go`). A configuration change erases
   destinations and keeps floors; removed members' receivers are deleted and
   cannot be recreated by registrations admitted before removal.
4. A message is data-only `{kind:"hint"}`, restricted to `dev.niels.skidbladnir`,
   four-week TTL, collapse key and priority `attention`/high when an episode was
   allocated since the last send, else `sync`/normal (`receivers.go`). Hints
   go on projection change, hub start/recovery, push reconfiguration and registration,
   never periodically. A hint only wakes the phone: it checks the sender against
   its options and schedules one bounded authenticated state read (expedited
   when high, three retries); only that read presents. No text, terminal data or
   fleet identity passes through Google.
5. FCM `UNREGISTERED` or `SENDER_ID_MISMATCH` clears a destination; another
   failure marks it failed until the next change retries. Hub receiver status:
   `disabled` (push off), `unconfigured` (no usable credential), `unavailable`
   (no destination or failed), `active`. A state read never clears a push
   failure.

New sends pause while observer state is unavailable. Each target is admitted
against current membership, sender, configuration and registration; an admitted
send may finish, but its result applies only to that same current tuple. Recovery
forces a hint even when the projection is unchanged; a recovery-only hint uses
normal priority.

### Notification accepted limits

- Five-second sampling misses brief transitions; inference can be wrong and has
  no grace period.
- Attention pauses during storage outages and can miss a complete busy-to-idle
  turn. Restoring an older file or deleting it loses history absent from that
  file; automatic recovery cannot reconstruct it or repair corrupt data.
- A notice removed without a callback (Android reboot) or dismissed with a
  failed ack re-alerts once in the next process.
- Ready during an open visit stays unacknowledged until the next entry or until
  the session goes non-idle; a visit clears that session's action notices
  everywhere while the request stays queued.
- A gap machine's acknowledgement reaches other devices at the hub's next read
  of it; clears reach a dozing phone at normal priority; the foreground phone
  sees changes on its five-second cadence.
- A failed FCM send retries only at the next change; force-stop, revoked
  permission or stopped Tailscale suspend delivery, and nothing is delivered
  before first unlock. Linux has no OS popups.
- Each entry adds one state read beside dialing; exit may wait 3 s for its ack.
- Admitted hand edits can yield odd verdicts. Decode or closed-set failures stay
  unavailable until owner repair; deleting the file discards attention history.
- Fleet and notification hints stay two streams: one merged stream would make
  member gateways refetch the fleet on every attention change.

## 13. Phone app

The phone is one Compose activity over the fleet's gateways. Its dashboard
shows every enrolled machine's tmux sessions in one collection, the forge
creates sessions, and the phone terminal attaches one. It owns no inventory:
every fact it shows is the latest admitted gateway answer, held in process
memory and rebuilt on start. Three constraints explain most of what follows:
the host owns meaning, so the phone renders and never re-derives; knowledge
ages per machine, so one machine's failure fences only that machine; and
nothing is replayed, so an unknown outcome is shown, not retried. Visual values
belong to the [design language](design-language.md).

### Phone concepts

- **Machine state.** Per enrolled machine: access (`ready | auth required |
  identity changed`), inventory (`reading | fresh | superseded | stale |
  unreachable`) and pressure (`reading | fresh | stale | unavailable`).
  Superseded is a fresh snapshot older than a mutation the phone just sent. A
  machine *can act* only while access is ready and inventory fresh.
  *Availability* is the one classification derived from access and inventory
  (`ready`, `refreshing`, `reading`, `stale`, `unavailable`, `auth required`,
  `identity changed`); every notice, card marker, sign overlay and forge affordance
  reads it.
- **Dashboard entry.** One owner, above the dashboard/terminal switch, of the
  selected view, the grid's scroll state and a pending saved restoration. It
  outlives the dashboard leaving composition.
- **View.** Exactly one of `needs input | all | named group | unassigned`,
  identified by type and, for a group, a label fingerprint, never by tab index
  or displayed text (a group named `all` is not the built-in view). Strip
  order: needs input, all, observed groups in label order plus a selected label
  no longer observed, an unresolved selected group, then unassigned when
  selected or observed.
- **Card.** One tmux session lifetime on one machine: machine handle, tmux ID
  and identity token. Its actions capture that lifetime.
- **Forge.** The creation sheet, entered through the Forge seal at the
  dashboard's bottom-end corner.
- **Machines disclosure.** One transient modal: every machine's pressure rail
  and notice, and one machine's pressure details.

Copy follows the [product language](#product-language).

### Phone invariants

1. The host owns meaning. The phone renders the host's status sign and copy,
   host-evaluated pressure levels and signal states, and host recovery copy. It
   overlays only what it alone knows: staleness, the hub's pending ready and
   notification availability. It has no pressure thresholds, decays no status
   by time and re-derives nothing the host sent.
2. A machine that cannot act keeps its last cards inert under a marker naming
   the reason (`STALE · actions disabled`, `AUTH REQUIRED · actions disabled`,
   ...). While it refreshes after its own write, its cards keep their signs and
   needs-input places. After a failed read or trust event they read `unknown`
   and the session sheet appends `· stale` to the label. Trust events (auth
   required, identity changed) use failure ink. An unreachable or stale host
   is degraded, because one host out is the federation's normal state. A
   pressure failure never fences actions.
3. One projection, `dashboardItems`, owns membership, order, render keys and
   restoration anchors. Sessions sort by machine label (root-locale lowercase,
   then exact), machine handle, numeric tmux ID. `all` places them under one
   heading per nonempty group in label order (ASCII-folded UTF-8, then exact
   bytes), unassigned last. A selected group or unassigned view has no heading:
   the tab names the scope. Needs input is flat. The host promises no order.
4. Needs input holds a session on a ready or refreshing machine whose host
   sign is request, error or interrupted, or whose host sign is idle while
   the hub holds its pending ready and notifications are available. The latter
   reads ready. Rows follow the [shared order](#views-and-the-needs-input-queue).
5. Every card shows its machine. Every action, menu row and confirmation
   carries the card's captured lifetime. A machine that stops being able to *act*
   while a menu is open disables that menu's rows in place; nothing retargets from a displayed label,
   and the controller re-checks admission when a late tap lands. A menu
   dismisses before it acts. Destructive rows follow a rule and are
   failure-toned; both closures confirm, and only the confirmation's commit
   button carries the [Cleft](design-language.md#6-shape-grammar).
   a press on a machine, its launch profile, a session or a retained passage
   keeps that choice through a refresh. if it disappears, the press cancels.
6. Pull over the collection is the only manual refresh. It asks every live
   poller, whatever the view, for one inventory read that starts after the
   pull; a read already in flight cannot end it. Pressure is not refreshed. A
   gesture that begins on a recovery notice scrolls but never refreshes. The
   view strip, notices and Forge seal lie outside the gesture.
7. Drill-in never resets the dashboard. Terminal return (top `Detach` or back)
   lands on the same entry with the same view and grid state, so the keyed grid
   keeps the first visible item's place and a vanished item clamps. Saved-task
   restoration holds the [capsule](#saved-state) until no ready machine is still on its first
   read, then scrolls once before any card is shown. A terminal is never
   restored: recreation or backgrounding from it lands on the dashboard with no
   attachment.
8. Creation names an explicit machine and submits only the visible draft. A
   create failure is definite only when the gateway answers `dispatch:
   not_sent`; any other failure is an unknown outcome: the forge closes, the
   draft becomes a recovery held on the dashboard, and nothing is replayed.
9. A directory or group draft is the one editable value. Choices, highlights
   and replies never rewrite it; acceptance writes an exact domain value into
   it; only the separate create or save action submits it: a directory after
   the domain re-validates it, a group as typed. A directory reply is admitted
   only for the draft revision and machine that issued it. Browsing never
   builds a path: it sends only tokens the host returned.
10. Decoration is silent and subordinate. Marks and seals carry no meaning and
    no action, every screen is complete with them deleted, and nothing
    ornaments an error, notice or destructive surface.

### Phone interfaces and owners

- Gateway routes, each to one machine with its own bearer and pinned machine
  header, responses decoded tolerantly: `GET /v1/sessions` (every five seconds
  and on demand) and `GET /v1/pressure` (every five seconds) per live poller;
  `GET /v1/terminal-contexts/{id}` for remote context; `PUT/GET /v1/agent-sessions/{launchId}`, `POST /v1/sessions`,
  `POST /v1/sessions/{id}/shell`, `POST /v1/directory-searches`,
  `POST /v1/directory-listings`, `PATCH /v1/sessions/{id}`,
  `PUT /v1/sessions/{id}/group`, `POST /v1/sessions/{id}/terminal/keys`,
  `POST /v1/sessions/{id}/terminal/close`, `DELETE /v1/sessions/{id}` and the
  terminal WebSocket ([§14](#14-phone-terminal)).
  Mutations run in the machine's serial lane and are never retried.
- Android: the saved-state capsule (below) and the notification-settings
  intent behind the header menu.
- Owners: `Machines.kt` machine state, polling, mutation lanes and awaited
  reads; `SkidbladnirController.kt` the UI state machine (forge, recovery,
  confirmations, access loss); `ProductModel.kt` availability, notices, the
  status overlay and copy; `Groups.kt` views, group choices and
  `dashboardItems`; `DashboardEntryState.kt` the view, grid state and capsule;
  the screen files presentation; `Theme.kt` and `Ornament.kt` tokens and
  frozen art.

### Dashboard

a card opens its terminal. the separate child-count control opens an accessible
list with each child's own status and machine and no acknowledgement. back
returns to the originating branch view. session details offer `make top-level`
for a child, including an orphan. this commits an explicit null parent against
the observed revision. a protocol mismatch reports that an upgrade is required. the needs-input view and count exclude nested
sessions. branch close uses the same complete preview, mode and leaf-first
dispatch as the desktop and lists all targets, including sessions outside
the current view.

Order: the header (`Dwarves` led by the Hlíðskjálf mark, and a
`dashboard options` overflow holding `machines` and `notification settings`);
the view strip; one notice line per machine whose availability or pressure is
exceptional; the notification-setup notice with `set up notifications`, absent
while notifications are ready or disabled; the controller's failure notice; a
forge-recovery notice; then the collection. The Forge seal overlays the
collection's bottom-end corner and is lit while any machine can act; the
grid's trailing padding lets the last row scroll clear of it while other rows
pass beneath. Opening the header menu
or the machines disclosure requests nothing, filters no card and prefills no
draft. The strip scrolls horizontally and reveals the selected tab only when
the selection, its resolved label or the strip's width changes; polls never
move it.

The collection is one lazy grid of adaptive columns in every state:
full-span workspace-recovery notices first (failure-toned when broken, the
save time in the phone's zone), then the items or one empty state (`no
sessions currently need input in this view`; `no matching sessions in
available inventory` with each waiting machine's copy, failure-toned if any
machine's is; or `no sessions in this view` with the Hlíðskjálf mark). A
pull draws only the [refresh line](design-language.md#13-component-register),
determinate while pulling and indeterminate while the pulled read runs, absent
at rest; it reserves no height.

**Card.** Work first: the exact tmux name (two lines), then the status sign
beside the dwarf's display name, with the host's label and detail in needs
input, or the command for a local plain terminal. The availability marker,
`notifications unavailable` and the objective (two lines) follow when present.
The wrapping footer has one profile/host cluster and the directory:

| Context | Cluster | Directory |
| --- | --- | --- |
| Local | `[profile · ]<machine>` | `…/<last two>` of the pane cwd |
| Resolved remote | `[profile · ]running on <execution machine> · terminal on <machine>` | The remote cwd, else `directory unavailable` |
| Unresolved remote | `remote context unknown · terminal on <machine>` | None |

The profile is the agent's mark form ([identity](design-language.md#4-voice)).
A plain pane reads `$` and has no profile. The row gets its profile from the
observed agent. The directory moves whole to a second line and
start-ellipsizes only when wider than a line. In needs input a last line names
the group (`group: <label>` or `unassigned`) and the status words wrap in full.
The terminal's session sheet shows the sign, label, detail and evidence, and
the [identity words form](design-language.md#4-voice) for every local or remote
agent session. Signs stay still. Inventory freshness has a clock.

One body tap opens the terminal directly, without an inventory read; the
gateway checks the lifetime at attach. the card's overflow always offers `Read` and
`session details`, followed by `change group`. the card and terminal sheet share
`make top-level` when a parent is known, then `send interrupt`, `close terminal
only` and `interrupt and close terminal`. a held press keeps its verb and target
or cancels. the overflow description is `session actions for <tmux name> on <machine>`.

**Machines disclosure.** `machines` lists every machine's pressure rail and
notice, `reconnect fleet` (which closes the sheet first) and `dismiss`. A rail
opens that machine's details in the same modal; back returns to the list,
then closes. Each machine keeps its own five-second inventory and pressure
polling; the disclosure adds no request.

**Pressure rail.** One disclosure surface: a header `<MACHINE> <state>`, one
non-wrapping, horizontally scrolling metric row in the fixed order `CPU MEM
SWAP LOAD DISK`, then the history band; colours are in
[design language §13](design-language.md#13-component-register). `MEM` is
Linux RAM available, else Darwin memory pressure; PSI is detail-only. Each
metric reads `<label> <value> <mark>` with literal marks `i N W H ?`, so colour
is redundant; only host-evaluated warm and hot spend Gold or Ember. A supported
signal that is missing keeps its slot as `NO DATA ?`; an unsupported one has
none. `UNKNOWN` names the first missing metric other than CPU and swap.
Presentation is total: an inconsistent snapshot renders literally
(`RECOVERING FROM NORMAL`, bare `UNKNOWN`) instead of failing. Details list
every supported metric with its word: informational, normal, warm, hot or no
data.

### Creation sheet

the optional `parent` field follows `group`. choices search the fleet by name and
machine and store an exact session reference. a stale choice refuses creation.

The forge opens only while some machine can act and no group editor is open.
Its draft starts with no machine and no launch choice, empty name, objective
and directory, and the selected view's group (empty for the built-in views; a
restored, still unresolved named view needs an explicit group choice before
submission). Changing machine clears the directory and an agent profile,
keeps a terminal choice, the name, objective and group, closes browsing and
drops a pending search. Creation from a remote pane's terminal opens the forge
on that pane's own machine with a terminal launch and its group.

**Usage and resets.** forge looks up allowance by profile key through a
reachable enrolled gateway. the machine picker chooses the launch target.
quota keeps its measurement time across launch-machine changes and cannot
gate creation. the sheet keeps the draft while the owner reads allowance
or reviews terms, and uses its own enrolled credential to confirm directly
on the privately pinned route. an unconfirmed spend remains unknown when
the view reopens.

**Directory field.** Exact empty means home (`~`). A draft beginning `/` or
`~` is a literal: the phone checks its grammar, the host its existence at
creation, and it never searches. Leading whitespace before a path,
whitespace-only and display-unsafe text are invalid and stay editable.
Anything else is 1–8 search words within 256 bytes and must be resolved to a
literal before creation. Empty input offers home, then the distinct cwd values
of the selected machine's local sessions (remote cwd never suggests a local
launch); a query offers the host's zoxide results 150 ms after the last edit;
`browse home` is always offered. Accepting a choice touches no filesystem.

**Group field.** Choices are the observed labels of every retained snapshot,
ranked against the typed text: exact, ASCII-case-insensitive equal, prefix,
substring, then ordered subsequence, ties in label order; only ASCII folds, and
matching never rewrites the draft. A nonempty draft without an exact match also
offers `use label: <text>`. An explicit `unassigned` choice (first when empty,
last otherwise) means no membership and is distinct from a group named
`unassigned`. Observations may be stale: a choice is typing help, and the
target's admission still decides save. An empty draft is unassigned. A `422
GroupInvalid` puts the host's message under the field, failure-toned, until
the next edit; accepting the unchanged draft is not one. Every other failure
keeps its slot. The desktop ranks the same way
after normalizing its draft to NFC; its keys are in the desktop section.

**Both fields.** Focusing one opens its bounded choices in the same sheet and
closes the other's; an edit returns the list to its top; tapping a choice fills
the draft and ends text entry; keyboard next accepts the directory's valid
literal or default, or any chosen group draft, and never picks a result or
submits. Back first hides the keyboard, then closes the choices, then the
sheet. Autocorrect and capitalization are off; paths render left-to-right.

**Browse home.** A secondary page of the Forge sheet on the selected machine.
It opens `~` and navigates only host-returned children and parent. A local
basename filter (at most 256 scalars) ranks exact, prefix, substring, then
ordered subsequence under root-locale lowercase, ties by shorter basename,
then server order. Dot-folders are hidden by default, with a toggle only when
some exist. Back history keeps up to 32 views with their filter, hidden flag
and scroll position. Loading keeps the previous rows and disables parent,
folders and use; failure reactivates retained rows; transport and internal
failures offer retry, unavailable and too-large listings offer `enter path`.
`Use` writes only the directory draft, clears a directory rejection and returns
to the field; back from the root, cancel and `enter path` return to the
unchanged field. Backgrounding settles a loading browse to its retained view
(or the form) and drops a search, with no retry, focus or keyboard.

**Outcome.** Success opens the new session's terminal and, unless the current
view already admits it, selects its group (or unassigned) at the top. A
definite failure keeps the draft with the rejection. An unknown outcome closes
the forge, marks that machine's inventory stale and holds a recovery notice
naming the one available repair: `Pull down to check again`, reconnect the
fleet, or reset the fleet outside the app. Once that machine reads fresh it
offers `Resume draft` or `Discard`. A forge still pending when the app leaves
the foreground becomes the same recovery.

### Saved state

`MainActivity` installs the entry into its saved-state registry once, before it
constructs the controller. The capsule is a primitive bundle under
`dev.niels.skidbladnir.dashboard-entry`:

| Key | Value |
| --- | --- |
| `version` | `4` |
| `viewKind` | `needsInput`, `all`, `unassigned` or `named` |
| `viewLabelSha256` | Named only: the label fingerprint |
| `anchorKind` | `none`, `session`, `space` (a group heading) or `unassigned` |
| `anchorSha256` | Session or space only: the fingerprint |
| `fallbackIndex`, `offsetPx` | First visible rendered index and pixel offset; both 0 without an anchor |

A session fingerprint is SHA-256 over `skidbladnir.dashboard-card.v1`, then the
machine handle, tmux ID and identity token, each preceded by its 4-byte
big-endian UTF-8 length; a label fingerprint is SHA-256 over
`skidbladnir.space-label.v1`, the label's 4-byte length and the label. The
capsule holds no inventory, raw label, name, path, token, draft, attachment or
credential, and nothing else persists dashboard state: no preferences, file,
tmux option or gateway field.

An unsupported version starts `all` at the top; a malformed current-version
capsule is a trusted-state defect and crashes. A restored named view whose
label is unobserved stays selected as `previously selected group` until an
inventory shows it. While restoration is pending the collection shows only a
progress mark, and a save re-emits the pending capsule unchanged. Restoring
scrolls to the anchor's current index, else to the clamped former index.
Selecting another view cancels a pending restoration; selecting the active
view does nothing. A return from a terminal that never presented output
verifies inventory as a pull does. Terminal access loss returns to the
dashboard at the top of the same view with that machine's notice.

### Phone errors

- A failed inventory read downgrades only its machine: fresh or superseded
  becomes stale with its snapshot, reading becomes unreachable. A failed
  pressure read: fresh becomes stale, reading becomes unavailable.
- `401` becomes auth required. `409 MachineIdentityMismatch`, or a success
  naming another handle, becomes identity changed. Either stops that machine's
  polling, fails its open forge with the rejection, drops its confirmation and
  group editor, posts a dashboard notice and closes its open terminal.
- a roster rename preserves a machine's active requests. removal or replacement
  of its credentials or origin retires its group editor and any close preview
  that depends on it. rejoining cannot revive that preview. a creation draft
  and a recovery notice keep their own machine bindings. each completed stop
  releases only its own pending button.
- A refresh that reaches no live poller posts a notice naming each machine's
  access state.
- Copy names its machine and claims nothing tmux did not report. Recovery copy
  names only a path that exists for the target's modeled access: `Pull down to
  check again` when reachable, `Reconnect fleet` for auth, fleet reset outside
  the app for identity.

### Phone accepted limits

- No screen-reader support: no curated narration, roles, headings, live
  regions or custom actions. TalkBack reads Compose's merged visible text and
  the descriptions of the two text-less controls (the card overflow and the
  Forge seal). Labels carry no bidi isolates, so an RTL name may reorder
  neighbouring punctuation; paths stay left-to-right.
- Pull has no tap, menu or accessibility equivalent.
- One dashboard context: no per-view position history. A cold launch or an
  OS-discarded task starts at `all`, top. A deleted anchor clamps its index,
  since no neighbour list is saved and so no inventory persists; offsets land
  approximately after layout changes; the strip's scroll offset and input
  focus are not restored.
- Machines and notification settings sit behind the header overflow.
- Card seals are not individually distinguishable; recognition is seal plus
  names ([design language §11](design-language.md#11-dwarf-seals-procedural-portraits)).
- Directory search covers zoxide-visited paths only; browsing covers Home only;
  links that escape Home are reachable only by literal entry. Listings are
  advisory: creation re-validates, and under concurrent change a listing may
  show an entry's earlier kind ([FIFO hang](issues/directory-listing-fifo-hang.md)).
- Label fingerprints leak equality and are dictionary-guessable. They keep raw
  labels out of the OS-held bundle; they are not secrecy.
- An invalid group label costs one round trip. A lone surrogate in a group
  draft leaves `GatewayClient`'s UTF-8 encoding as `?`, and the host stores that.
- Open: [sheet uniformity](issues/sheet-uniformity.md),
  [interaction redesign](issues/phone-interaction-redesign.md),
  [visual redesign](issues/visual-redesign.md),
  [invisible label characters](issues/group-label-invisible-characters.md) and
  the phone checks in the [archived acceptance record](https://github.com/NielsdaWheelz/skidbladnir/blob/d1733a890a3783776568f3561d495ecdda05c6d6/docs/issues/unrun-acceptance.md).

## 14. Phone terminal

The phone renders one tmux client of one exact session. Kotlin owns the
connection, credentials and Android surfaces; a packaged xterm.js page owns
rendering, input encoding, modifiers, touch, selection and grid fitting. They
meet only at the page port. Four constraints explain the rest: the window is
shared with every other client under tmux `window-size latest`, so any grid
change resizes it for everyone; the bearer never enters the WebView; nothing is
replayed; terminal content stays transient.

### Phone terminal concepts

- **Attempt**: one entry into the terminal screen for one `SessionTarget`
  (machine handle, tmux ID, identity token). Its `TerminalAttachment` owns at
  most one page, one connection and one notification visit. The page and socket
  call that object directly. Leaving retires it, including pending callbacks.
- **Page**: `assets/terminal` inside `LockedTerminalWebView`, one per attempt.
  A failed page never recovers.
- **Page port**: the one web-message channel between native and page,
  internal to one APK.
- **Connection status**: `Preparing` (no page) → `Connecting` (page ready) →
  `Connected(attachedClients)`; any failure → `ReconnectRequired(message)`.
- **Viewport**: `Pending | Fitted(columns, rows) | TooSmall`, the effective
  state the attachment derives from page measurements, apart from connection
  status.
- **Text size**: one phone-wide nominal size, 12..24 sp in steps of 1,
  default 16. The bounds are product choices, not optima, and the default
  awaits the owner's readability check ([archived sizing acceptance](https://github.com/NielsdaWheelz/skidbladnir/blob/ba60841d3eeefde94eda0aea623f81f4133e88e2/docs/terminal-readable-sizing.md#red--green--refactor-and-acceptance)).

### Phone terminal owners

| Owner | Owns |
| --- | --- |
| `SkidbladnirController` | Navigation, machine authority, attempt entry and retirement, text-size writes |
| `TerminalAttachment` | Page readiness, viewport, connection status, admitted input and the first presented notification visit |
| `TerminalConnection` | The wss: opening resize, frame order and bounds, the input queue |
| `LockedTerminalWebView` | WebView lockdown, the port decoder, the output budget, IME requests, selection haptic and too-large toast |
| `TerminalSelectionToolbar` | the floating passage actions, back handling and the clipboard write |
| `terminal.js` | xterm, fitting, the input reducer and modifiers, deck encoding, paste sanitizing, IME containment, touch, wheel and tap routing, selection ranges and snapshot |
| `TerminalScreen` | Insets, rail, sheets, overlays; mirrors page snapshots |
| `TerminalTextSize` | The committed size file |

### Phone terminal invariants

1. At most one attempt is live; entering a terminal leaves the previous one.
   The phone names a session only by `SessionTarget`, never a raw tmux target;
   the gateway checks the lifetime at attach.
2. Leaving (detach, Back, backgrounding, page or connection failure, loss of
   the machine's authority, closure, another entry) closes only the owned
   client. Nothing is buffered or replayed; re-entry is a fresh attempt with a
   fresh page and empty scrollback. Activity or process recreation, including
   a font-scale change, lands on the dashboard and never reopens a terminal.
   Rotation and keyboard changes keep the attachment (the activity handles
   those configuration changes) and only refit.
3. The bearer, machine pin and identity header stay in Kotlin. The page has no
   network, file, storage, navigation or JavaScript-bridge capability.
4. One ordered ingress: typed, IME, dictation, paste, deck, wheel and tap
   reports and xterm's automatic replies all leave the page as UTF-8 bytes,
   in order, and the connection sends them unchanged.
5. The page publishes only whole-cell grids fitted to its measured box in the
   loaded font, capped at 1024 × 512 and never raised to a floor. The wss opens
   only after page `Ready` and the first fitted grid, which is its first client
   frame. At socket creation the notification visit samples the latest admitted
   active pane. The first output applied by the owned page acknowledges that
   visit once. Below 20 × 5 the page keeps its last grid and publishes
   `ViewportTooSmall` once per episode; recovery republishes `Resize` even when
   unchanged. During passage review, the attachment holds the latest fitted
   update without changing the effective viewport. A `ViewportTooSmall`
   measurement takes effect immediately and clears any held fit. Closing review
   applies a held fit only if it differs from the effective viewport. Without a
   later valid fit, the viewport stays too small and user input stays disabled.
6. User ingress (touch, focus, typing, deck) needs `Connected` and `Fitted`.
   Output reaches the page independently. Once connected, xterm's automatic
   replies continue even in a too-small viewport.
7. Chrome never changes the terminal's box. Only the keyboard, rotation,
   window size and font scale do; text size changes only the grid. The rail is
   one row whose height depends only on font scale.
8. The page alone owns the armed flags for Ctrl, Alt and Shift, and
   publishes all three in one `ModifierState`: all-off before `Ready`, all-off
   before the input that consumes armed ones, never an unchanged snapshot.
   Every input consumes all three. Reset emits no input and happens on page
   failure, disable, window-focus loss, rotation, opening a sheet or
   confirmation, sending an interrupt, and leave. Compose mirrors the current
   attempt's snapshot and never toggles optimistically.
9. `Detach` destroys nothing. Closures exist only in the session sheet and
   commit only through the confirmation.
10. The page owns, before xterm, every touch stream that starts on xterm's
    screen and every stream while a gesture or selection exists. A stream it
    cannot own whole (a second contact, a non-cancelable or edge start, a start
    during a claimed gesture) is swallowed until every finger lifts and emits
    nothing. Touch never fails the page.
11. Each wheel unit takes exactly one route; at most one remote unit leaves per
    animation frame, and nothing after release.
12. Selection emits no terminal input. Only an explicit `Copy` writes the
    clipboard, at most once per selection, with exactly the release snapshot.
    Selected text leaves the page only in `SelectionAvailable`. Production
    never reads the clipboard. Phone-screen review belongs to the attached
    session lifetime and its frozen bytes. Passage actions keep the page's
    original default target through inventory updates. The pane in that target
    identifies a destination for other review actions and carries no pixel
    provenance.
13. Terminal bytes, keys, touch coordinates and selected or clipboard text
    stay out of logs, android activity state and analytics. keeping or quoting a passage writes its selected bytes to the private review store.
14. The text size shown and applied is the committed one. Orientation,
    keyboard, machine and session never rewrite it. Android text scaling is
    applied once, natively (`applyDimension(SP) / density` CSS px, with
    `textZoom` 100 and zoom off).

### Terminal connection

`GET /v1/sessions/{tmuxId}/terminal` over wss, with the bearer, the machine pin
and the session identity and pane headers described in [attach and handoff](#attach-and-handoff).
[Attach and handoff](#attach-and-handoff) owns the host side.

- Phone → gateway: text `{"kind":"Resize","columns":c,"rows":r}` within
  20..1024 × 5..512, first and within 5 s; binary input in frames of at most
  64 KiB; `{"kind":"Detach"}` then close 1000 on leave. More than 1 MiB of
  queued input fails the connection.
- Gateway → phone: `Hello{attachedClients}` once and first,
  then `Presence{attachedClients}` and binary output of at most 64 KiB, and at
  most one final `Error{error{code,message}}`.
- The phone decodes each text frame once, tolerantly
  ([wire invariants](#gateway-wire-invariants)), and reads only `kind`, `attachedClients`
  and an error's `code` and `message`. `Hello` and `Presence` both report the count.
  A gateway error frame or refused upgrade with a gateway error envelope keeps
  its code and message. Authentication and identity failures enter machine
  recovery. The reconnect panel displays the gateway's wording for other
  failures, including an unfamiliar code.
  The gateway owns frame ordering, counts and size bounds.
- An undecodable text frame, an unknown kind, a missing read field, a close, or
  a transport failure is `ReconnectRequired`.

### Page port

Native posts the handshake as a window message carrying the one port:
`{"longPressMilliseconds":n,"fontSizeCssPx":x}`
(n from `ViewConfiguration`, a positive integer; x finite and positive).

| Native → page | Meaning |
| --- | --- |
| Binary `ArrayBuffer` | 1..65536 output bytes, posted as they arrive |
| `Accessory{key}` | One of `Escape Slash Shift Home Up End PageUp Tab Control Alt Left Down Right PageDown` |
| `ResetInputState` | Reset modifiers and gesture, dropping any selection |
| `FontSize{fontSizeCssPx}` | A committed text size |
| `ClearSelection{releaseId}` | The toolbar closed or could not open; drops the matching page-local release id |

| Page → native | Meaning |
| --- | --- |
| `Ready` | Port bound; once |
| Binary `ArrayBuffer` | 0..1 MiB of UTF-8 input bytes |
| `Resize{columns,rows}` | A fitted grid |
| `ViewportTooSmall` | Below 20 × 5 |
| `ModifierState{control,alt,shift}` | Boolean flags, true when armed |
| `ImeRequested` | A tap asks for the keyboard |
| `OutputApplied{bytes}` | xterm wrote one frame; one per frame, in order |
| `SelectionStarted` | A long press selected; native plays the long-press haptic |
| `SelectionAvailable{releaseId,anchorX,anchorY,capture}` | frozen text with a newline between physical rows, relative utf-8 selection offsets and clipping flags. anchors are fractions of the window. the selected text can be copied locally up to 256 kib |
| `SelectionCleared` | The page dropped a selection it held |
| `SelectionTooLarge` | The release text exceeded 256 KiB and was cleared |
| `PageFailure` | The page is dead |

Both ends ship in one APK: no version, negotiation, alias or fallback, and
neither end re-checks the bounds the other guarantees. Each end reads only the
fields it uses; an unparseable message, an unknown kind or accessory key,
or a missing or mistyped read field fails the receiving end for
good, and extra fields are ignored. Each direction is FIFO, so no correlation
token exists. Native admits at most 1 MiB of output posted and not yet
acknowledged; more fails the page. The first acknowledgement while the app is
foreground presents the attempt's notification visit.

### Terminal input

The key deck is one fixed 2 × 7 matrix, `Esc / Shift Home ↑ End PgUp` over
`Tab Ctrl Alt ← ↓ → PgDn`, of equal minimum-size cells; when the measured
labels exceed the width, both rows scroll together. Keys are raw terminal
input: no lifecycle, navigation, macro or local-history key, and PgUp/PgDn
never scroll locally. Each enabled tap plays the keyboard-tap haptic.

Encoding, from one modifier snapshot, with `m = 1 + shift + 2·alt + 4·ctrl`:

- Arrows, Home, End: xterm's normal or application-cursor sequence; modified,
  `CSI 1;m A/B/C/D/H/F`. PgUp, PgDn: `CSI 5~`, `CSI 6~`; modified `CSI 5;m~`,
  `CSI 6;m~`.
- Tab is `HT`, or backtab `CSI Z` under Shift; Ctrl leaves it, Alt prefixes
  `ESC`. Escape and slash ignore Shift.
- Ctrl, then Alt, apply to a proven key: a deck literal, or a typed unit that
  xterm's `onKey` proves is one printable ASCII keystroke. Ctrl uppercases
  ASCII letters, maps `@`..`_` to `& 0x1f` and `?` to `0x7f`; Alt prefixes
  `ESC`. IME commits, composition, dictation, paste, non-ASCII and
  multi-character text stay literal and still consume all three. Shift never
  changes text.

Shift exists for Codex's pending questions (Shift+←/→) and Claude's mode switch
(Shift+Tab): providers interpret keys, skid never detects a question.
Alt+Shift+Tab is `ESC CSI Z`, deliberately unlike xterm's physical-key
evaluator. Gboard supplies hyphen and capitals.

Gboard owns typing, dictation (editable, never auto-sent) and the paste UI;
Enter is CR. Paste drops C0 except tab and newline, DEL and C1, turns CR and
CRLF into LF, drops unpaired surrogates, and wraps the result in bracketed
paste when the application asked. An unpaired surrogate in other input fails
the page before sending that input. Only a tap and deck keys focus xterm's
helper textarea, so page-sent input never fakes a focus-in. IME composition is
clipped to the terminal edge, and page and WebView both pin scroll at the origin.

### Touch and selection

One page state machine per stream: `Composing | Pending | Scrolling |
Selecting | Selected | PendingSelected | BlockingSelected | Blocked`.

- A stream that starts during IME composition, with no released selection, is
  consumed whole without effect; the next fresh gesture routes normally.
- Slop is 8 CSS px. Before the long-press timeout, vertical-dominant travel
  claims scroll and horizontal-dominant travel blocks the stream. Over a
  released selection a drag is swallowed and keeps it; a tap drops it.
- Scroll accumulates signed travel and emits, per animation frame, one wheel
  unit of whole rows at the start cell, clamped to the screen with excess debt
  dropped. Release sends one bounded correction to the absolute travel.
- A wheel unit routes: mouse tracking `vt200`, `drag` or `any` → one SGR wheel
  report; else the alternate buffer → one cursor up or down (application mode
  respected); else local `scrollLines`, no input.
- A sub-slop release focuses the terminal, sends an SGR primary press and
  release when the application tracks the mouse (press only under X10), then
  `ImeRequested`. Native raises the IME only while live, enabled, shown and
  window-focused. The page never asks while it holds a selection.
- At the long-press timeout the page selects the word under the finger even
  under mouse reporting: the cell alone when blank, else the run of cells
  without `` ()[]{}',"` `` or space, continued across soft wraps. Hold-drag
  extends by cells and, beyond the top or bottom edge, scrolls 1..15 rows per
  50 ms tick. An xterm marker anchors the word, so it follows its text as
  output scrolls; the range is reapplied on every move, tick and release.
- release freezes the displayed rows, nearby context and selection on grapheme
  boundaries. an empty selection clears. a selection larger than 256 kib clears
  with a toast. the focused phone offers copy, quote, note and ask at the release
  point. losing focus closes the selection.
- The page drops a selection on a new tap, a second contact, window blur, page
  hide, reset or failure. One still being made also drops on textarea blur or
  resize, and when its anchor row leaves the buffer or the buffer switches.
- `Copy` writes `ClipData.newPlainText("Terminal selection", snapshot)` with
  `EXTRA_IS_REMOTE_DEVICE`, closes the toolbar and sends `ClearSelection`. The
  system clipboard preview is the only success feedback, so
  `EXTRA_IS_SENSITIVE` stays unset.
- Back closes the toolbar first, through an overlay-priority callback, because
  the floating action mode does not consume Back; the next Back detaches.
- A window capture listener stops xterm's own copy handler, so the page never
  writes the clipboard.

### Terminal chrome and sizing

Top to bottom: the rail (under the status bar), the terminal, the key deck and
a band filling the navigation-bar or keyboard inset; their surfaces are in
[design language §13](design-language.md#13-component-register).
`TerminalScreen` is the sole inset owner; the app pins dark system bars on any
system theme.

- The rail is `Detach` (Back is equivalent), then one control showing the tmux
  name over `<place> · <presence>` that opens the session sheet. Place is where
  typed input runs, host first: `macbook`; `devbox via macbook` for a resolved
  SSH/mosh pane; `remote via macbook` when the destination is unknown. Presence
  is `preparing`, `connecting`, `input frozen` or `N client(s)`; only frozen
  input is coloured.
- `Read` uses the session target rendered on the rail. The controller admits
  the action only while that rail's attempt still owns the terminal screen.
- The session sheet holds status and context and routes to existing owners:
  `rename`, `new terminal on <owner>` (create-here on a local pane, the
  source-scoped forge on an SSH/mosh pane), `text size · N`, then the card's
  lifetime rows `send interrupt` (unconfirmed, toast receipt),
  `close terminal only` and `interrupt and close terminal` (both confirmed).
  the app process owns a confirmed close across activity recreation. clean
  completion is silent. an incomplete result leaves a close details action
  on the current surface. the terminal returns to the dashboard when its
  exact lifetime closed. details survive later actions until cleared or exit.
  Rows disable while a rename or close is pending or their owner would refuse.
  Inferred status shows only here while attached.
- The too-small overlay covers terminal and deck above the inset band, so it
  never moves the WebView's bounds and stays reachable at zero height. It
  offers `Hide keyboard` while the IME is up and `Text size`; there is no
  automatic shrinking. `Detach` stays outside it.
- The text-size sheet steps `−`, `+` and `Reset to 16`, each admitted only
  while the page is live, no write is pending and the value changes.

Rejected, because each would resize the selected shell or cost a scarce row:
hiding the status bar, an auto-hiding or bottom rail (it would put `Detach`
over `Esc`), a deck menu key (eight 48 dp keys overflow a 384 dp phone), pinch
zoom (column reflow, and it competes with selection).

### Page and files

- `filesDir/datastore/terminal-text-size` uses the same private file replacement as
  the fleet credential, push registration and review notebook. writes sync the staged
  contents, atomically rename them and sync the directory before reporting success.
  after a lost directory-sync confirmation, a fresh read confirms the selected file
  before returning it. a failed write keeps the prior size on screen. the file holds
  exactly two ASCII digits, 12..24. Absent means 16; anything else is a read
  failure. The size loads before the page exists.
- `assets/terminal/` (`index.html`, `terminal.css`, `terminal.js`, `vendor/`)
  is served only at `https://appassets.androidplatform.net/assets/terminal/`;
  every other request answers 403 and other main-frame navigation is refused.
  The CSP is `default-src 'none'` with bundle-only scripts, styles and fonts,
  plus the inline style elements and attributes xterm generates.
- The tmux client advertises `RGB` and runs with `TERM=xterm-256color`; the
  page owns one palette ([design language §10](design-language.md#10-terminal-theme)).
- Geometry is published only after both JetBrains Mono faces load (on failure,
  monospace); the page then re-measures xterm's cell through its private
  `_charSizeService`.
- `screenReaderMode` stays on: it selects xterm's keydown and `insertText`
  input path, and with it off stock xterm lost the first Gboard letter in 4 of
  72 emulator runs against 0 of 87. The phone has no screen-reader support
  ([design language §14](design-language.md#14-accessibility-floor)).
- `vendor/` holds verbatim upstream bytes, never edited, with no build step or
  check:

| File | Source | Identity |
| --- | --- | --- |
| `xterm-6.0.0.js` | `package/lib/xterm.js`, npm `@xterm/xterm@6.0.0` | Tarball `sha512-TQwDdQGtwwDt+2cgKDLn0IRaSxYu1tSUjgKarSDkUM0ZNiSRXFpjxEsvc/Zgc5kq5omJ+V0a8/kIM2WD3sMOYg==`; file SHA256 `14903579ff54664cd72f8e8699e6961a6272c21863ec1c3b118cdc8af5d4a972` |
| `xterm-6.0.0.css`, `xterm-6.0.0.LICENSE` | `package/css/xterm.css`, `package/LICENSE`, same tarball | Byte-identical |
| `xterm-addon-fit-0.11.0.{js,LICENSE}` | `package/lib/addon-fit.js`, `package/LICENSE`, npm `@xterm/addon-fit@0.11.0` | Tarball `sha512-jYcgT6xtVYhnhgxh3QgYDnnNMYTcf8ElbxxFzX0IZo+vabQqSPAjC3c1wJrKB5E19VwQei89QCiZZP86DCPF7g==` |
| `JetBrainsMono-{Regular,Bold}.woff2`, `JetBrainsMono-2.304.LICENSE` | `fonts/webfonts/` and `OFL.txt`, JetBrains Mono v2.304 release zip | Byte-identical |

Re-verify from the repository root:

```sh
curl -sL https://registry.npmjs.org/@xterm/xterm/-/xterm-6.0.0.tgz -o x.tgz
openssl dgst -sha512 -binary x.tgz | base64
tar -xzOf x.tgz package/lib/xterm.js | cmp - android/app/src/main/assets/terminal/vendor/xterm-6.0.0.js
rm x.tgz
```

An xterm upgrade is a file swap, a check that `_charSizeService.measure()`
still exists, and a rerun of the phone typing, touch and selection journeys.

### Phone terminal errors

- Page failure (a rejected message, over-bound input or output, an asset or
  HTTP error, a renderer crash, 10 s without `Ready`) immediately freezes input
  and opens the reconnect panel. If a connection exists, the attempt still owns
  its first failure and applies it on delivery. Otherwise the attempt retires
  immediately. The panel says no input will be replayed and offers `Reattach`
  (a fresh attempt) and `Back to Dwarves`.
- The reconnect panel shows the gateway's message when available and
  `Reconnect required.` on local loss. For `TerminalConfigurationUnsupported`
  the gateway names the three tmux options the owner needs to change.
- A connection failure of `Unauthenticated` or `MachineIdentityMismatch` ends
  that machine's access and returns the phone to the dashboard.
- A text-size read failure blocks the page with `Retry` (a reread); a write
  failure keeps the prior size and says so. Nothing retries automatically.
- A clipboard `SecurityException` keeps the toolbar for another explicit try;
  a toolbar that cannot start clears the selection.

### Phone terminal assumptions

- tmux enables SGR 1006 with every mouse mode, so the page encodes every
  report as SGR whatever encoding the application negotiated.
- A resizing client becomes the window's latest before tmux recalculates
  sizes, and `#{window-size}` resolves the session's current window option,
  then the global one (read from tmux source, not run).
- The API-36 WebView withholds PointerEvent move and up after a long press but
  keeps TouchEvents, so the page uses TouchEvents; xterm misreads constructed
  DOM wheel events, so the page never synthesizes them.
- Stock xterm on a physical phone (ANSI, Unicode, IME composition, editable
  dictation, clipboard, automatic DA/DSR/CPR replies, resize and rotation) is
  `NOT_RUN`, owner-accepted; only an emulator differential, with its own gaps,
  qualifies it ([phone acceptance](issues/stock-xterm-phone-acceptance.md)).

### Phone terminal accepted limits

- One swipe is local scrollback or shared application input, by mode; a wheel
  into tmux moves what the laptop sees. No fling; remote velocity is capped at
  one unit per frame. A physical mouse wheel bypasses the page router.
- Readable text costs columns; concurrent clients alternate the shared size;
  reflow can move content; conflicting tmux overrides need the operator.
- Opening a sheet takes window focus: Gboard hides, modifiers reset and the
  selected shell resizes until the keyboard returns.
- One-shot modifiers must be re-armed per shortcut, and any intervening
  `Input`, including an automatic reply, consumes them. The five-letter
  `Shift` label can force shared deck overflow on a narrow phone.
- A gesture that starts during composition is lost.
- Selection: the highlight can vanish for one tick when tmux resends mouse
  modes, and later output can change highlighted cells, but `Copy` stays the
  release snapshot. Rows shifted in a region not starting at row 0 (a lower
  split pane) do not move the anchor, and a text-size change during a hold
  leaves it in the old grid. Word bounds differ from xterm's own at soft-wrap
  separators and exact cell boundaries. There are no post-release handles, and
  clearing after `Copy` prevents an immediate re-copy. A `ClearSelection`
  crossing a newer selection leaves its highlight and toolbar intact.
- The system preview shows copied text and Android may retain or sync the
  clip; the remote-device extra is a rendering hint, not a guarantee.
- Output frames queued on a stalled UI thread are uncounted until it runs.
- Open records: [stock xterm phone acceptance](issues/stock-xterm-phone-acceptance.md),
  [resize churn](issues/terminal-resize-churn.md),
  [landscape keyboard](issues/terminal-landscape-keyboard.md),
  [IME reshow](issues/terminal-ime-reshow-selection.md).

## 15. Operations

### Installation

A host archive holds the `skidbladnir` binary, `release-v2.json` `{platform,
sourceSha, version}`, `providers/shell-init`, `providers/terminal-context-init`,
`providers/skid-agent-launch`, `managed/`, `third-party-notices.txt`,
and, on mac, the signed `Skid.app` and `terminal-runtime/SkidTerminals.app`.
the gateway and terminal host have distinct stable signed identities. the archive
ships the worker’s python runtime and the opt-in workflow engine. session startup
downloads nothing. supported: `darwin-arm64` on macos 26+; `linux-amd64` on
ubuntu 24.04+ or arch-family (`ID=arch`, or `arch` in `ID_LIKE`) with systemd
user services (`internal/install/platform.go`); the browser and terminal service
use the fleet's pinned tmux `3.8-skid3`; android 13+ (min sdk 33, target
36) with google play services, where the owner waives verification on versions
older than the test phone's.

`bash install [vX.Y.Z]` (the release's bootstrap; latest stable when omitted)
verifies and hands off to the archive's own `skid install`. Installed commands:
`skid install | update [--version vX.Y.Z] [--archive PATH --signature PATH]
[--restart-terminals]` and
`skid uninstall`, each printing its help to stdout on `-h` or `--help`; one
installation operation runs at a time (`install.lock`).

1. Trust starts at the bootstrap. `scripts/install` embeds the Ed25519 release
   public key; a key fetched beside an archive would authenticate nothing.
   Archives are signed over their SHA256 digest, and the installed binary
   verifies with its compiled-in key (`internal/install/release-public-key.pem`),
   so rotating the key needs a new bootstrap on every host. The bootstrap needs
   curl and OpenSSL 3+ (`pkeyutl -rawin`); on Mac it installs Homebrew
   `openssl@3` when the system one lacks it.
2. Nothing skid-owned changes until an archive is verified, safely extracted (no
   absolute or `..` paths, no duplicates, regular files and directories only),
   matched to this platform, its binary's `version` equals its manifest and, on
   mac, strict signature, pinned signer, identifier and designated-requirement checks
   accept the gateway and both apps before any signature normalization. a release older than
   `current/release.json` is refused.
3. Layout: `${XDG_DATA_HOME:-~/.local/share}/skidbladnir/releases/<version>-<sha>`,
   `current` a symlink to one, `~/.local/bin/skid` into `current`. Install
   keeps the terminal runtime at `terminal-runtime/`, beside `releases/`.
   an existing tree swaps atomically on filesystems that support directory exchange.
   other volumes use staged displacement and restoration.
   gateway-only updates stop only the gateway/notification jobs, switch `current`,
   prove readiness, then prune unoccupied releases. a live worker keeps its resolved
   interpreter tree. tmux records the original release helper for each managed launch.
   its files remain until the pane closes, even if shell startup spans several updates.
   an unattributed compatible interpreter or an older launch through the mutable
   selection keeps all releases. replacing an occupied release requires its sessions to close.
   an unchanged normalized runtime payload,
   signer/requirement and effective service definition leave its files/job/pid intact.
   after signature verification, comparison excludes code signatures and the Go
   build ID/Mach-O UUID metadata in scratch copies only. executable code, data and
   resources still match exactly; build identity alone does not force a restart.
   runtime artifacts contain no gateway version/source stamps. an actual runtime
   difference requires a drain or explicit checkpoint-preserving restart; no deferred update or second
   implementation. failures name the completed stage and failed component.
4. skid owns fixed paths by name and records nothing: `releases/`, `current`,
   `bin/skid`, `terminal-runtime/`, its service files and two marked shell blocks. install overwrites
   them; hand edits inside them are lost.
5. Shell blocks: a `managed shell` block goes last in `.bashrc`, the bash login
   file (first of `.bash_profile`, `.bash_login`, `.profile`),
   `$ZDOTDIR/.zlogin` and `$ZDOTDIR/.zshrc`, with `ZDOTDIR` as zsh itself
   resolves it. Its first line runs in every shell that reads it and prepends
   `~/.local/bin` to `PATH` only when absent, so new login and interactive
   shells find `skid`, while sourcing it again or an order the user chose
   changes nothing; install's last line names `export PATH` when the invoking
   shell's `PATH` lacks `~/.local/bin`. The rest sources
   `current/providers/shell-init` only when `SKIDBLADNIR_SHELL=1`.
   `.zshrc` also starts with a `managed zsh prompt` block
   that turns off powerlevel10k's instant prompt only in the exact shell skid
   started, because its cached preamble can redirect the first command's
   terminal. Symlinks are followed, modes kept, files replaced atomically; an
   incomplete or duplicated block stops installation. dev-server's dotfiles rely
   on this placement (`internal/install/shell.go`).
6. services: linux uses independent `skidbladnir.service` and
   `skidbladnir-terminals.service`; neither stops with the other. the terminal
   unit runs foreground tmux with `Restart=always`, `RestartPreventExitStatus=78`.
   startup before login still needs `sudo loginctl enable-linger UID`; without
   linger both services and their sessions stop at logout. install reports this
   host policy and an inactive tailscaled service without changing either. mac uses
   `dev.niels.skidbladnir`, `dev.niels.skidbladnir.notifications` and
   `dev.niels.skidbladnir.terminals`. the terminal host runs with
   `KeepAlive {SuccessfulExit:false}`, `ProcessType=Interactive` and ordinary process
   group cleanup; collision maps to success, unexpected tmux completion to failure.
   keep responsive scheduling. job environments contain explicit home/path/locale
   and xdg directory roots, no fleet/provider credentials. terminal readiness proves
   a reachable managed lifetime with `exit-empty off` and `exit-unattached off`.
   gateway readiness proves the new service lifetime and authenticated existing
   `/v1/local/status` for the installed version; its wait allows the existing
   30-second recovery budget plus five seconds of native startup. mere registration
   is not success.
7. Missing tmux or Tailscale install through Homebrew (`tmux`, cask
   `tailscale-app`; Homebrew is a prerequisite), apt plus Tailscale's official
   installer, or pacman; privilege prompts are the user's. providers, zoxide,
   ssh and mosh are never installed. pacman confirms on the controlling terminal;
   without `/dev/tty`, installation refuses before stopping services.
8. `skid update` runs the installed binary's installer, so a release's installer
   changes apply from the following update, or at once through its own
   `bash install TAG`. Running desktop browsers keep their loaded binary until
   reopened.
9. runtime replacement and uninstall require a drain: finish work, close tmux
   sessions, pause native/automated session creators and let the gateway save an
   empty checkpoint. preflight must prove an exact empty managed lifetime or process
   absence, including any recorded source; unavailable is never empty. stop the
   gateway, verify the checkpoint is still empty/readable, then recheck the exact
   server immediately before stopping it. a missing checkpoint is acceptable;
   a nonempty/unreadable one requires repair using the current installation.
   there is no transaction with native tmux clients: the accepted cost is a short
   maintenance window. pause manual gateway launches during installation too;
   an exclusive bind preflight refuses an existing unrelated listener after the old
   managed gateway exits. no force flag or checkpoint deletion. uninstall performs
   this before touching tailscale/services/files, then removes both services, owned
   runtime paths and shell blocks. settings, private state, provider data, the tmux package and
   shared packages remain; there is no purge.

`--restart-terminals` explicitly authorizes restarting the selected default server,
including an unmanaged server, after pausing new work and finishing important turns.
normal installs still refuse unmanaged servers. the installer must run outside the
selected tmux tree. it stops the gateway, takes the existing workspace writer lock,
validates the unattempted schema-2 checkpoint against the exact live source and full
current graph, and reconfirms usable distinct resume targets for every recognized
agent. unrecognized foreground programs or missing resume coverage refuse before
shutdown. no prompt, terminal text, account data or conversation id enters its report.

after final validation the installer matches the selected kernel lifetime against
the shutdown observation. native supervisors stop by service label, so the quiet
maintenance interval must last through that command. the installer establishes
a managed empty destination, releases the writer lock and starts the gateway;
ordinary recovery durably claims and reconstructs once. partial installation failure
preserves the recipe; a proven-lost source can retry setup without replacing it with
an empty checkpoint. `attempted=true` never resets. no checkpoint schema migration,
compatibility bootstrap or live process adoption. uninstall remains drain-required.
fresh installation remains `bash install`, then `skid`.

### Release

`scripts/release TAG` runs on the Darwin arm64 signing host.

1. Preconditions: a clean worktree at exact `origin/main` of the original public
   repository, immutable releases enabled, a successful hosted `verify` push run
   for that SHA, a tag that exists nowhere and whose Android version code
   (`major*10^6 + minor*10^3 + patch`) exceeds every existing tag's. Keys:
   `SKIDBLADNIR_MAC_SIGNING_IDENTITY` (SHA1 of the certificate pinned by
   `internal/install/mac-signing-cert.sha256`, in the user keychain), the ed25519 key at
   `SKIDBLADNIR_RELEASE_SIGNING_KEY` (default
   `~/.config/skidbladnir/release-signing.pem`) matching the pinned public key,
   and `${XDG_CONFIG_HOME:-~/.config}/skidbladnir/android-signing.properties`
   for the signer pinned by `android/app-signing-cert.sha256`.
2. Everything ships from a fresh clone of that SHA: host binaries by
   `scripts/build-host-binary` (go.mod's Go family at or above its patch,
   `GOTOOLCHAIN=local`, trimmed and stamped; Mac deployment target 26.0), the APK
   by Gradle `assembleRelease`, never the debug keystore.
   `scripts/build-managed-worker` uses uv 0.13.4 to build the checkout’s
   `managed/` wheel and install only hashed wheels from `managed/uv.lock`. it
   bundles a checksum-pinned, relocatable cpython 3.12.13 for each host. the
   enrolled provider executable is selected at launch. the same builder uses
   checksum-pinned node 26.13.1 and its npm to bundle the workflow engine. the
   host archive exposes the workflow command and compiled engine in
   `managed/libexec`. on linux the command runs the private node and libatomic
   under `managed/lib/workflow`. interpreter notices and libatomic’s source
   reference live under `managed/licenses`. wheel and workflow dependency
   notices stay with their respective distributions.
3. Exactly nine assets: both host archives and their `.sig`,
   `skidbladnir-android.apk`, `android-signing-cert.sha256`, `install`, a
   five-entry `SHA256SUMS` naming every asset but itself and the signatures, and
   `SHA256SUMS.sig`, the release key's signature over its SHA256 digest, as for
   the archives. A user verifies it with OpenSSL 3+ against
   `internal/install/release-public-key.pem` at the tag; the digest must be a
   file, since Ed25519 verification cannot read it from a pipe.
   `scripts/check-release` rebuilds and compares the complete managed runtime from the
   named checkout before the draft. it loads the provider adapters and compiled wheels
   and runs the workflow runtime on mac and in an isolated, digest-pinned ubuntu
   24.04 amd64 container. the release verifier requires docker on the signing mac.
   `--reproduce` also rebuilds the host executables.
4. Third-party notices ship inside the artifacts. A host archive's
   `third-party-notices.txt` holds the license and notice files of the Go
   distribution (`golang.org/toolchain` at the binaries' Go version) and of each
   module `go version -m` names; a module without a license file stops the
   release, and check-release refuses notices that omit a linked module. The
   APK's `assets/licenses/third-party-notices.txt` comes from the app build's
   `<variant>ThirdPartyNotices` task: each runtime library with the licenses its
   pom or parent pom declares, then each distinct license or notice text the
   libraries carry, Google's `third_party_licenses` included; a library that
   declares no license fails the build. The font and xterm.js licenses are
   committed assets.
5. The notes give the source, verify run and signers, then the changes: the
   pull request titles GitHub's merge commits carry, on main's first-parent
   history since the previous release tag, then install and asset digests.
6. Publication is a separate reviewed action. Then `scripts/check
   published-release TAG SHA` re-verifies the public release, its tag and hosted
   run, and requires `release-pin.json` at `HEAD` to pin version, source SHA and
   five asset digests. The pin states what is published, never what a host runs.
7. Signing keys are operator backups outside git. A lost Android key means
   reinstalling the app, since Android refuses another signer. Checksums detect
   corruption; signatures prove possession of the key.
8. Hosted CI runs `scripts/check verify` on each pull request and main push,
   scoped by changed paths (`.github/workflows/verify.yml`); docs, `AGENTS.md`
   and `release-pin.json` build nothing. Release integrity and engineering
   checks are not behavioral acceptance ([archived testing criteria](https://github.com/NielsdaWheelz/skidbladnir/blob/d1733a890a3783776568f3561d495ecdda05c6d6/docs/rules.md#testing)).

### Lockstep cutovers

Host, desktop and phone ship from one release and consumers decode tolerantly,
so an additive wire change needs no install order. Removing or retyping a field
a consumer reads, adding an enum value it branches on, or changing a durable
format is a lockstep cutover. branch protocol 2 requires a format-2 workspace.
v0.34.0 owns the one-time conversion of earlier workspaces.
each lockstep release records its cross-repo operator steps
as an issue until the fleet runs it.

### Fleet operations

- First computer: `bash install` bootstraps a fleet with itself as hub, named by
  its hostname without `.local`. For remote access sign in to Tailscale, enable
  tailnet HTTPS and run `skid connect` on the hub first: invitations need its
  origin.
- Another computer: install, sign in to Tailscale, run `skid connect` on any
  enrolled computer, then `skid join --name NAME` on the new one and paste the
  line. Then run `skid connect` once on the new computer and discard its
  invitation: join neither routes port 8443 nor sets the computer's origin
  ([issue](issues/join-skips-serve-route.md)).
- Phone: `scripts/install-android APK` checks the pinned signer and the package
  `dev.niels.skidbladnir`, needs exactly one authorized adb device and SDK
  build-tools 36.1.0, and runs `adb install -r`, keeping app data; installation
  is not pairing. Sign the phone in to the same tailnet and scan a
  `skid connect` QR.
- Remove a device: `skid remove DEVICE_ID`, IDs from `skid status`.
- Move or lose the hub: with push configured, first place a matching credential
  on the new hub; run `skid recover` there; `skid join` every other computer
  with a fresh invitation; clear skid's app data on each phone and scan again.
  Attention, acknowledgements and receivers are not carried. A returned old hub
  cannot reclaim recovered devices, which fetch only from the new one; offline
  devices stay in the old fleet until re-enrolled.
- Roll back: `skid uninstall`, the previous release's `bash install vPREVIOUS`,
  then `skid connect` once for the route. Android refuses an in-place
  downgrade: uninstall the app, losing its data, and re-pair. The release's
  cutover issue names the state files to restore or delete.

### recovering parent assignments

with proven continuous history, stop the hub gateway and restore the exact
private journal for its retained authority. on restart, read the slot and
compare the full grant, including any pending operation. a matching pair from
an older backup cannot establish continuity. `skid recover` on the existing
hub can transfer continuous history. it cannot recreate missing decisions.

when continuity is lost, the owner coordinates an offline epoch change.

1. account for every computer and installation that could still act on the
   previous epoch, including removed members and the former hub. an unknown
   roster or unreachable participant holds assignment. pause clients, enrollment,
   recovery and service relaunch. stop each gateway, keep tmux running, and
   hold the state's exclusive `authority.lock` and then `workspace.lock`.
2. preserve private before-images. verify each machine handle, both format
   markers (exactly `2\n`) and its current, durably readable branch store.
   reconcile the grants in surviving slots, host fences, child edit receipts
   and destination reservations. for each known grant require the exact terminal
   pair, committed/completed or aborted/canceled. resolve pending work with
   the participant protocol, then stop and verify every participant again.
   missing, conflicting or rolled-back evidence keeps publication blocked.
3. choose one new random 128-bit epoch. on every host replace only the branch
   store's `grantFence` with `{"epoch":"<new epoch>","generation":0}`.
   preserve overrides, receipts, aliases and generation retirements. use private
   atomic replacements, syncing the file and containing directory. reopen and
   verify each store under its locks. record the host's handle, epoch and
   resulting digest as its acknowledgment. an interruption resumes the same
   epoch with gateways still stopped.
4. require every acknowledgment against the original roster. on the designated
   hub write `parent-edit.json` with its fleet id and the new empty slot
   `{"epoch":"<new epoch>","generation":1,"grant":null}`. omit `previous`.
   then replace only `fleet.json.authority.parentSlot` with that slot. reopen
   and compare both copies before releasing the locks. retire old authorities
   before restarting service. verify a stale grant refuses and the new slot
   advances exactly once on the next settled move.

### Logs

serve writes one content-free JSON event per line (`time`, `event.name`,
attributes, with codes, IDs and durations but never names, titles, cwd,
objectives, terminal bytes, prompts, homes, origins, bearers or account data;
the opaque machine handle may appear): to the journal on Linux, to `serve.log` on Mac, rotated at 8 MiB
into `serve.log.1` (two overlapping serve processes can approach twice that).
Mac serve stderr is discarded ([issue](issues/macos-serve-stderr-discarded.md)).

### Consumers

- dev-server, the owner's provisioner, fetches `scripts/install` at a reviewed
  source sha, checks its sha256, installs the reviewed signed tag and source sha,
  preserves action-required exits, and on the hub
  alone writes `config.yaml` (`0600`) from its own source and runs `skid apply`.
  Its next run replaces hand edits, so lasting changes belong in dev-server;
  membership and generated state stay skid's.
- jarvis uses the public cli and the same session actions as a person. it pins
  the enrolled machine, target and action id, and may wait for the result and
  acknowledge it. terminal intervention requires a full `--ref`. jarvis owns
  its service access to the enrolled cli state.
  [managed session contract](managed-session-parity.md)

## 16. Cross-cutting invariants

Beside the five constraints at the top, these hold across every section.

1. Identities are distinct and never substitute for each other: machine handle,
   device ID, server lifetime, session lifetime, pane ID, foreground start
   identity. Names, labels, dwarves, groups and positions describe; they never
   select or authorize ([identities](#2-concepts)).
2. Validate once, at ingress: human YAML and arguments, OS, tmux and provider
   output, gateway requests. Same-release peers decode tolerantly, and an
   undecodable answer is a lost answer ([wire invariants](#gateway-wire-invariants)).
3. Producers render copy. The host renders status, recovery notices and errors;
   clients add only what they alone know ([wire invariants](#gateway-wire-invariants)).
4. Operational ages run on local monotonic time from receipt, and transmitted
   instants are UTC. quota facts order by their original measurement instants. Clock skew can misorder close
   measurements ([quota](#account-quota-and-usage)).
