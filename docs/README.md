# Documentation

The [README](../README.md) says what Skíðblaðnir is and whether it suits you. The
pages below either help you use skid or explain how it is built. The pages for
using skid give procedures; each reference has one owner, which the others link
rather than copy: `skid --help` for commands, [architecture §5](architecture.md#5-configuration)
for configuration, [§3](architecture.md#3-topology-and-trust) for trust.

## Using skid

- [Install](install.md): installing skid on macOS and Linux, joining computers into
  one fleet, configuring the fleet, updating, uninstalling and troubleshooting.
- [Phone](architecture.md#fleet-operations): installing and pairing the Android
  app. The [archived phone guide][phone archive] covers checking the signer,
  sideloading, Obtainium, updates and optional push notifications.
- `skid --help`: every command, the session browser's keys, and the automation
  guide's targets, output and exit codes; `skid help COMMAND` explains one command.
- [Configuration](architecture.md#5-configuration): `config.yaml` on the hub, its
  fields and how the hub accepts them.

## How it is built

- [Architecture](architecture.md): the contract, from five constraints down to
  concepts, trust, interfaces, invariants, owners and error semantics.
- [Codebase map](codebase-map.md): where each responsibility lives, after a reading
  path of eight files that carry the system's ideas.
- [History](history.md): a timeline from the first commit, and the decisions that
  shaped the system, each with its constraint and the cost accepted.
- [Design language](design-language.md): Niðavellir, the visual identity: color,
  shape, ornament, type, motion, and a primary source for every motif.
- [Terminal observation](architecture.md#terminal-observation): what a terminal's
  status means and how it is inferred from the screen. The detailed
  [Codex grammar][codex grammar archive] and
  [Claude Code grammar][claude grammar archive] are archived.
- [Workspace recovery](architecture.md#8-workspace-recovery): how a computer
  rebuilds lost tmux sessions from a private checkpoint and requests native
  conversation resumes.
- [Archived tmux exec budget][tmux budget archive]: the bound on tmux commands
  per inventory and the service's scheduling priority on macOS.
- [Archived site publishing guide][site publishing archive]: how `site/` reaches
  skid.nielseriknandal.com from dev-server, and how to roll it back.
- [Issues](issues): open problems, one per file, each with its evidence and what
  proves it resolved.

Report vulnerabilities through the repository's [private reporting form](https://github.com/NielsdaWheelz/skidbladnir/security/advisories/new).
Use [GitHub issues](https://github.com/NielsdaWheelz/skidbladnir/issues) for other reports.

[phone archive]: https://github.com/NielsdaWheelz/skidbladnir/blob/d1733a890a3783776568f3561d495ecdda05c6d6/docs/phone.md
[codex grammar archive]: https://github.com/NielsdaWheelz/skidbladnir/blob/d1733a890a3783776568f3561d495ecdda05c6d6/docs/terminal-observation-codex.md
[claude grammar archive]: https://github.com/NielsdaWheelz/skidbladnir/blob/d1733a890a3783776568f3561d495ecdda05c6d6/docs/terminal-observation-claude.md
[tmux budget archive]: https://github.com/NielsdaWheelz/skidbladnir/blob/d1733a890a3783776568f3561d495ecdda05c6d6/docs/tmux-exec-budget.md
[site publishing archive]: https://github.com/NielsdaWheelz/skidbladnir/blob/d1733a890a3783776568f3561d495ecdda05c6d6/deployment/site/README.md
