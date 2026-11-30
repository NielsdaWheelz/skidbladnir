# the 12,025-line runtime target

the campaign began at 60,125 first-party runtime lines across 270 files.
one fifth is 12,025 lines. [campaign baseline](https://github.com/NielsdaWheelz/skidbladnir/commit/fa88f45868073827cd88d503821f9bc66e8839b5)

the second checkpoint had 61,600 runtime lines across 282 files, with 80,311
tracked text lines in the full tree. one fifth of that checkpoint is 12,320
lines, a reduction of 49,280. [second checkpoint](https://github.com/NielsdaWheelz/skidbladnir/commit/1e0c66821656d962dc811540e4b63bfd8c218318)

count tracked physical lines from the named git revision, including comments,
blank lines and an unterminated last line. include go, c, header and
objective-c sources in `cmd/` and `internal/`, kotlin under
`android/app/src/main/java/` and javascript, css and html under
`android/app/src/main/assets/terminal/`. exclude tests, test data and vendored
files.

| second checkpoint runtime owner | counted directories | lines |
| --- | --- | ---: |
| phone dashboard, terminal and reader | `android/` | 13,823 |
| desktop browser, reader, compositor and terminal bridge | `sessionui`, `compositor`, `terminalclient` | 12,680 |
| host sessions, tmux, process and recovery | `sessions`, `tmux`, `process`, `terminalservice`, `terminalcontext` | 7,366 |
| go fleet client, cli and shared desktop presentation | `fleetclient`, `agentcli`, `fleetview` | 5,096 |
| gateway, wire and authentication | `gateway`, `api`, `auth`, `strictjson`, `logging`, `terminal` | 5,094 |
| native agent observation and control | `agentcontrol`, `agentruntime` | 4,833 |
| installer and host entry points | `install`, `cmd/skidbladnir`, `cmd/skid-terminals` | 2,753 |
| passage custody, delegated jobs and worker client | `review`, `jobs`, `managedworker` | 2,705 |
| fleet, host settings, catalog and shared primitives | `fleet`, `hostconfig`, `catalog`, `displaytext`, `group`, `machine`, `nfc`, `privatefile`, `textorder` | 2,369 |
| attention and native notifications | `attention`, `fcmpush`, `notifier`, `cmd/skid-notifications`, `macnotifications` | 2,228 |
| checkout, directory and host pressure | `checkout`, `workdir`, `pressure` | 1,360 |
| account quota and usage history | `quota`, `claudeusage` | 1,293 |

unprefixed directories are under `internal/`. 35,097 lines sit outside the
two native surfaces. [codebase map](../codebase-map.md)

a survey of branch and passage coordination covered 450 phone lines before
replacement. a shared implementation still has to invalidate a close preview
if a member leaves and rejoins with the same credential. it also has to let the
phone verify its saved answer before acknowledging it to the execution host.
[branch coordination](https://github.com/NielsdaWheelz/skidbladnir/blob/4ed45200d165b0e56a9404ae28193a0d678d6b06/android/app/src/main/java/dev/niels/skidbladnir/Branches.kt#L136-L429)
· [aside coordination](https://github.com/NielsdaWheelz/skidbladnir/blob/4ed45200d165b0e56a9404ae28193a0d678d6b06/android/app/src/main/java/dev/niels/skidbladnir/ReviewAside.kt#L68)
· [passage submission](https://github.com/NielsdaWheelz/skidbladnir/blob/4ed45200d165b0e56a9404ae28193a0d678d6b06/android/app/src/main/java/dev/niels/skidbladnir/PassageReview.kt#L341-L364)
· [receipt reconciliation](https://github.com/NielsdaWheelz/skidbladnir/blob/4ed45200d165b0e56a9404ae28193a0d678d6b06/android/app/src/main/java/dev/niels/skidbladnir/ReviewData.kt#L129-L157)

resolve when the same count on a merged revision is at most 12,025 and the
retained workflows pass through their public entries. record any deliberate
workflow changes alongside the measurement. the context read and phone
parent checks cover their individual workflows.
[behavior contracts](../architecture.md)
· [context read qualification](https://github.com/NielsdaWheelz/skidbladnir/pull/424)
· [phone parent qualification](https://github.com/NielsdaWheelz/skidbladnir/pull/425)
